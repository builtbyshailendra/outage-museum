package exhibits

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/pg"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var facebook2010 = Exhibit{
	ID: "facebook-2010", Company: "Facebook", Title: "The repair that did the damage", Date: "23 September 2010",
	Source: "https://engineering.fb.com/2010/09/23/uncategorized/more-details-on-today-s-outage/",
	Unit:   failedRequests,
	Took:   "About two and a half hours",
	Happened: "Web servers checked a setting in the cache, and if it looked wrong they fetched it again from the database. Then somebody saved a wrong value in the database itself. Every server tried to repair it at once, and the database drowned. " +
		"A failed query was treated as a wrong value too, so the setting was thrown out of the cache again. Correcting the value didn't help. They had to switch the whole site off for a while.",
	Rebuilt: "Four web servers, a cache and a PostgreSQL database that works on one query per web server at a time. Every page needs one setting. " +
		"The repair code has the same mistake: an error removes the setting from the cache.",
	Different: "One setting instead of many, 160 pages a second instead of hundreds of thousands of queries, and a query that is slow on purpose (0.2 seconds).",
	Places: map[world.Safeguard]string{
		world.TryFirst:   "A spare web server reads the new value before it's saved.",
		world.LastGood:   "A web server that sees a value it can't use stays with the one before it.",
		world.AutoUndo:   "The old value is saved again as soon as pages fail.",
		world.Backoff:    "After a failed repair, a web server waits longer before the next one.",
		world.Shed:       "Each web server runs one repair at a time. Other pages fail at once and leave the cache alone.",
		world.ServeStale: "If the database gives an error, the last value it gave is used.",
	},
	Why: map[world.Safeguard]string{
		world.AutoUndo:   "The right value came back at once, but by then the errors themselves were emptying the cache.",
		world.Backoff:    "The web servers asked less often, and still often enough to keep the circle going.",
		world.Shed:       "The cache stayed full after the first good answer, so the site came back when the value was corrected.",
		world.ServeStale: "A few pages were too slow, because each one still waited for the database first.",
	},
	Nowhere: map[world.Safeguard]string{
		world.TimeLimit: "There was a time limit. Giving up is what kept the circle going.",
	},
	NeedsPostgres: true,
	Run:           runFacebook2010,
	Live:          liveFacebook2010,
}

func init() {
	world.Roles["cache"] = func(self world.Self) {
		var mu sync.Mutex
		value := ""
		mux := http.NewServeMux()
		mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		mux.HandleFunc("/setting", func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			defer mu.Unlock()
			switch r.Method {
			case "PUT":
				value = string(b)
			case "DELETE":
				value = ""
			}
			fmt.Fprint(w, value)
		})
		self.Serve(mux)
	}

	world.Roles["web"] = func(self world.Self) {
		cache := self.Args[0]
		db := pg.Open(self.Args[1])
		db.SetMaxOpenConns(1)
		var closed atomic.Bool
		var mu sync.Mutex
		last, failures, wait := "", 0, time.Time{}
		repairing := make(chan struct{}, 1)

		setting := func(user context.Context) (string, error) {
			v, err := world.Get(user, cache+"/setting")
			if _, bad := strconv.Atoi(v); err == nil && bad == nil {
				mu.Lock()
				last = v
				mu.Unlock()
				return v, nil
			}
			// The value in the cache is missing or wrong, so it's fetched again.
			mu.Lock()
			old, resting := last, time.Now().Before(wait)
			mu.Unlock()
			if v != "" && old != "" && self.Has(world.LastGood) {
				return old, nil // a value it can't use, so it stays with the one before
			}
			if resting {
				return "", errors.New("waiting before the next repair")
			}
			if self.Has(world.Shed) {
				select {
				case repairing <- struct{}{}:
					defer func() { <-repairing }()
				default:
					return "", errors.New("a repair is already running")
				}
			}
			ctx, cancel := context.WithTimeout(user, 300*time.Millisecond)
			defer cancel()
			var fresh string
			err = db.QueryRowContext(ctx, "select value from settings, pg_sleep(0.2)").Scan(&fresh)
			if err != nil && old != "" && self.Has(world.ServeStale) {
				return old, nil
			}
			_, bad := strconv.Atoi(fresh)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || bad != nil {
				world.Quick("DELETE", cache+"/setting", "") // for an error too, and that's the mistake
				failures++
				if self.Has(world.Backoff) {
					wait = time.Now().Add(world.Wait(true, failures, 100*time.Millisecond, 1500*time.Millisecond))
				}
				return "", errors.Join(err, bad)
			}
			failures = 0
			world.Quick("PUT", cache+"/setting", fresh)
			return fresh, nil
		}

		mux := http.NewServeMux()
		mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		mux.HandleFunc("POST /closed", func(_ http.ResponseWriter, r *http.Request) { closed.Store(r.URL.Query().Get("yes") != "") })
		mux.HandleFunc("GET /page", func(w http.ResponseWriter, r *http.Request) {
			if closed.Load() {
				http.Error(w, "we'll be back soon", http.StatusServiceUnavailable)
				return
			}
			v, err := setting(r.Context())
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			fmt.Fprintln(w, "page with", v, "stories")
		})
		self.Serve(mux)
	}
}

