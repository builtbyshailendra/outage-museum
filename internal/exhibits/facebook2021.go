package exhibits

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/names"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var facebook2021 = Exhibit{
	ID: "facebook-2021", Company: "Facebook", Title: "The servers that hid themselves", Date: "4 October 2021",
	Source: "https://engineering.fb.com/2021/10/05/networking-traffic/outage-details/",
	Unit:   failedRequests,
	Took:   "About six hours",
	Happened: "A command that was meant to measure the company's own network took all of it down. The tool that checks such commands had a bug and let it through. " +
		"Facebook's DNS servers then couldn't reach the data centres, decided that they were the broken ones, and took themselves off the internet. " +
		"Engineers couldn't log in, because their tools needed those same names, so people had to travel to the buildings.",
	Rebuilt: "A data centre, four network links as separate processes, and three edge servers that answer DNS and fetch pages over the links. An edge server that can't reach the data centre stops answering DNS. " +
		"The engineers' repair tool first looks up a name, for real. If that fails, the links stay down until somebody gets to the building.",
	Different: "The DNS servers close their port instead of withdrawing internet routes. Getting to the building takes three seconds.",
	Places: map[world.Safeguard]string{
		world.Staged:     "The command runs on one link first, and the link is checked.",
		world.Cap:        "No command may take down more than a quarter of the links.",
		world.AutoUndo:   "Each link takes the change back by itself when nobody can use the site.",
		world.ServeStale: "DNS servers keep answering when they can't reach the data centre.",
	},
	Why: map[world.Safeguard]string{
		world.AutoUndo:   "It took about half a second before the links could be sure that the site was gone.",
		world.ServeStale: "The pages were still gone, because they live in the data centre. But engineers could log in, so the repair came sooner.",
	},
	Nowhere: map[world.Safeguard]string{
		world.TryFirst: "There's no second company network to try it on.",
	},
	Run:  runFacebook2021,
	Live: liveFacebook2021,
}

func init() {
	world.Roles["data-centre"] = func(self world.Self) {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		self.Serve(mux)
	}

	world.Roles["link"] = func(self world.Self) {
		var down atomic.Bool
		mux := http.NewServeMux()
		mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		mux.HandleFunc("POST /down", func(http.ResponseWriter, *http.Request) { down.Store(true) })
		mux.HandleFunc("POST /up", func(http.ResponseWriter, *http.Request) { down.Store(false) })
		mux.HandleFunc("GET /through/", func(w http.ResponseWriter, r *http.Request) {
			if down.Load() {
				panic(http.ErrAbortHandler) // the line goes dead
			}
			page, err := world.Get(r.Context(), self.Args[0]+strings.TrimPrefix(r.URL.Path, "/through"))
			if err != nil {
				panic(http.ErrAbortHandler)
			}
			fmt.Fprint(w, page)
		})
		self.Serve(mux)
	}

	world.Roles["edge"] = func(self world.Self) {
		ip, _, _ := net.SplitHostPort(self.Addr)
		fetch := func(ctx context.Context, path string) (page string, err error) {
			for _, link := range self.Args {
				if page, err = world.Get(ctx, link+"/through"+path); err == nil {
					return page, nil
				}
			}
			return "", err
		}
		var dns net.PacketConn
		open := func() {
			c, err := net.ListenPacket("udp", self.Addr)
			world.Must(err)
			dns = c
			go names.Serve(c, func() []string { return []string{ip} })
		}
		open()
		go func() {
			for failed := 0; ; time.Sleep(100 * time.Millisecond) {
				ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
				_, err := fetch(ctx, "/health")
				cancel()
				if failed++; err == nil {
					failed = 0
				}
				if failed == 3 && dns != nil && !self.Has(world.ServeStale) {
					fmt.Println("I can't reach the data centre, so something is wrong with me. Going away")
					dns.Close()
					dns = nil
				}
				if failed == 0 && dns == nil {
					open()
				}
			}
		}()
		mux := http.NewServeMux()
		mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		mux.HandleFunc("GET /page", func(w http.ResponseWriter, r *http.Request) {
			page, err := fetch(r.Context(), "/page")
			if err != nil {
				http.Error(w, "can't reach the data centre", http.StatusBadGateway)
				return
			}
			fmt.Fprint(w, page)
		})
		self.Serve(mux)
	}
}

// checkCommand is the tool that should have refused. It only looks at commands that are called "drain".
func checkCommand(name string, links int) error {
	if strings.HasPrefix(name, "drain") && links > 1 {
		return fmt.Errorf("%s would take down %d links", name, links)
	}
	return nil
}

