package exhibits

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/names"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var aws2025 = Exhibit{
	ID: "aws-2025", Company: "AWS", Title: "The empty address", Date: "20 October 2025",
	Source: "https://aws.amazon.com/message/101925/",
	Unit:   failedRequests,
	Took:   "Two and a half hours for the address, and most of a day for what followed",
	Happened: "DynamoDB's address in us-east-1 is kept up to date by three identical workers. One worker was very slow. It checked that its plan was new, got stuck, and applied the plan much later, when it was old. " +
		"At that moment another worker was deleting old plans, and deleted this one too. The address was left with no servers behind it, and no worker knew how to repair that.",
	Rebuilt: "Three worker processes, a planner that makes a new plan 20 times a second, and a DNS server that answers with real packets. Users look the name up and then call the address. " +
		"One worker is slow between its check and its write.",
	Different: "At AWS the bad timing was luck. Here the slow worker waits for the worst moment, so that it happens every time. The larger trouble that followed in EC2 is not part of this exhibit.",
	Places: map[world.Safeguard]string{
		world.Fence:      "The DNS server refuses a plan that is older than the one in use.",
		world.TimeLimit:  "A worker that takes longer than 0.2 seconds from check to write starts again.",
		world.Cap:        "The clean-up may not remove more than a third of an address's servers at once.",
		world.LastGood:   "The DNS server never swaps a working list for an empty one.",
		world.AutoUndo:   "The address goes back to the plan it had before the last change.",
		world.ServeStale: "Users carry on with the last address that they got.",
	},
	Why: map[world.Safeguard]string{
		world.AutoUndo: "The address was empty for about half a second before the undo.",
	},
	Nowhere: map[world.Safeguard]string{
		world.Staged:   "There is one address for the whole region, so there's nothing smaller to try first.",
		world.TryFirst: "Every plan was right when it was made.",
	},
	Run:  runAWS,
	Live: liveAWS,
}

