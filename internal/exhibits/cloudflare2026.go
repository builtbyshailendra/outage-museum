package exhibits

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var cloudflare2026 = Exhibit{
	ID: "cloudflare-2026", Company: "Cloudflare", Title: "The question without a value", Date: "20 February 2026",
	Source: "https://blog.cloudflare.com/cloudflare-outage-february-20-2026/",
	Unit:   failedRequests,
	Took:   "About five hours",
	Happened: "A new clean-up job was meant to remove customers' address ranges that were waiting to be deleted. It asked for ?pending_delete, without a value. " +
		"The server read the missing value as \"no filter\" and returned every range, and the job began to remove them all. About 1,100 were gone before an engineer stopped it.",
	Rebuilt: "An address service with 60 ranges, two of them waiting to be deleted. The check for the empty value is the same mistake, and the job really deletes what it's given, about 12 a second. " +
		"Users call a random range and get nothing if it's gone.",
	Different: "Ranges are entries in one server here, not routes on the internet. Engineers put them back all at once. At Cloudflare that took hours, because some settings were lost too.",
	Places: map[world.Safeguard]string{
		world.Staged:   "The job removes one range, then watches that customer before it goes on.",
		world.TryFirst: "The job runs on a copy of the list first, and one customer in ten is called there.",
		world.Cap:      "The service lets no job remove more than a tenth of all ranges.",
		world.AutoUndo: "The ranges come back and the job stops as soon as requests fail.",
	},
	Why: map[world.Safeguard]string{
		world.AutoUndo: "The alarm goes off when 30% of requests fail. The ranges went away one by one, so that took a while.",
		world.Cap:      "Six ranges went before the limit was reached, and they stayed gone until somebody put them back.",
	},
	Nowhere: map[world.Safeguard]string{
		world.Fence: "The job acted on fresh information. It had asked the wrong question.",
	},
	Run:  runCloudflare2026,
	Live: liveCloudflare2026,
}

const ranges = 60

func init() {
	world.Roles["address-service"] = func(self world.Self) {
		var mu sync.Mutex
		live, waiting := map[string]bool{}, map[string]bool{}
		for i := range ranges {
			live[fmt.Sprintf("range-%02d", i)] = true
		}
		waiting["range-07"], waiting["range-31"] = true, true
		removed := 0
		mux := http.NewServeMux()
		mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		mux.HandleFunc("GET /v1/prefixes", func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			var out []string
			if v := r.URL.Query().Get("pending_delete"); v != "" {
				for k := range waiting {
					out = append(out, k)
				}
			} else { // no filter was asked for, or so it looks
				for k := range live {
					out = append(out, k)
				}
			}
			sort.Strings(out)
			fmt.Fprint(w, strings.Join(out, "\n"))
		})
		mux.HandleFunc("DELETE /v1/prefixes/{id}", func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			if self.Has(world.Cap) {
				if err := world.Allowed(removed+1, ranges, 0.1); err != nil {
					http.Error(w, err.Error(), http.StatusForbidden)
					return
				}
			}
			if live[r.PathValue("id")] {
				removed++
				delete(live, r.PathValue("id"))
			}
		})
		mux.HandleFunc("PUT /v1/prefixes/{id}", func(_ http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			live[r.PathValue("id")] = true
		})
		mux.HandleFunc("GET /visit/{id}", func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			if !live[r.PathValue("id")] {
				http.Error(w, "no route", http.StatusNotFound)
				return
			}
			fmt.Fprintln(w, "hello from", r.PathValue("id"))
		})
		self.Serve(mux)
	}
}

// addresses is the service, its users, and the clean-up job.
type addresses struct {
	w       *world.World
	service *world.Proc
	stop    chan struct{}
	once    sync.Once
}

func rangeName(i int) string { return fmt.Sprintf("range-%02d", i%ranges) }

// leaving is true for the two customers who asked to go.
func leaving(k string) bool { return k == "range-07" || k == "range-31" }

func newAddresses(w *world.World) *addresses {
	x := &addresses{w: w, service: w.Start("address-service", "addresses"), stop: make(chan struct{})}
	x.service.Ready()
	w.Begin()
	w.Load(120, func(ctx context.Context, i int) error {
		k := rangeName(i * 7)
		if leaving(k) {
			k = "range-00"
		}
		_, err := world.Get(ctx, x.service.URL+"/visit/"+k)
		return err
	})
	return x
}

func (x *addresses) halt() { x.once.Do(func() { close(x.stop) }) }

