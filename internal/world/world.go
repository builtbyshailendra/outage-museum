// Package world runs one outage: it starts real processes on this machine, sends them steady traffic,
// lets the exhibit break them, and writes down what the users saw.
package world

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const Bucket = 100 * time.Millisecond

// World is one run of one exhibit.
type World struct {
	Dir string
	on  map[Safeguard]bool

	ctx    context.Context
	cancel context.CancelFunc
	start  time.Time
	wg     sync.WaitGroup

	mu     sync.Mutex
	good   []int // requests answered, per bucket of the time they were sent
	bad    []int
	events []Event
	undo   func() // how to take back the last change, until it's used
	watch  sync.Once
	echo   io.Writer

	cleanup []func()
}

// Event is one line of the story, at a time from the start of the run.
type Event struct {
	At   float64 `json:"at"`
	Text string  `json:"text"`
}

// Record is what is kept of a run. Good and Bad are requests per tenth of a second.
type Record struct {
	Damage float64 `json:"damage"`
	Good   []int   `json:"good"`
	Bad    []int   `json:"bad"`
	Events []Event `json:"events"`
}

func New(dir string, echo io.Writer, on ...Safeguard) *World {
	Must(os.Chmod(dir, 0o755)) // PostgreSQL may run as another user
	ctx, cancel := context.WithCancel(context.Background())
	w := &World{Dir: dir, on: map[Safeguard]bool{}, ctx: ctx, cancel: cancel, start: time.Now(), echo: echo}
	for _, s := range on {
		if s != "" {
			w.on[s] = true
		}
	}
	return w
}

func (w *World) Has(s Safeguard) bool     { return w.on[s] }
func (w *World) Context() context.Context { return w.ctx }

// Begin starts the clock. Setting up a database before this doesn't count.
func (w *World) Begin() { w.mu.Lock(); w.start = time.Now(); w.mu.Unlock() }

// Note adds a line to the story.
func (w *World) Note(format string, a ...any) {
	e := Event{time.Since(w.start).Seconds(), fmt.Sprintf(format, a...)}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, e)
	if w.echo != nil {
		fmt.Fprintf(w.echo, "  %5.1fs  %s\n", e.At, e.Text)
	}
}

// Now is the time since the start of the run.
func (w *World) Now() time.Duration { return time.Since(w.start) }

// ServeHere answers HTTP inside this process until the run ends, and returns the URL.
func (w *World) ServeHere(h http.Handler) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	Must(err)
	s := &http.Server{Handler: h, ErrorLog: quiet}
	go s.Serve(l)
	w.Go(func() { <-w.ctx.Done(); s.Close() })
	return "http://" + l.Addr().String()
}

// Events is the story so far.
func (w *World) Events() []Event { w.mu.Lock(); defer w.mu.Unlock(); return w.events }

// Until waits for a moment of the run, given from the start.
func (w *World) Until(at time.Duration) {
	select {
	case <-time.After(time.Until(w.start.Add(at))):
	case <-w.ctx.Done():
	}
}

// Every runs fn again and again in the background until the run ends.
func (w *World) Every(d time.Duration, fn func()) {
	w.Go(func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				fn()
			case <-w.ctx.Done():
				return
			}
		}
	})
}

func (w *World) Go(fn func()) { w.wg.Add(1); go func() { defer w.wg.Done(); fn() }() }

// Load sends perSecond requests a second, whether or not the last ones were answered, like real users do.
// A request counts at the time it was sent.
func (w *World) Load(perSecond int, one func(ctx context.Context, i int) error) {
	w.Go(func() {
		t := time.NewTicker(time.Second / time.Duration(perSecond))
		defer t.Stop()
		for i := 0; ; i++ {
			select {
			case <-w.ctx.Done():
				return
			case <-t.C:
				sent := time.Since(w.start)
				w.wg.Add(1)
				go func() {
					defer w.wg.Done()
					ctx, cancel := context.WithTimeout(w.ctx, 400*time.Millisecond)
					defer cancel()
					err := one(ctx, i)
					if w.ctx.Err() == nil {
						w.Count(sent, err == nil)
					}
				}()
			}
		}
	})
}

// Count records one request that was sent at the given moment.
func (w *World) Count(sent time.Duration, ok bool) {
	b := int(sent / Bucket)
	w.mu.Lock()
	defer w.mu.Unlock()
	for len(w.good) <= b {
		w.good, w.bad = append(w.good, 0), append(w.bad, 0)
	}
	if ok {
		w.good[b]++
	} else {
		w.bad[b]++
	}
}