func init() {
	// The DNS server keeps every plan, and points the address at one of them.
	world.Roles["dns"] = func(self world.Self) {
		var mu sync.Mutex
		plans := map[int][]string{}
		live, before, newest := 0, 0, 0
		var lastList []string
		caught := map[int]chan struct{}{} // closed when a clean-up has just decided to delete this plan
		number := func(r *http.Request, k string) int { n, _ := strconv.Atoi(r.URL.Query().Get(k)); return n }

		conn, err := net.ListenPacket("udp", self.Addr)
		world.Must(err)
		go names.Serve(conn, func() []string {
			mu.Lock()
			defer mu.Unlock()
			if len(plans[live]) == 0 && self.Has(world.LastGood) {
				return lastList
			}
			lastList = plans[live]
			return plans[live]
		})

		mux := http.NewServeMux()
		handle := func(route string, fn func(r *http.Request) (string, error)) {
			mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				s, err := fn(r)
				if err != nil {
					http.Error(w, err.Error(), http.StatusConflict)
					return
				}
				fmt.Fprint(w, s)
			})
		}
		handle("GET /ok", func(*http.Request) (string, error) { return "ok", nil })
		handle("PUT /plan", func(r *http.Request) (string, error) {
			b, _ := io.ReadAll(r.Body)
			newest = number(r, "n")
			plans[newest] = strings.Fields(string(b))
			return "", nil
		})
		handle("GET /newest", func(*http.Request) (string, error) { return strconv.Itoa(newest), nil })
		handle("GET /plans", func(*http.Request) (string, error) {
			var ns []int
			for n := range plans {
				ns = append(ns, n)
			}
			sort.Ints(ns)
			return fmt.Sprintf("plans %d to %d exist, each with %d servers", ns[0], ns[len(ns)-1], len(plans[ns[0]])), nil
		})
		handle("GET /live", func(*http.Request) (string, error) {
			if _, ok := plans[live]; !ok && live > 0 {
				return "", fmt.Errorf("the address points at plan %d, which doesn't exist", live)
			}
			return strconv.Itoa(live), nil
		})
		handle("POST /point", func(r *http.Request) (string, error) {
			n := number(r, "n")
			if _, ok := plans[n]; !ok {
				return "", fmt.Errorf("there is no plan %d", n)
			}
			if self.Has(world.Fence) && n < live {
				return "", fmt.Errorf("plan %d is older than plan %d", n, live)
			}
			if _, ok := plans[live]; !ok && live > 0 && r.URL.Query().Get("by") != "hand" {
				return "", fmt.Errorf("can't replace plan %d, which doesn't exist", live)
			}
			live, before = n, live
			return "", nil
		})
		handle("POST /back", func(*http.Request) (string, error) { live = before; return "", nil })
		mux.HandleFunc("GET /worst-moment", func(w http.ResponseWriter, r *http.Request) {
			c := make(chan struct{})
			mu.Lock()
			caught[number(r, "n")] = c
			mu.Unlock()
			select {
			case <-c:
			case <-r.Context().Done():
			}
		})
		mux.HandleFunc("POST /clean", func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			var old []int
			for n := range plans {
				if n < number(r, "before") {
					old = append(old, n)
				}
			}
			for _, n := range old {
				if c := caught[n]; c != nil {
					close(c)
					delete(caught, n)
				}
			}
			mu.Unlock()
			time.Sleep(30 * time.Millisecond) // the list is made, the deleting comes a moment later
			mu.Lock()
			defer mu.Unlock()
			sort.Ints(old)
			for _, n := range old {
				if servers := len(plans[n]); n == live && self.Has(world.Cap) {
					if err := world.Allowed(servers, servers, 0.34); err != nil {
						fmt.Println(err)
						continue
					}
				}
				delete(plans, n)
			}
		})
		self.Serve(mux)
	}

	// A worker applies the newest plan, then cleans up plans that are much older.
	world.Roles["dns-worker"] = func(self world.Self) {
		dns := self.Args[0]
		slow := filepath.Join(self.Dir, "slow") // the machine is slow, so a restart doesn't help
		go func() {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
			mux.HandleFunc("POST /slow", func(_ http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("on") == "yes" {
					os.WriteFile(slow, nil, 0o644)
				} else {
					os.Remove(slow)
				}
			})
			self.Serve(mux)
		}()
		turn, _ := strconv.Atoi(self.Args[1])
		time.Sleep(time.Duration(turn) * 100 * time.Millisecond) // the workers don't move in step
		for ; ; time.Sleep(300 * time.Millisecond) {
			live, err := world.Quick("GET", dns+"/live", "")
			if err != nil {
				fmt.Println("don't know what to do:", err)
				continue
			}
			newest, err := world.Quick("GET", dns+"/newest", "")
			a, _ := strconv.Atoi(newest)
			b, _ := strconv.Atoi(live)
			if err != nil || a <= b {
				continue
			}
			checked := time.Now() // the plan is new. From here on nobody looks again
			if _, err := os.Stat(slow); err == nil {
				fmt.Println("plan", newest, "is new, but writing is very slow, trying again")
				world.Get(context.Background(), dns+"/worst-moment?n="+newest)
			}
			if self.Has(world.TimeLimit) && time.Since(checked) > 200*time.Millisecond {
				fmt.Println("took too long, starting again")
				continue
			}
			if _, err := world.Quick("POST", dns+"/point?n="+newest, ""); err != nil {
				fmt.Println(err)
				continue
			}
			world.Quick("POST", fmt.Sprintf("%s/clean?before=%d", dns, a-8), "")
		}
	}

	world.Roles["shop"] = func(self world.Self) {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		self.Serve(mux)
	}
}

// region starts the servers, the DNS server, the workers and the users.
func region(w *world.World) (dns *world.Proc, workers []*world.Proc) {
	// Three servers with their own addresses. Linux answers on all of 127.0.0.0/8.
	_, port, _ := net.SplitHostPort(world.FreeAddr("tcp"))
	var servers []string
	for i := range 3 {
		ip := fmt.Sprintf("127.0.0.%d", 11+i)
		w.StartAt(net.JoinHostPort(ip, port), "shop", "server-"+ip).Ready()
		servers = append(servers, ip)
	}
	dns = w.Start("dns", "dns")
	dns.Ready()
	plan := 0
	next := func() {
		plan++
		world.Quick("PUT", fmt.Sprintf("%s/plan?n=%d", dns.URL, plan), strings.Join(servers, " "))
	}
	next()
	world.Quick("POST", dns.URL+"/point?n=1", "")
	w.Every(50*time.Millisecond, next)
	for i := range 3 {
		p := w.Start("dns-worker", fmt.Sprint("worker-", i+1), dns.URL, strconv.Itoa(i))
		p.Ready()
		workers = append(workers, p)
	}

	var last atomic.Pointer[[]string]
	w.Begin()
	w.Load(80, func(ctx context.Context, i int) error {
		ips, err := names.Lookup(ctx, dns.Addr, "database.example.")
		if err == nil {
			last.Store(&ips)
		} else if p := last.Load(); p != nil && w.Has(world.ServeStale) {
			ips = *p
		} else {
			return err
		}
		_, err = world.Get(ctx, "http://"+net.JoinHostPort(ips[i%len(ips)], port)+"/")
		return err
	})
	return dns, workers
}