// backbone starts the data centre, the links, the edge servers and the users.
func backbone(w *world.World) (links, edges []*world.Proc) {
	centre := w.Start("data-centre", "data-centre")
	centre.Ready()
	var urls []string
	for i := range 4 {
		p := w.Start("link", fmt.Sprint("link-", i+1), centre.URL)
		p.Ready()
		links, urls = append(links, p), append(urls, p.URL)
	}
	_, port, _ := net.SplitHostPort(world.FreeAddr("tcp"))
	for i := range 3 {
		p := w.StartAt(fmt.Sprintf("127.0.0.%d:%s", 21+i, port), "edge", fmt.Sprint("edge-", i+1), urls...)
		p.Ready()
		edges = append(edges, p)
	}
	w.Begin()
	w.Load(80, func(ctx context.Context, i int) error {
		ips, err := names.Lookup(ctx, edges[i%3].Addr, "www.example.")
		if err != nil {
			return err
		}
		_, err = world.Get(ctx, "http://"+net.JoinHostPort(ips[0], port)+"/page")
		return err
	})
	return links, edges
}

// canLogIn is what the engineers' tools do first: look up a name.
func canLogIn(edges []*world.Proc) bool {
	for _, e := range edges {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, err := names.Lookup(ctx, e.Addr, "tools.example.")
		cancel()
		if err == nil {
			return true
		}
	}
	return false
}

func runFacebook2021(w *world.World) world.Record {
	links, edges := backbone(w)
	all := func(what string) {
		for _, l := range links {
			world.Quick("POST", l.URL+what, "")
		}
	}

	w.Until(1 * sec)
	w.Note("a command to measure the network starts, and the checking tool lets it pass")
	world.Must(checkCommand("measure capacity", len(links)))
	func() {
		for i, l := range links {
			if w.Has(world.Cap) {
				if err := world.Allowed(i+1, len(links), 0.25); err != nil {
					w.Note("safeguard: %v, so the command stops", err)
					return
				}
			}
			world.Quick("POST", l.URL+"/down", "")
			if w.Has(world.Staged) {
				if _, err := world.Quick("GET", l.URL+"/through/health", ""); err != nil {
					w.Note("safeguard: the first link went dead, so the command stops and the link comes back")
					world.Quick("POST", l.URL+"/up", "")
					return
				}
			}
		}
		w.Note("all four links are down")
	}()
	w.Changed(func() { all("/up") })

	w.Until(3500 * ms)
	if canLogIn(edges) {
		w.Note("engineers log in from their desks and bring the links up")
		all("/up")
	} else {
		w.Note("engineers can't log in, because their tools can't find the names. Somebody drives to the building")
		w.Until(6500 * ms)
		w.Note("somebody in the building brings the links up")
		all("/up")
	}
	return w.Finish(8 * sec)
}

func liveFacebook2021(w *world.World) *Shift {
	links, edges := backbone(w)
	w.Until(2 * sec)
	for _, l := range links {
		world.Quick("POST", l.URL+"/down", "")
	}
	time.Sleep(700 * ms)
	const noName = "Can't log in: tools.example has no address."
	return &Shift{
		Pager:    "The site is gone. Our names don't resolve anywhere in the world, and the chat and the dashboards are gone too.",
		Machines: append(append([]*world.Proc{}, edges...), links...),
		Views: []View{
			{"changes", "What was changed today.", text("2 minutes ago: \"measure capacity\" was started on the network between the data centres. The checking tool passed it")},
			{"names", "Ask every edge server for our names.", func() string {
				out := []string{}
				for _, e := range edges {
					ctx, cancel := context.WithTimeout(context.Background(), 200*ms)
					ips, err := names.Lookup(ctx, e.Addr, "www.example.")
					cancel()
					if err != nil {
						out = append(out, e.Name+": no answer")
					} else {
						out = append(out, e.Name+": "+strings.Join(ips, ", "))
					}
				}
				return strings.Join(out, "\n")
			}},
			{"links", "The state of the network links.", func() string {
				if !canLogIn(edges) {
					return noName
				}
				return "You're logged in. Every link is reachable."
			}},
		},
		Actions: []Action{
			restartAll("restart-edge-servers", edges),
			{"links-up", "Log in to the network and switch all links on.", "", func(string) string {
				if !canLogIn(edges) {
					return noName
				}
				for _, l := range links {
					world.Quick("POST", l.URL+"/up", "")
				}
				return "All links are on."
			}},
			{"send-somebody", "Send an engineer to the data centre, to switch the links on at the machine. Takes three seconds.", "", func(string) string {
				time.Sleep(3 * sec)
				for _, l := range links {
					world.Quick("POST", l.URL+"/up", "")
				}
				return "The engineer got through the doors and switched all links on."
			}},
		},
		Repaired: "Remote login didn't work without the network and the names, so they sent people into the data centres. The buildings and machines were made hard to get into, and that cost time. Then they brought the load back slowly.",
	}
}