// Failing is the share of requests that failed in the last half second that has had time to finish.
func (w *World) Failing() float64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	end := int((time.Since(w.start) - 400*time.Millisecond) / Bucket)
	good, bad := 0, 0
	for b := max(0, end-5); b < end && b < len(w.good); b++ {
		good, bad = good+w.good[b], bad+w.bad[b]
	}
	if good+bad == 0 {
		return 0
	}
	return float64(bad) / float64(good+bad)
}

// Busy is false if nobody sent a request lately. No requests isn't the same as no failures.
func (w *World) Busy() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.good) > 0 && time.Duration(len(w.good))*Bucket > time.Since(w.start)-time.Second
}

// FailedBetween is the share of requests that failed between two moments, in percent.
func (w *World) FailedBetween(from, to time.Duration) float64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	a, b := min(int(from/Bucket), len(w.good)), min(int(to/Bucket)+1, len(w.good))
	return Record{Good: w.good[a:b], Bad: w.bad[a:b]}.Failed()
}

// Changed tells the watcher that something was just changed, and how to take it back.
// It only does anything with AutoUndo on: if more than 30% of requests fail, undo runs once.
func (w *World) Changed(undo func()) {
	if !w.Has(AutoUndo) {
		return
	}
	w.mu.Lock()
	w.undo = undo
	w.mu.Unlock()
	w.watch.Do(func() {
		w.Every(Bucket, func() {
			if w.Failing() < 0.3 {
				return
			}
			w.mu.Lock()
			undo := w.undo
			w.undo = nil
			w.mu.Unlock()
			if undo != nil {
				w.Note("safeguard: too many requests fail, so the last change is taken back")
				undo()
			}
		})
	})
}

// Stop ends the run early.
func (w *World) Stop() { w.cancel() }

// Cleanup runs fn when the world is closed. The last one added runs first.
func (w *World) Cleanup(fn func()) { w.mu.Lock(); w.cleanup = append(w.cleanup, fn); w.mu.Unlock() }

// Close ends everything that is still running.
func (w *World) Close() {
	w.cancel()
	w.wg.Wait()
	for i := len(w.cleanup) - 1; i >= 0; i-- {
		w.cleanup[i]()
	}
	w.cleanup = nil
}

// Finish ends the run at the given moment, stops every process and returns the record.
func (w *World) Finish(at time.Duration) Record {
	w.Until(at)
	w.cancel()
	w.wg.Wait()
	return Record{Good: w.good, Bad: w.bad, Events: w.events}
}

// Failed is the share of all requests that failed, in percent.
func (r Record) Failed() float64 {
	good, bad := 0, 0
	for i := range r.Good {
		good, bad = good+r.Good[i], bad+r.Bad[i]
	}
	if good+bad == 0 {
		return 0
	}
	return 100 * float64(bad) / float64(good+bad)
}

// ---- processes ----

// Roles are the programs an exhibit can start. This binary starts itself again with a role, so a crash is
// a real crash of a real process.
var Roles = map[string]func(self Self){}

// Self is what a process knows about itself.
type Self struct {
	Name, Addr, Dir string
	Args            []string
	on              map[Safeguard]bool
}

func (s Self) Has(g Safeguard) bool { return s.on[g] }

