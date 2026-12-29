package exhibits

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/pg"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var cloudflare2025 = Exhibit{
	ID: "cloudflare-2025", Company: "Cloudflare", Title: "The file that doubled", Date: "18 November 2025",
	Source: "https://blog.cloudflare.com/18-november-2025-outage/",
	Unit:   failedRequests,
	Took:   "About three hours, and six until everything was well",
	Happened: "A job asked a database for the list of columns in one table and turned it into a settings file, every five minutes. A change to database permissions made a second copy of the table visible, " +
		"so every column came back twice. The file grew past the 200 entries that the web servers had room for, and they crashed. " +
		"Because the database servers were changed one by one, good and bad files took turns, and the site came back and went away again.",
	Rebuilt: "Two PostgreSQL databases, each with the table in two schemas. The job runs the same kind of query, without naming the schema, and PostgreSQL really does list the columns twice once the second schema is readable. " +
		"Five web servers have room for 200 entries and give up with a real crash.",
	Different: "The database was ClickHouse, and the web servers were written in Rust. Our table has 110 columns. Cloudflare used about 60 entries and says only that the file more than doubled. The job runs every second.",
	Places: map[world.Safeguard]string{
		world.Staged:   "Each new file goes to one server first.",
		world.TryFirst: "A spare server loads the file before it's published.",
		world.LastGood: "A server that crashed on a file starts from the file before it.",
		world.AutoUndo: "The last file is taken back as soon as requests fail.",
		world.Cap:      "The job may not change more than a fifth of the file at once.",
		world.Backoff:  "Servers wait longer between restarts.",
	},
	Why: map[world.Safeguard]string{
		world.LastGood: "Each server crashed once on the bad file, then left it alone.",
		world.AutoUndo: "Each bad file was taken back, and then the job made another one.",
		world.Backoff:  "Servers were still waiting when a good file was already there.",
	},
	NeedsPostgres: true,
	Run:           runCloudflare2025,
	Live:          liveCloudflare2025,
}

func init() {
	world.Roles["web-server"] = func(self world.Self) {
		var features atomic.Int64
		mux := http.NewServeMux()
		self.LoadData(mux, func(data []byte) error {
			var room [200]string // set aside once, at the start
			for i, line := range strings.Split(string(data), "\n") {
				room[i] = line // nobody expected a 201st
			}
			features.Store(int64(len(room)))
			return nil
		})
		mux.HandleFunc("GET /page", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "page", features.Load()) })
		self.Serve(mux)
	}
}

// features is everything around the settings file: two databases, the job that builds it, and the web servers.
type features struct {
	db      *pg.Server
	servers *world.Fleet
	known   []byte // a file that works

	mu      sync.Mutex
	off     bool
	history []string
	taken   bool // the change of the permissions
}

const entries = "http_requests_features"

func size(file []byte) int { return len(strings.Split(string(file), "\n")) }

func newFeatures(w *world.World) *features {
	x := &features{db: pg.New(filepath.Join(w.Dir, "db"), "max_connections=20")}
	w.Cleanup(x.db.Stop)
	columns := []string{}
	for i := range 110 {
		columns = append(columns, fmt.Sprintf("feature_%03d float", i))
	}
	table := entries + " (" + strings.Join(columns, ", ") + ")"
	x.db.Exec("postgres", "create role job login", "create database node_a", "create database node_b")
	nodes := []string{"node_a", "node_b"}
	for _, n := range nodes {
		x.db.Exec(n, "create schema r0", "create table public."+table, "create table r0."+table, "grant select on public."+entries+" to job")
	}
	// The query is right as long as there's one table with this name. Nothing says which schema.
	build := func(node string) []byte {
		c := pg.Open(pg.URL(x.db.Port, node, "job"))
		defer c.Close()
		names, err := pg.Column(context.Background(), c,
			"select column_name from information_schema.columns where table_name = '"+entries+"' order by column_name")
		world.Must(err)
		return []byte(strings.Join(names, "\n"))
	}

	x.known = build("node_a")
	last := x.known
	x.servers = w.NewFleet("web-server", 5, last, ask("/page"))
	w.Begin()
	w.Load(80, fromFleet(x.servers, "/page"))

	run := 0
	w.Every(time.Second, func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		if x.off {
			return
		}
		run++
		node := nodes[run%2]
		file := build(node)
		x.history = append(x.history, fmt.Sprintf("%s: %d entries", node, size(file)))
		if w.Has(world.Cap) {
			if err := world.Allowed(size(file)-size(last), size(last), 0.2); err != nil {
				w.Note("safeguard: the new file is %v", err)
				return
			}
		}
		if x.servers.Publish("the new file", file) {
			last = file
		}
	})
	return x
}