func (x *addresses) restore() {
	for i := range ranges {
		if !leaving(rangeName(i)) {
			world.Quick("PUT", x.service.URL+"/v1/prefixes/"+rangeName(i), "")
		}
	}
}

func visit(url, k string) error { _, err := world.Quick("GET", url+"/visit/"+k, ""); return err }

// clean is the job. pause is how long each removal takes, and look runs after each one.
func (x *addresses) clean(url string, pause time.Duration, look func(k string) bool) {
	list, _ := world.Quick("GET", url+"/v1/prefixes?pending_delete", "")
	for _, k := range strings.Fields(list) {
		select {
		case <-x.stop:
			return
		case <-x.w.Context().Done():
			return
		case <-time.After(pause):
		}
		if _, err := world.Quick("DELETE", url+"/v1/prefixes/"+k, ""); err != nil {
			x.w.Note("safeguard: the service says no (%v), and the job gives up", err)
			return
		}
		if !look(k) {
			return
		}
	}
}

func runCloudflare2026(w *world.World) world.Record {
	x := newAddresses(w)
	always := func(string) bool { return true }

	w.Until(1 * sec)
	w.Note("the clean-up job starts and asks for ?pending_delete")
	w.Go(func() {
		if w.Has(world.TryFirst) {
			spare := w.Start("address-service", "a-copy")
			spare.Ready()
			x.clean(spare.URL, 0, always)
			for i := 0; i < ranges; i += 10 {
				if visit(spare.URL, rangeName(i)) != nil {
					w.Note("safeguard: on the copy a customer who isn't leaving went missing, so the job doesn't run")
					return
				}
			}
		}
		x.clean(x.service.URL, 80*time.Millisecond, func(k string) bool {
			if !w.Has(world.Staged) || leaving(k) {
				return true
			}
			for range 5 {
				time.Sleep(60 * time.Millisecond)
				if visit(x.service.URL, k) != nil {
					w.Note("safeguard: %s is gone and its customer still wants it, so the job stops and puts it back", k)
					world.Quick("PUT", x.service.URL+"/v1/prefixes/"+k, "")
					return false
				}
			}
			return true
		})
	})
	w.Changed(func() { x.halt(); x.restore() })

	w.Until(5 * sec)
	x.halt()
	w.Note("an engineer stops the job")
	w.Until(6500 * ms)
	w.Note("engineers put the ranges back")
	x.restore()
	return w.Finish(8 * sec)
}

func liveCloudflare2026(w *world.World) *Shift {
	x := newAddresses(w)
	w.Until(2 * sec)
	removed, finished := atomic.Int64{}, atomic.Bool{}
	w.Go(func() {
		x.clean(x.service.URL, 400*time.Millisecond, func(string) bool { removed.Add(1); return true })
		finished.Store(true)
	})
	w.Until(6 * sec)
	return &Shift{
		Pager:    "Some customers say that their addresses stopped answering. There are more of them every few seconds.",
		Machines: []*world.Proc{x.service},
		Views: []View{
			{"changes", "What was changed today.", text("1 minute ago: new version of the clean-up job for customers who are leaving", "yesterday: two customers asked to leave (range-07 and range-31)")},
			{"ranges", "Which address ranges answer.", func() string {
				gone := []string{}
				for i := range ranges {
					if visit(x.service.URL, rangeName(i)) != nil {
						gone = append(gone, rangeName(i))
					}
				}
				return fmt.Sprintf("%d of %d answer. Gone: %s", ranges-len(gone), ranges, strings.Join(gone, ", "))
			}},
			{"jobs", "The jobs that run now.", func() string {
				state := "running"
				if finished.Load() {
					state = "not running"
				}
				return fmt.Sprintf("clean-up: %s, %d ranges removed so far\nbilling: running, nothing special", state, removed.Load())
			}},
		},
		Actions: []Action{
			{"restore-ranges", "Put back every range whose customer isn't leaving.", "", func(string) string { x.restore(); return "All ranges are back, except the two that are leaving." }},
			{"stop-job", "Stop a job.", "clean-up or billing", func(with string) string {
				switch with {
				case "clean-up":
					x.halt()
				case "billing":
				default:
					return "There is no job " + with + "."
				}
				return with + " is stopped."
			}},
		},
		Repaired: "An engineer found the job and stopped it after 50 minutes. Many customers could switch their addresses on again themselves. For about 300 ranges the settings were gone too, and those took hours.",
	}
}
