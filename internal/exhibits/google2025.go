package exhibits

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var google2025 = Exhibit{
	ID: "google-2025", Company: "Google Cloud", Title: "The blank field", Date: "12 June 2025",
	Source: "https://status.cloud.google.com/incidents/ow5i3PPK96RduMcb1SsW",
	Unit:   failedRequests,
	Took:   "40 minutes in most regions, and up to 2 hours and 40 minutes in the largest",
	Happened: "Every request to Google Cloud passes a policy check. A new kind of check had been shipped two weeks before, and nobody had seen it run, because no policy used it yet. " +
		"Then a policy with blank fields was saved, reached every region within seconds, and crashed the checker everywhere. " +
		"When the checkers came back all at once, in the biggest region they buried the database they start from.",
	Rebuilt: "Twelve checker processes and one policy store that can serve two of them at a time. The blank field is a real nil pointer, and it ends the process. " +
		"Every checker reads the store when it starts and gives up after 0.3 seconds. The store doesn't notice who has given up, so it keeps working for checkers that are gone.",
	Different: "All twelve checkers share one store, so the crash and the crowd afterwards happen in the same place. At Google the crowd was only a problem in the largest region.",
	Places: map[world.Safeguard]string{
		world.Staged:     "The policy goes to one checker first.",
		world.TryFirst:   "A spare checker answers real requests with the new policy before it's saved for everyone.",
		world.LastGood:   "A checker that crashed on a policy goes back to the one before it.",
		world.AutoUndo:   "The policy is taken back as soon as requests fail.",
		world.Backoff:    "Checkers wait longer after each failed start, by a random amount.",
		world.Shed:       "The policy store refuses reads that it can't start at once.",
		world.ServeStale: "If the check can't be done, the request goes through on the last answer.",
	},
	Why: map[world.Safeguard]string{
		world.LastGood: "The checkers went back by themselves, but they restarted all at once and buried the store. Only some got through.",
		world.AutoUndo: "The policy was taken back, but the crowd in front of the store still kept everyone out.",
		world.Backoff:  "It does nothing about the crash. It clears the crowd afterwards.",
		world.Shed:     "It does nothing about the crash. It clears the crowd afterwards.",
	},
	Run:  runGoogle,
	Live: liveGoogle,
}

type policy struct {
	Project string
	Quota   *struct{ Limit int }
}

type policies struct {
	QuotaCheck bool // the new check. Switching it off is the "red button"
	List       []policy
}

func init() {
	world.Roles["checker"] = func(self world.Self) {
		if _, err := world.Quick("GET", self.Args[0]+"/tables", ""); err != nil {
			fmt.Println("can't read the policy store, giving up")
			return
		}
		var now atomic.Pointer[policies]
		mux := http.NewServeMux()
		self.LoadData(mux, func(data []byte) error {
			var p policies
			if err := json.Unmarshal(data, &p); err != nil {
				return err
			}
			now.Store(&p)
			return nil
		})
		mux.HandleFunc("GET /check", func(w http.ResponseWriter, _ *http.Request) {
			world.Crashable(func() {
				p := now.Load()
				room := 0
				for _, x := range p.List {
					if p.QuotaCheck {
						room += x.Quota.Limit // nil if the field was left blank
					}
				}
				fmt.Fprintln(w, "allowed", room)
			})
		})
		self.Serve(mux)
	}

	world.Roles["policy-store"] = func(self world.Self) {
		var waiting atomic.Int64
		database := func() http.HandlerFunc {
			slots := make(chan struct{}, 2)
			return func(w http.ResponseWriter, _ *http.Request) {
				waiting.Add(1)
				defer waiting.Add(-1)
				slots <- struct{}{} // wait for a turn, however long, even if the reader is gone by then
				time.Sleep(120 * time.Millisecond)
				<-slots
				fmt.Fprintln(w, "rows")
			}
		}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		var gate atomic.Pointer[http.HandlerFunc]
		set := func(h http.HandlerFunc) { gate.Store(&h) }
		set(world.ShedOver(self.Has(world.Shed), 3, database()))
		mux.HandleFunc("GET /tables", func(w http.ResponseWriter, r *http.Request) { (*gate.Load())(w, r) })
		mux.HandleFunc("POST /move", func(http.ResponseWriter, *http.Request) { set(world.ShedOver(true, 3, database())) })
		mux.HandleFunc("GET /waiting", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, waiting.Load()) })
		self.Serve(mux)
	}
}

