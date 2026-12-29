package exhibits

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/pg"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var github2018 = Exhibit{
	ID: "github-2018", Company: "GitHub", Title: "Forty-three seconds", Date: "21 October 2018",
	Source: "https://github.blog/2018-10-30-oct21-post-incident-analysis/",
	Unit:   "saved orders missing",
	Took:   "24 hours and 11 minutes",
	Happened: "The network between GitHub's two coasts broke for 43 seconds. A tool saw that the main databases were gone and made the copies on the other coast the new main ones. " +
		"The old ones still held writes that had never been copied. Now each side had data that the other lacked. GitHub ran slow and partly out of date for 24 hours to put it right.",
	Rebuilt: "Two PostgreSQL servers, the second one following the first over a wire that we can cut. Users save 100 orders a second. When the wire is cut, a tool waits 0.4 seconds, promotes the follower and sends everybody there. " +
		"At the end we look for every order that a user was told is saved.",
	Different: "GitHub used MySQL and kept both sets of writes, so most of the missing ones could be put back by hand. The wire is cut for 0.8 seconds.",
	Places: map[world.Safeguard]string{
		world.SecondCopy: "An order counts as saved when the follower has it too.",
		world.Fence:      "The main database needs a permit that runs out after 0.2 seconds. Without it, it refuses writes.",
		world.Cap:        "The tool may not move the databases to the other coast by itself.",
		world.AutoUndo:   "The switch is taken back as soon as requests fail.",
	},
	Why: map[world.Safeguard]string{
		world.AutoUndo:   "Nobody's requests failed after the switch, so no alarm went off. The loss was silent.",
		world.Fence:      "Only what was saved in the 0.2 seconds before the permit ran out is missing.",
		world.Cap:        "The network came back by itself, so there was nothing to lose. If the east coast had really been gone, a person would have had to decide.",
		world.SecondCopy: "Orders that couldn't be copied weren't confirmed. Users got errors for about half a second instead.",
	},
	Nowhere: map[world.Safeguard]string{
		world.Drill: "The missing orders were only seconds old. No backup had them.",
	},
	NeedsPostgres: true,
	Run:           runGitHub,
}

func runGitHub(w *world.World) world.Record {
	const settings = "max_connections=80"
	east := pg.New(filepath.Join(w.Dir, "east"), settings)
	w.Cleanup(east.Stop)
	east.Exec("postgres", "create table orders (id int primary key)")
	coast := newWire(w, "127.0.0.1:"+east.Port)
	east.Copy(filepath.Join(w.Dir, "west"), coast.Port, true)
	west := pg.Start(filepath.Join(w.Dir, "west"), settings)
	w.Cleanup(west.Stop)
	if w.Has(world.SecondCopy) {
		for { // only once the follower follows
			db := east.Open("postgres")
			n, _ := pg.Column(context.Background(), db, "select pid from pg_stat_replication where state = 'streaming'")
			db.Close()
			if len(n) > 0 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		east.Exec("postgres", "alter system set synchronous_standby_names = '*'", "select pg_reload_conf()")
	}

	pool := func(s *pg.Server) *sql.DB {
		db := s.Open("postgres")
		db.SetMaxIdleConns(30)
		db.SetMaxOpenConns(60)
		return db
	}
	dbEast, dbWest := pool(east), pool(west)
	defer dbEast.Close()
	defer dbWest.Close()
	var main atomic.Pointer[sql.DB]
	main.Store(dbEast)
	var permit atomic.Int64 // the moment until which the east may write
	var cut atomic.Bool
	permit.Store(1 << 62)

	var mu sync.Mutex
	saved := map[int]bool{}
	w.Begin()
	w.Load(100, func(ctx context.Context, i int) error {
		db := main.Load()
		if db == dbEast && time.Now().UnixNano() > permit.Load() {
			return context.DeadlineExceeded // refused: no permit
		}
		_, err := db.ExecContext(ctx, "insert into orders values ($1)", i)
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			mu.Lock()
			saved[i] = true
			mu.Unlock()
		}
		return err
	})
	if w.Has(world.Fence) {
		permit.Store(time.Now().Add(200 * time.Millisecond).UnixNano())
		w.Every(20*time.Millisecond, func() {
			if !cut.Load() { // the permit is given out by the tool, on the far side of the wire
				permit.Store(time.Now().Add(200 * time.Millisecond).UnixNano())
			}
		})
	}

	w.Until(2 * sec)
	w.Note("the network between the coasts breaks")
	cut.Store(true)
	coast.Cut(true)

	w.Until(2400 * ms)
	switched := !w.Has(world.Cap)
	if switched {
		w.Note("the tool can't see the east coast, so the west coast becomes the main one")
		west.Exec("postgres", "select pg_promote()")
		main.Store(dbWest)
		w.Changed(func() { main.Store(dbEast) })
	} else {
		w.Note("safeguard: the tool may not switch coasts by itself, so it calls somebody instead")
	}

	w.Until(2800 * ms)
	coast.Cut(false)
	cut.Store(false)
	if switched {
		w.Note("the network is back, and now each coast has orders that the other lacks")
	} else {
		w.Note("the network is back, and the west coast catches up")
	}

	r := w.Finish(5 * sec)
	ids, err := pg.Column(context.Background(), main.Load(), "select id from orders")
	world.Must(err)
	missing := len(saved)
	have := map[string]bool{}
	for _, id := range ids {
		have[id] = true
	}
	for i := range saved {
		if have[itoa(i)] {
			missing--
		}
	}
	r.Damage = float64(missing)
	return r
}