// feed is the site: a database with one setting, a cache, and four web servers.
type feed struct {
	db    *pg.Server
	cache *world.Proc
	web   []*world.Proc
}

func newFeed(w *world.World) *feed {
	x := &feed{db: pg.New(filepath.Join(w.Dir, "db"), "max_connections=30")}
	w.Cleanup(x.db.Stop)
	x.db.Exec("postgres", "create table settings (value text)", "insert into settings values ('25')")
	x.cache = w.Start("cache", "cache")
	x.cache.Ready()
	for i := range 4 {
		p := w.Start("web", fmt.Sprint("web-", i+1), x.cache.URL, x.db.URL("postgres"))
		p.Ready()
		x.web = append(x.web, p)
	}
	x.fill("25")
	w.Begin()
	w.Load(160, func(ctx context.Context, i int) error { _, err := world.Get(ctx, x.web[i%4].URL+"/page"); return err })
	return x
}

func (x *feed) save(v string) { x.db.Exec("postgres", "update settings set value = '"+v+"'") }
func (x *feed) fill(v string) { world.Quick("PUT", x.cache.URL+"/setting", v) }
func (x *feed) saved() string {
	c := x.db.Open("postgres")
	defer c.Close()
	v, err := pg.Column(context.Background(), c, "select value from settings")
	world.Must(err)
	return v[0]
}

// open lets users in, or keeps them all out.
func (x *feed) open(yes bool) {
	how := "/closed?yes=1"
	if yes {
		how = "/closed"
	}
	for _, p := range x.web {
		world.Quick("POST", p.URL+how, "")
	}
}

func runFacebook2010(w *world.World) world.Record {
	x := newFeed(w)

	w.Until(1 * sec)
	w.Note("a new value is saved: \"many\" instead of a number")
	safe := true
	if w.Has(world.TryFirst) {
		other := w.Start("cache", "spare-cache")
		other.Ready()
		trial := pg.New(filepath.Join(w.Dir, "trial"), "max_connections=10")
		w.Cleanup(trial.Stop)
		trial.Exec("postgres", "create table settings (value text)", "insert into settings values ('many')")
		p := w.Start("web", "spare", other.URL, trial.URL("postgres"))
		p.Ready()
		if _, err := world.Quick("GET", p.URL+"/page", ""); err != nil {
			safe = false
			w.Note("safeguard: a spare web server can't use this value, so it isn't saved")
		}
	}
	if safe {
		x.save("many")
		x.fill("many") // the change reaches the cache as well
		w.Changed(func() { x.save("25") })
	}

	w.Until(3 * sec)
	w.Note("somebody puts the right value back")
	x.save("25")

	w.Until(5500 * ms)
	if w.Failing() < 0.2 {
		w.Note("the site works, so there's no need to switch it off")
		return w.Finish(8 * sec)
	}
	w.Note("the site is switched off, so that the database can rest")
	x.open(false)
	w.Until(6500 * ms)
	w.Note("the site is switched on again")
	x.fill("25")
	x.open(true)
	return w.Finish(8 * sec)
}

func liveFacebook2010(w *world.World) *Shift {
	x := newFeed(w)
	w.Until(2 * sec)
	x.save("many")
	x.fill("many")
	return &Shift{
		Pager:    "Almost every page fails. The database is drowning in the same small query, again and again.",
		Machines: append(append([]*world.Proc{}, x.web...), x.cache),
		Views: []View{
			{"changes", "What was changed today.", text("1 minute ago: the setting stories_per_page was changed from 25 to many")},
			{"setting", "The value of stories_per_page in the database and in the cache.", func() string {
				v, _ := world.Quick("GET", x.cache.URL+"/setting", "")
				if v == "" {
					v = "(empty)"
				}
				return "database: " + x.saved() + "\ncache: " + v
			}},
			{"web-code", "How a web server gets the setting.", text(
				"1. Read it from the cache. If it's a number, use it.",
				"2. Otherwise ask the database, one question at a time for each web server, for at most 0.3 seconds.",
				"3. If that gives a number, write it into the cache. If not, or if there was an error, delete it from the cache.")},
		},
		Actions: []Action{
			restartAll("restart-web-servers", x.web),
			{"save-setting", "Save a value for stories_per_page in the database.", "the value", func(with string) string {
				if strings.ContainsAny(with, "'\\;") || len(with) > 20 {
					return "That's not a value."
				}
				x.save(with)
				return "Saved " + with + "."
			}},
			{"fill-cache", "Copy the setting from the database into the cache.", "", func(string) string { x.fill(x.saved()); return "The cache has it now." }},
			{"site-off", "Show everybody a \"we'll be back soon\" page. Nothing reaches the database then.", "", func(string) string { x.open(false); return "The site is off." }},
			{"site-on", "Let everybody in again.", "", func(string) string { x.open(true); return "The site is on." }},
		},
		Repaired: "Putting the right value back wasn't enough, because errors kept emptying the cache. They stopped all traffic to the database, which meant switching the site off, waited until it had recovered, and let people back in slowly.",
	}
}
