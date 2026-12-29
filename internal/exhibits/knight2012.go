package exhibits

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var knight2012 = Exhibit{
	ID: "knight-2012", Company: "Knight Capital", Title: "The eighth server", Date: "1 August 2012",
	Source: "https://www.sec.gov/files/litigation/admin/2013/34-70694.pdf",
	Unit:   "unwanted trades",
	Took:   "About 45 minutes",
	Happened: "Knight put new trading code on its eight servers over several days and missed one. The new code reused an old switch. On the server that was missed, the switch still started a function that had been dead for years, " +
		"and that function no longer noticed when an order was complete. It kept buying and selling. When engineers took the new code off the other seven servers, all eight did it. The loss was over $460 million in about 45 minutes.",
	Rebuilt: "Eight order routers, seven with the new code and one with the old. Customers' orders of ten trades each arrive with the switch on. " +
		"The old code counts filled trades in the wrong place, so it never stops. After a while engineers do what Knight's did and go back to the old code everywhere.",
	Different: "There is no money, only trades that nobody asked for. An old router sends almost 100 a second for each order.",
	Places: map[world.Safeguard]string{
		world.Staged:    "The new code goes to one server first, and it's watched before the rest follow.",
		world.TryFirst:  "The new code handles a real order on a spare server before it's installed.",
		world.AutoUndo:  "The new code is taken off again as soon as trades go wrong.",
		world.Fence:     "Every order says which version of the code it needs, and older routers refuse it.",
		world.Cap:       "A router can't send more trades than its customers asked for.",
		world.TimeLimit: "An order that isn't complete after half a second is stopped.",
		world.LastGood:  "A router that crashes on the new code goes back to the old code.",
	},
	Why: map[world.Safeguard]string{
		world.Staged:    "The new code was fine, and the market was still closed. The problem was the server that nobody touched.",
		world.TryFirst:  "The new code passed, and rightly so. The old code on the eighth server was never tried.",
		world.LastGood:  "Nothing crashed. The old code did what it was told.",
		world.AutoUndo:  "Taking back the new code put the old code on all eight servers. Knight's engineers did the same thing by hand.",
		world.TimeLimit: "Each runaway order was stopped after half a second. By then it had done some harm.",
	},
	Run:  runKnight,
	Live: liveKnight,
}

func init() {
	// A router turns one customer order into many small trades, sent to the exchange.
	world.Roles["router"] = func(self world.Self) {
		exchange := self.Args[0]
		var newCode atomic.Bool
		var asked, sent atomic.Int64
		mux := http.NewServeMux()
		self.LoadData(mux, func(data []byte) error { newCode.Store(string(data) == "new"); return nil })
		trade := func(order string) bool {
			if self.Has(world.Cap) && sent.Load() >= asked.Load() {
				fmt.Println("refused: more trades than customers asked for")
				return false
			}
			sent.Add(1)
			world.Quick("POST", exchange+"/trade?order="+order, "")
			return true
		}
		mux.HandleFunc("POST /order", func(w http.ResponseWriter, r *http.Request) {
			want, _ := strconv.Atoi(r.URL.Query().Get("trades"))
			id := r.URL.Query().Get("id")
			if self.Has(world.Fence) && r.URL.Query().Get("needs") == "new" && !newCode.Load() {
				http.Error(w, "this router has the old code", http.StatusConflict)
				return
			}
			asked.Add(int64(want))
			began := time.Now()
			if newCode.Load() { // the switch means: new kind of order
				go func() {
					for range want {
						trade(id)
					}
				}()
				return
			}
			go func() { // the switch means: the old test function
				filled := 0
				for filled < want {
					if self.Has(world.TimeLimit) && time.Since(began) > 500*time.Millisecond {
						fmt.Println("stopped: the order took too long")
						return
					}
					if !trade(id) {
						return
					}
					time.Sleep(10 * time.Millisecond)
					// "filled" used to be counted here. That line was moved years ago, and nobody tried this function again.
				}
			}()
		})
		mux.HandleFunc("GET /code", func(w http.ResponseWriter, _ *http.Request) {
			if newCode.Load() {
				fmt.Fprint(w, "new")
			} else {
				fmt.Fprint(w, "old")
			}
		})
		self.Serve(mux)
	}
}

// market is the exchange, the routers and the customers. A trade is wanted if its order still needs one.
type market struct {
	routers *world.Fleet
	all     []*world.Proc
	closed  atomic.Bool

	mu       sync.Mutex
	last     int
	needs    map[string]int // trades that each order still needs
	unwanted int
}