// waitUntilBroken returns true as soon as the address points at a plan that doesn't exist.
func waitUntilBroken(w *world.World, dns *world.Proc, from time.Duration) bool {
	for i := range 150 {
		w.Until(from + 20*ms*world.D(i))
		if _, err := world.Quick("GET", dns.URL+"/live", ""); err != nil {
			return true
		}
	}
	return false
}

func runAWS(w *world.World) world.Record {
	dns, workers := region(w)
	w.Changed(func() { world.Quick("POST", dns.URL+"/back", "") })

	w.Until(1 * sec)
	w.Note("one of the three workers becomes very slow")
	world.Quick("POST", workers[0].URL+"/slow?on=yes", "")
	broken := waitUntilBroken(w, dns, 1*sec)
	world.Quick("POST", workers[0].URL+"/slow?on=no", "")
	if broken {
		w.Note("its old plan was applied and then deleted: the address is empty, and no worker can repair it")
	} else {
		w.Note("the worker is healthy again, and the address still works")
	}

	w.Until(6 * sec)
	w.Note("engineers set the address by hand")
	newest, _ := world.Quick("GET", dns.URL+"/newest", "")
	world.Quick("POST", dns.URL+"/point?by=hand&n="+newest, "")
	return w.Finish(8 * sec)
}

func liveAWS(w *world.World) *Shift {
	dns, workers := region(w)
	w.Until(2 * sec)
	world.Quick("POST", workers[0].URL+"/slow?on=yes", "") // and it stays slow
	waitUntilBroken(w, dns, 2*sec)
	return &Shift{
		Pager:    "Nobody can connect to the database service. The servers behind it are healthy. The name database.example is the only way in.",
		Machines: append([]*world.Proc{dns}, workers...),
		Views: []View{
			{"changes", "What was changed today.", text("nothing by hand", "all day: a planner writes a new address plan 20 times a second, and three workers apply the newest one and clean up old ones")},
			{"address", "Ask the DNS server for database.example, and which plan it uses.", func() string {
				ctx, cancel := context.WithTimeout(context.Background(), 400*ms)
				defer cancel()
				ips, err := names.Lookup(ctx, dns.Addr, "database.example.")
				answer := strings.Join(ips, ", ")
				if err != nil {
					answer = "no address"
				}
				live, err := world.Quick("GET", dns.URL+"/live", "")
				if err != nil {
					return answer + "\n" + err.Error()
				}
				return answer + "\nit uses plan " + live
			}},
			{"plans", "The address plans that exist.", func() string { s, _ := world.Quick("GET", dns.URL+"/plans", ""); return s }},
		},
		Actions: []Action{
			restartAll("restart-workers", workers),
			{"stop-worker", "Stop a worker for good. The others go on.", "the name of a worker", func(with string) string {
				p, problem := machine(workers, with)
				if p == nil {
					return problem
				}
				p.Stop()
				return p.Name + " is stopped."
			}},
			{"point-address", "Make database.example use a plan, by hand.", "the number of a plan, or newest", func(with string) string {
				if with == "newest" {
					with, _ = world.Quick("GET", dns.URL+"/newest", "")
				}
				if _, err := world.Quick("POST", dns.URL+"/point?by=hand&n="+with, ""); err != nil {
					return "Refused: " + err.Error()
				}
				return "The address uses plan " + with + " now."
			}},
		},
		Repaired: "They saw after about 50 minutes that the address was empty, and set it by hand. Then they switched this automation off in every region of the world until the race was fixed.",
	}
}