// permit lets the job see the second schema of a database, and forbid takes that back.
func (x *features) permit(node string) {
	x.db.Exec(node, "grant usage on schema r0 to job", "grant select on r0."+entries+" to job")
}
func (x *features) forbid(node string) {
	x.db.Exec(node, "revoke select on r0."+entries+" from job", "revoke usage on schema r0 from job")
}

func (x *features) stopJob() { x.mu.Lock(); x.off = true; x.mu.Unlock() }

func runCloudflare2025(w *world.World) world.Record {
	x := newFeatures(w)

	w.Until(1 * sec)
	w.Note("permissions change on the first database: the job can now see the second schema")
	x.permit("node_a")

	w.Until(5 * sec)
	w.Note("permissions change on the second database too: now every file is bad")
	x.permit("node_b")

	w.Until(7500 * ms)
	x.stopJob()
	w.Note("engineers stop the job and put back a file that they know is good")
	x.servers.Force(x.known)
	return w.Finish(9500 * ms)
}

func liveCloudflare2025(w *world.World) *Shift {
	x := newFeatures(w)
	w.Until(2 * sec)
	x.permit("node_a")
	w.Go(func() { // the second database follows a little later, unless somebody took the change back
		w.Until(12 * sec)
		x.mu.Lock()
		defer x.mu.Unlock()
		if w.Context().Err() == nil && !strings.HasPrefix(x.change(), "taken") {
			x.permit("node_b")
		}
	})
	return &Shift{
		Pager:    "The site goes away and comes back by itself, every few seconds. The web servers crash. The status page is down too, so it might be an attack.",
		Machines: x.servers.Procs,
		Views: []View{
			{"changes", "What was changed today.", func() string {
				x.mu.Lock()
				defer x.mu.Unlock()
				return "1 minute ago: permissions on the databases made more precise, one database at a time. Accounts now see the tables that they really use (" + x.change() + ")"
			}},
			{"traffic", "Where the requests come from.", text("The usual countries, the usual amount.")},
			{"settings-file", "The settings file that the web servers load.", func() string {
				return fmt.Sprintf("The newest one has %d entries, one for each column of a table that the job looks up by its name.", size(x.servers.Current()))
			}},
			{"file-job", "What the job that builds the settings file did lately. It runs every second.", func() string {
				x.mu.Lock()
				defer x.mu.Unlock()
				state := "running"
				if x.off {
					state = "stopped"
				}
				return state + "\n" + strings.Join(x.history[max(0, len(x.history)-6):], "\n")
			}},
		},
		Actions: []Action{
			restartAll("restart-servers", x.servers.Procs),
			{"stop-file-job", "Stop the job that builds the settings file. The servers keep the newest file.", "", func(string) string { x.stopJob(); return "The job is stopped." }},
			{"old-file", "Give all servers yesterday's settings file.", "", func(string) string { x.servers.Force(x.known); return "Yesterday's file is on every server." }},
			{"undo-permissions", "Take the change of the database permissions back.", "", func(string) string {
				x.mu.Lock()
				defer x.mu.Unlock()
				x.taken = true
				x.forbid("node_a")
				x.forbid("node_b")
				return "The permissions are as they were."
			}},
		},
		Repaired: "They suspected an attack at first, because the site came and went. After about three hours they stopped the job, put an old file in its place by hand and restarted the web servers.",
	}
}

func (x *features) change() string {
	if x.taken {
		return "taken back"
	}
	return "in progress"
}