func policyFile(check bool, last string) []byte {
	return fmt.Appendf(nil, `{"QuotaCheck":%v,"List":[{"Project":"a","Quota":{"Limit":10}},{"Project":"b"%s}]}`, check, last)
}

// gate starts the policy store, the checkers and the users.
func gate(w *world.World, good []byte) (store *world.Proc, checkers *world.Fleet) {
	store = w.Start("policy-store", "store")
	store.Ready()
	checkers = w.NewFleet("checker", 12, good, ask("/check"), store.URL)

	var answered atomic.Bool
	w.Begin()
	w.Load(120, func(ctx context.Context, i int) error {
		_, err := world.Get(ctx, checkers.URL(i)+"/check")
		if err == nil {
			answered.Store(true)
		} else if w.Has(world.ServeStale) && answered.Load() {
			return nil
		}
		return err
	})
	return store, checkers
}

func runGoogle(w *world.World) world.Record {
	store, checkers := gate(w, policyFile(true, `,"Quota":{"Limit":5}`))

	w.Until(1 * sec)
	w.Note("a policy with a blank field is saved, and every checker reads it")
	checkers.Publish("the policy", policyFile(true, ""))

	w.Until(3 * sec)
	w.Note("engineers press the red button: the new check is off everywhere")
	checkers.Force(policyFile(false, ""))

	w.Until(6 * sec)
	w.Note("engineers move the checkers to another database, a few at a time")
	world.Quick("POST", store.URL+"/move", "")
	return w.Finish(9 * sec)
}

func liveGoogle(w *world.World) *Shift {
	full := `,"Quota":{"Limit":5}`
	store, checkers := gate(w, policyFile(true, full))
	w.Until(2 * sec)
	check, last := true, ""
	send := func() { checkers.Force(policyFile(check, last)) }
	send()
	return &Shift{
		Pager:    "Every request is refused, in all regions. The policy checkers don't answer. Nothing was installed today.",
		Machines: append([]*world.Proc{store}, checkers.Procs...),
		Views: []View{
			{"changes", "What was changed lately.", text("1 minute ago: a policy for project b was edited by an automatic job", "2 weeks ago: checkers installed with a new quota check. It can be switched off")},
			{"policies", "The policies that the checkers load.", func() string { return string(policyFile(check, last)) }},
			{"store-queue", "How many reads are waiting at the policy store. It does two at a time, about 16 a second. Checkers give up after 0.3 seconds.", func() string {
				n, err := world.Quick("GET", store.URL+"/waiting", "")
				if err != nil {
					return "The store doesn't answer."
				}
				return n + " reads are waiting"
			}},
		},
		Actions: []Action{
			restartAll("restart-checkers", checkers.Procs),
			{"switch-check-off", "Switch the new quota check off everywhere.", "", func(string) string { check = false; send(); return "The quota check is off." }},
			{"take-policy-back", "Put the policy of project b back to what it was.", "", func(string) string { last = full; send(); return "The old policy is back." }},
			{"limit-store", "Let only a few checkers at a time read the store, from a fresh copy of the database. The others are refused at once.", "", func(string) string {
				world.Quick("POST", store.URL+"/move", "")
				return "Done."
			}},
		},
		Repaired: "They found the cause within ten minutes and had the check switched off everywhere after about 40. In the largest region the checkers then overloaded their database by starting all at once, so engineers limited how many could start and sent the reads to other databases.",
	}
}
