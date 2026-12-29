package exhibits

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/pg"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

func itoa(i int) string { return strconv.Itoa(i) }

var gitlab2017 = Exhibit{
	ID: "gitlab-2017", Company: "GitLab", Title: "The backup that wasn't", Date: "31 January 2017",
	Source: "https://about.gitlab.com/blog/2017/02/10/postmortem-of-database-outage-of-january-31/",
	Unit:   "saved projects lost",
	Took:   "About 18 hours",
	Happened: "Late at night an engineer meant to empty the folder of a broken database copy, and emptied the main database's folder instead. The daily backups turned out not to exist. " +
		"The backup program was an older version than the database and refused to run, and the emails that said so were rejected by the mail server. GitLab went back to a copy that happened to be six hours old.",
	Rebuilt: "A PostgreSQL server, a copy of it made at the start, and a backup every second with the real pg_dump. The connection tells pg_dump that the server is one version newer, so it refuses with its own real message. " +
		"Then the server's data folder is really deleted.",
	Different: "Five seconds here stand for six hours. A version number is changed on the way, because we don't ship two versions of PostgreSQL.",
	Places: map[world.Safeguard]string{
		world.Drill:      "Every backup is restored on a spare server and its rows are counted. If that fails, somebody is woken up.",
		world.SecondCopy: "A project counts as saved when the log on another machine has it too.",
	},
	Why: map[world.Safeguard]string{
		world.Drill:      "The newest backup was up to a second old, so what came after it is lost.",
		world.SecondCopy: "The log on the other machine had every project.",
	},
	Nowhere: map[world.Safeguard]string{
		world.Cap:      "Emptying the whole folder was the right step. It was the wrong server.",
		world.AutoUndo: "Nothing can take back a deleted folder.",
		world.Staged:   "The command was meant for one server, and it ran on one server.",
	},
	NeedsPostgres: true,
	Run:           runGitLab,
}

// newerVersion makes a server say that it's one major version newer than it is.
func newerVersion(b []byte) []byte {
	key := []byte("server_version\x00")
	i := bytes.Index(b, key)
	if i < 0 {
		return b
	}
	i += len(key)
	if major, err := strconv.Atoi(string(b[i : i+2])); err == nil {
		copy(b[i:], strconv.Itoa(major+1))
	}
	return b
}

func runGitLab(w *world.World) world.Record {
	at := func(name string) string { return filepath.Join(w.Dir, name) }
	const settings = "max_connections=80"
	db := pg.New(at("main"), settings)
	w.Cleanup(db.Stop)
	db.Exec("postgres", "create table projects (id int primary key)")
	mismatch := newWire(w, "127.0.0.1:"+db.Port)
	mismatch.change = newerVersion
	pg.Folder(at("backups"))
	pg.Folder(at("log-copy"))
	db.Copy(at("old-copy"), db.Port, false)
	var spare *pg.Server
	if w.Has(world.Drill) {
		spare = pg.New(at("spare"))
		w.Cleanup(spare.Stop)
	}
	if w.Has(world.SecondCopy) {
		log := pg.Command(w.Context(), "pg_receivewal", "-h", "127.0.0.1", "-p", db.Port, "-U", "museum", "-D", at("log-copy"), "--synchronous")
		world.Must(log.Start())
		defer log.Wait()
		c := db.Open("postgres")
		for {
			if n, _ := pg.Column(w.Context(), c, "select pid from pg_stat_replication where state = 'streaming'"); len(n) > 0 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		c.Close()
		db.Exec("postgres", "alter system set synchronous_standby_names = 'pg_receivewal'", "select pg_reload_conf()")
	}

	users := db.Open("postgres")
	users.SetMaxIdleConns(30)
	users.SetMaxOpenConns(60)
	defer users.Close()
	var mu sync.Mutex
	saved := map[int]bool{}
	var down atomic.Bool
	w.Begin()
	w.Load(60, func(ctx context.Context, i int) error {
		if down.Load() {
			return context.Canceled
		}
		_, err := users.ExecContext(ctx, "insert into projects values ($1)", i)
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

	// The backup job. Its complaints go to a mailbox that refuses them.
	var newest atomic.Pointer[string]
	port, n, told := mismatch.Port, 0, false
	var backup sync.Mutex
	w.Every(time.Second, func() {
		backup.Lock()
		defer backup.Unlock()
		if down.Load() {
			return
		}
		n++
		file := at(fmt.Sprintf("backups/%d.dump", n))
		out, err := pg.Run("pg_dump", "-h", "127.0.0.1", "-p", port, "-U", "museum", "-Fc", "-f", file, "postgres")
		if err != nil {
			refused, ferr := os.OpenFile(at("mail-refused"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			world.Must(ferr)
			refused.WriteString(out)
			refused.Close()
		}
		if spare == nil {
			if err == nil {
				newest.Store(&file)
			}
			return
		}
		name := fmt.Sprint("practice_", n)
		spare.Exec("postgres", "create database "+name)
		if _, err := pg.Run("pg_restore", "-h", "127.0.0.1", "-p", spare.Port, "-U", "museum", "-d", name, file); err != nil {
			if !told {
				told = true
				w.Note("safeguard: the backup can't be restored, so somebody is woken up and installs the right version")
				port = db.Port
			}
			return
		}
		newest.Store(&file)
	})

	w.Until(4900 * ms)
	w.Note("an engineer empties a database folder, on the wrong server")
	world.Must(os.RemoveAll(at("main/base")))
	time.Sleep(100 * time.Millisecond)
	down.Store(true)
	db.Stop()
	r := w.Finish(5200 * ms)

	// Now look for something to restore.
	backup.Lock()
	var restored *pg.Server
	database := "postgres"
	switch file := newest.Load(); {
	case w.Has(world.SecondCopy):
		w.Note("the old copy plus the log on the other machine bring everything back")
		parts, _ := filepath.Glob(at("log-copy/*.partial"))
		for _, p := range parts {
			world.Must(os.Rename(p, strings.TrimSuffix(p, ".partial")))
		}
		pg.Folder(at("old-copy"))
		world.Must(os.WriteFile(at("old-copy/recovery.signal"), nil, 0o644))
		restored = pg.Start(at("old-copy"), settings, "restore_command=cp "+at("log-copy")+"/%f %p")
	case file != nil:
		w.Note("the newest backup works, because it was tried")
		restored = pg.New(at("restored"))
		database = "back"
		restored.Exec("postgres", "create database back")
		_, err := pg.Run("pg_restore", "-h", "127.0.0.1", "-p", restored.Port, "-U", "museum", "-d", database, *file)
		world.Must(err)
	default:
		w.Note("there are no backups. All that's left is the old copy")
		restored = pg.Start(at("old-copy"), settings)
	}
	w.Cleanup(restored.Stop)
	c := restored.Open(database)
	defer c.Close()
	ids, err := pg.Column(context.Background(), c, "select id from projects")
	world.Must(err)
	lost := len(saved)
	for _, id := range ids {
		if i, _ := strconv.Atoi(id); saved[i] {
			lost--
		}
	}
	r.Damage = float64(lost)
	r.Events = w.Events()
	return r
}