// Serve answers HTTP on the address this process was given, and never returns.
func (s Self) Serve(h http.Handler) {
	l, err := net.Listen("tcp", s.Addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	(&http.Server{Handler: h, ErrorLog: quiet}).Serve(l)
}

// RunRole runs a role if this process was started as one.
func RunRole() bool {
	role := os.Getenv("MUSEUM_ROLE")
	if role == "" {
		return false
	}
	parent := os.Getppid()
	go func() { // never outlive the museum
		for os.Getppid() == parent {
			time.Sleep(200 * time.Millisecond)
		}
		os.Exit(0)
	}()
	syscall.Setpriority(syscall.PRIO_PROCESS, 0, 5) // the users and the clock must not starve when a server burns its CPU
	self := Self{Name: os.Getenv("MUSEUM_NAME"), Addr: os.Getenv("MUSEUM_ADDR"), Dir: os.Getenv("MUSEUM_DIR"),
		Args: strings.Split(os.Getenv("MUSEUM_ARGS"), "\n"), on: map[Safeguard]bool{}}
	for _, g := range strings.Fields(os.Getenv("MUSEUM_SAFEGUARDS")) {
		self.on[Safeguard(g)] = true
	}
	Roles[role](self)
	return true
}

// Proc is a process that is started again when it dies, like systemd or Kubernetes would.
type Proc struct {
	Name, Addr, Dir string
	URL             string

	mu    sync.Mutex
	cmd   *exec.Cmd
	stop  bool
	alive bool
	since time.Time // of the last start or end
	Boots int
}

// FreeAddr finds a free port on this machine.
func FreeAddr(network string) string {
	if network == "udp" {
		c, err := net.ListenPacket("udp", "127.0.0.1:0")
		Must(err)
		defer c.Close()
		return c.LocalAddr().String()
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	Must(err)
	defer l.Close()
	return l.Addr().String()
}

// Start runs a role in its own process and keeps it running.
func (w *World) Start(role, name string, args ...string) *Proc {
	return w.run(role, name, FreeAddr("tcp"), true, args)
}

// StartAt is Start on a chosen address.
func (w *World) StartAt(addr, role, name string, args ...string) *Proc {
	return w.run(role, name, addr, true, args)
}

// StartOnce runs a role that stays dead when it dies.
func (w *World) StartOnce(role, name string, args ...string) *Proc {
	return w.run(role, name, FreeAddr("tcp"), false, args)
}

func (w *World) run(role, name, addr string, again bool, args []string) *Proc {
	p := &Proc{Name: name, Addr: addr, Dir: filepath.Join(w.Dir, name)}
	p.URL = "http://" + p.Addr
	Must(os.MkdirAll(p.Dir, 0o755))
	safeguards := []string{}
	for g := range w.on {
		safeguards = append(safeguards, string(g))
	}
	self, err := os.Executable()
	Must(err)
	began := make(chan struct{})
	w.Go(func() {
		for quick := 1; ; quick++ {
			cmd := exec.CommandContext(w.ctx, self)
			cmd.Env = append(os.Environ(), "MUSEUM_ROLE="+role, "MUSEUM_NAME="+name, "MUSEUM_ADDR="+p.Addr, "MUSEUM_DIR="+p.Dir,
				"MUSEUM_ARGS="+strings.Join(args, "\n"), "MUSEUM_SAFEGUARDS="+strings.Join(safeguards, " "), "GOMAXPROCS=1", "GOTRACEBACK=none")
			log, err := os.OpenFile(filepath.Join(p.Dir, "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			Must(err)
			cmd.Stdout, cmd.Stderr = log, log
			p.mu.Lock()
			if p.stop {
				p.mu.Unlock()
				log.Close()
				return
			}
			p.cmd = cmd
			p.Boots++
			err = cmd.Start()
			p.alive, p.since = true, time.Now()
			p.mu.Unlock()
			Must(err)
			if quick == 1 && p.Boots == 1 {
				close(began)
			}
			up := time.Now()
			cmd.Wait()
			p.mu.Lock()
			p.alive, p.since = false, time.Now()
			p.mu.Unlock()
			log.Close()
			if !again || w.ctx.Err() != nil {
				return
			}
			if time.Since(up) > time.Second {
				quick = 1
			}
			select {
			case <-time.After(Wait(w.Has(Backoff), quick, 100*time.Millisecond, 1500*time.Millisecond)):
			case <-w.ctx.Done():
				return
			}
		}
	})
	<-began
	return p
}

// Stop ends a process for good.
func (p *Proc) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stop = true
	if p.cmd != nil && p.cmd.Process != nil {
		p.cmd.Process.Kill()
	}
}

// Restart ends the process, and it's started again like after a crash.
func (p *Proc) Restart() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.alive {
		p.cmd.Process.Kill()
	}
}

// State says how the process is doing, in a few words.
func (p *Proc) State() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch age := time.Since(p.since); {
	case p.stop:
		return "stopped"
	case p.Boots > 1 && (!p.alive || age < time.Second):
		return fmt.Sprintf("keeps restarting (%d starts)", p.Boots)
	case !p.alive:
		return "down"
	case p.Boots > 1:
		return fmt.Sprintf("running for %.0f s (%d starts)", age.Seconds(), p.Boots)
	}
	return "running"
}

// Log is everything the process has printed, crash messages included.
func (p *Proc) Log() string { b, _ := os.ReadFile(filepath.Join(p.Dir, "log")); return string(b) }

// Ready waits until the process answers HTTP.
func (p *Proc) Ready() {
	for range 200 {
		if _, err := Get(context.Background(), p.URL+"/ok"); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	panic(p.Name + " never came up:\n" + p.Log())
}

// ---- small helpers ----

// Users share this client. No keep-alive: every request finds out for itself if a server is there.
var client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true, MaxIdleConns: -1}}

func Do(ctx context.Context, method, url, body string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err == nil && res.StatusCode >= 400 {
		err = fmt.Errorf("%d %s", res.StatusCode, strings.TrimSpace(string(b)))
	}
	return string(b), err
}

func Get(ctx context.Context, url string) (string, error) { return Do(ctx, "GET", url, "") }

// Quick is Do with a short time limit, for tools rather than users.
func Quick(method, url, body string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	return Do(ctx, method, url, body)
}

func Must(err error) {
	if err != nil {
		panic(err)
	}
}

// D turns a count into a duration factor, so that 500*ms*D(i) reads naturally.
func D(i int) time.Duration { return time.Duration(i) }
