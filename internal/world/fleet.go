package world

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var quiet = log.New(io.Discard, "", 0)

// Fleet is a group of machines that all get the same published data: rules, policies, feature files.
// How a change travels is the same in every exhibit, so the safeguards on that road are written once.
type Fleet struct {
	w     *World
	role  string
	args  []string
	Procs []*Proc
	probe func(url string) error // one real request, to see if a machine is well

	// OnlyAwake means a machine has to be up to receive anything. Otherwise it reads the newest data when it starts,
	// like a server that reads a shared store.
	OnlyAwake bool

	mu  sync.Mutex
	now []byte // what everybody was last sent
}

// NewFleet starts n machines that begin with the given data.
func (w *World) NewFleet(role string, n int, data []byte, probe func(url string) error, args ...string) *Fleet {
	f := &Fleet{w: w, role: role, args: args, probe: probe, now: data}
	for i := range n {
		name := fmt.Sprintf("%s-%d", filepath.Base(role), i+1)
		Must(os.MkdirAll(filepath.Join(w.Dir, name), 0o755))
		Must(os.WriteFile(filepath.Join(w.Dir, name, "data"), data, 0o644))
		p := w.Start(role, name, args...)
		p.Ready()
		f.Procs = append(f.Procs, p)
	}
	return f
}

// Publish sends new data to every machine, by whatever road the safeguards allow. It reports if it went out.
func (f *Fleet) Publish(what string, data []byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if bytes.Equal(data, f.now) {
		return true
	}
	before := f.now
	if f.w.Has(TryFirst) {
		if err := f.rehearse(data); err != nil {
			f.w.Note("safeguard: %s didn't survive a throwaway copy (%v), so it isn't published", what, err)
			return false
		}
	}
	if f.w.Has(Staged) {
		first := f.Procs[0]
		f.w.Note("safeguard: %s goes to one machine of %d first", what, len(f.Procs))
		f.push(first, data)
		for range 6 {
			time.Sleep(100 * time.Millisecond)
			if err := f.probe(first.URL); err != nil {
				f.push(first, before)
				f.w.Note("safeguard: that machine got sick, so %s stops there", what)
				return false
			}
		}
	}
	f.now = data
	for _, p := range f.Procs {
		f.push(p, data)
	}
	f.w.Changed(func() { f.Force(before) })
	return true
}

// Current is the data that everybody was last sent.
func (f *Fleet) Current() []byte { f.mu.Lock(); defer f.mu.Unlock(); return f.now }

// Force sends data to every machine without any safeguard. This is what an engineer does in an emergency.
func (f *Fleet) Force(data []byte) {
	f.now = data
	for _, p := range f.Procs {
		f.push(p, data)
	}
}

func (f *Fleet) push(p *Proc, data []byte) {
	if f.OnlyAwake {
		go Quick("POST", p.URL+"/load", string(data))
		return
	}
	p.Put(data)
	go Quick("POST", p.URL+"/load", "")
}

// Put writes the file a machine starts from, whether or not it's awake: someone standing next to it.
func (p *Proc) Put(data []byte) {
	tmp := filepath.Join(p.Dir, "data.new")
	Must(os.WriteFile(tmp, data, 0o644))
	Must(os.Rename(tmp, filepath.Join(p.Dir, "data")))
}

// URL picks a machine for request i.
func (f *Fleet) URL(i int) string { return f.Procs[i%len(f.Procs)].URL }

// Crashable runs fn so that a panic ends the whole process. Go's web server would otherwise catch it.
func Crashable(fn func()) {
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	<-done
}

// rehearse starts one more machine with the new data and sends it real requests.
func (f *Fleet) rehearse(data []byte) error {
	name := fmt.Sprintf("throwaway-%d", time.Now().UnixNano())
	Must(os.MkdirAll(filepath.Join(f.w.Dir, name), 0o755))
	Must(os.WriteFile(filepath.Join(f.w.Dir, name, "data"), data, 0o644))
	p := f.w.StartOnce(f.role, name, f.args...)
	defer p.Stop()
	var err error
	for range 40 { // up to 800 ms to come up
		if _, err = Quick("GET", p.URL+"/ok", ""); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for range 5 {
		if err == nil {
			err = f.probe(p.URL)
		}
	}
	return err
}

// LoadData is the machine's side: call use with the published data at the start and at every push.
// use may crash the process, and in these exhibits it does.
//
// With LastGood on, a machine remembers which data it was trying when it died and starts from the data before it.
func (s Self) LoadData(mux *http.ServeMux, use func(data []byte) error) {
	path := func(name string) string { return filepath.Join(s.Dir, name) }
	read := func(name string) []byte { b, _ := os.ReadFile(path(name)); return b }
	var mu sync.Mutex
	var running []byte
	load := func() {
		mu.Lock()
		defer mu.Unlock()
		data := read("data")
		if bytes.Equal(data, running) {
			return
		}
		if s.Has(LastGood) {
			if bytes.Equal(data, read("trying")) || bytes.Equal(data, read("bad")) { // it killed us the last time
				os.WriteFile(path("bad"), data, 0o644)
				data = read("good")
			} else {
				os.WriteFile(path("trying"), data, 0o644)
			}
		}
		if err := use(data); err != nil {
			fmt.Fprintln(os.Stderr, "can't use the new data:", err)
			return
		}
		running = data
		if s.Has(LastGood) {
			time.AfterFunc(300*time.Millisecond, func() { // still alive after some real requests
				mu.Lock()
				defer mu.Unlock()
				if bytes.Equal(running, data) {
					os.WriteFile(path("good"), data, 0o644)
					os.Remove(path("trying"))
				}
			})
		}
	}
	load()
	mux.HandleFunc("POST /load", func(_ http.ResponseWriter, r *http.Request) {
		if sent, _ := io.ReadAll(r.Body); len(sent) > 0 {
			Must(os.WriteFile(path("data"), sent, 0o644))
		}
		Crashable(load)
	})
	mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
}