func newMarket(w *world.World) *market {
	x := &market{needs: map[string]int{}}
	exchange := http.NewServeMux()
	exchange.HandleFunc("POST /trade", func(_ http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("order")
		x.mu.Lock()
		wanted := x.needs[id] > 0
		x.needs[id]--
		if !wanted {
			x.unwanted++
		}
		x.mu.Unlock()
		w.Count(w.Now(), wanted)
	})
	probe := func(url string) error { return x.order(url, 1) } // one small order, with the switch on
	x.routers = w.NewFleet("router", 8, []byte("old"), probe, w.ServeHere(exchange))
	x.all = x.routers.Procs
	w.Begin()
	return x
}

// order sends a customer's order to a router, with the switch on.
func (x *market) order(url string, trades int) error {
	x.mu.Lock()
	x.last++
	id := strconv.Itoa(x.last)
	x.needs[id] = trades
	x.mu.Unlock()
	_, err := world.Quick("POST", fmt.Sprintf("%s/order?needs=new&trades=%d&id=%s", url, trades, id), "")
	return err
}

// install puts the new code on seven servers.
func (x *market) install() {
	x.routers.Procs = x.all[:7]
	x.routers.Publish("the new code", []byte("new"))
}

// openMarket sends ten orders a second, to one router after the other. If one refuses, the next one gets the order.
func (x *market) openMarket(w *world.World) {
	i := 0
	w.Every(100*time.Millisecond, func() {
		if x.closed.Load() {
			return
		}
		if x.order(x.all[i%8].URL, 10) != nil {
			x.order(x.all[(i+1)%8].URL, 10)
		}
		i++
	})
}

func runKnight(w *world.World) world.Record {
	x := newMarket(w)

	w.Until(500 * ms)
	w.Note("the new code is installed, but one server is missed")
	x.install()

	w.Until(1500 * ms)
	w.Note("the market opens, and orders arrive with the switch on")
	x.openMarket(w)

	w.Until(4 * sec)
	w.Note("engineers take the new code off the other seven servers")
	x.routers.Force([]byte("old"))

	w.Until(6 * sec)
	w.Note("everything is switched off")
	x.closed.Store(true)
	for _, p := range x.all {
		p.Stop()
	}
	r := w.Finish(6500 * ms)
	r.Damage = float64(x.unwanted)
	return r
}

func liveKnight(w *world.World) *Shift {
	x := newMarket(w)
	x.install()
	w.Until(1 * sec)
	x.openMarket(w)
	w.Until(3 * sec)
	return &Shift{
		Pager:    "We're buying and selling far more than our customers asked for, and it costs money every second. The market opened a moment ago.",
		Machines: x.all,
		Views: []View{
			{"changes", "What was changed today.", text("before the market opened: new code installed on the routers. The installer says: 7 done, 0 errors", "the new code uses a switch in each order that an old function used to have")},
			{"trades", "Trades that nobody asked for, up to now.", func() string {
				x.mu.Lock()
				defer x.mu.Unlock()
				return fmt.Sprint(x.unwanted)
			}},
			{"code", "The version of the code on each router.", func() string {
				out := []string{}
				for _, p := range x.all {
					v, err := world.Quick("GET", p.URL+"/code", "")
					if err != nil {
						v = "doesn't answer"
					}
					out = append(out, p.Name+": "+v)
				}
				return strings.Join(out, "\n")
			}},
		},
		Actions: []Action{
			{"take-new-code-off", "Put the old code back on every router.", "", func(string) string {
				x.routers.Force([]byte("old"))
				return "The old code is on all routers."
			}},
			{"install-new-code", "Install the new code on one router and restart it.", "the name of a router", func(with string) string {
				p, problem := machine(x.all, with)
				if p == nil {
					return problem
				}
				p.Put([]byte("new"))
				p.Restart()
				return "The new code is on " + p.Name + "."
			}},
			{"stop-router", "Stop a router for good. The others take its orders.", "the name of a router", func(with string) string {
				p, problem := machine(x.all, with)
				if p == nil {
					return problem
				}
				p.Stop()
				return p.Name + " is stopped."
			}},
		},
		Repaired: "They took the new code off the seven servers that had it. That made it worse, because now all eight ran the old function. After about 45 minutes they stopped the system.",
	}
}
