// Package pg runs real PostgreSQL servers for the exhibits that need a database.
package pg

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "github.com/lib/pq"
)

// Server is one PostgreSQL server with its own folder and port.
type Server struct {
	Dir, Port string
	cmd       *exec.Cmd
}

// Bin finds a PostgreSQL program. Debian and Ubuntu keep the server programs outside PATH.
func Bin(name string) string {
	if dirs, _ := filepath.Glob("/usr/lib/postgresql/*/bin/" + name); len(dirs) > 0 {
		sort.Strings(dirs)
		return dirs[len(dirs)-1]
	}
	return name
}

// Command prepares a PostgreSQL program. PostgreSQL refuses to run as root, so as root it runs as "postgres".
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, Bin(name), args...)
	cmd.Dir = "/"
	if uid, gid, ok := other(); ok {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: gid}}
	}
	return cmd
}

func other() (uid, gid uint32, ok bool) {
	if os.Getuid() != 0 {
		return 0, 0, false
	}
	u, err := user.Lookup("postgres")
	if err != nil {
		return 0, 0, false
	}
	a, _ := strconv.Atoi(u.Uid)
	b, _ := strconv.Atoi(u.Gid)
	return uint32(a), uint32(b), true
}

// Folder makes a folder that the database user can write to.
func Folder(path string) string {
	must(os.MkdirAll(path, 0o700))
	if uid, gid, ok := other(); ok {
		must(os.Chown(path, int(uid), int(gid)))
	}
	return path
}

func Run(name string, args ...string) (string, error) {
	out, err := Command(context.Background(), name, args...).CombinedOutput()
	if err != nil {
		err = fmt.Errorf("%s: %w: %s", name, err, bytes.TrimSpace(out))
	}
	return string(out), err
}

func FreePort() string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

// New makes an empty database server in dir and starts it.
func New(dir string, settings ...string) *Server {
	Folder(dir)
	_, err := Run("initdb", "-D", dir, "-U", "museum", "-A", "trust", "-E", "UTF8", "--locale=C", "--no-sync")
	must(err)
	return Start(dir, settings...)
}

// Start starts the server that lives in dir. Settings look like "max_connections=20".
func Start(dir string, settings ...string) *Server {
	s := &Server{Dir: dir, Port: FreePort()}
	args := []string{"-D", dir, "-p", s.Port, "-c", "listen_addresses=127.0.0.1", "-c", "unix_socket_directories=",
		"-c", "fsync=off", "-c", "shared_buffers=16MB", "-c", "wal_level=replica", "-c", "max_wal_senders=5"}
	for _, x := range settings {
		args = append(args, "-c", x)
	}
	s.cmd = Command(context.Background(), "postgres", args...)
	log, err := os.OpenFile(dir+".log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	must(err)
	s.cmd.Stdout, s.cmd.Stderr = log, log
	must(s.cmd.Start())
	log.Close()
	db := s.Open("postgres")
	defer db.Close()
	for range 400 {
		if err = db.Ping(); err == nil {
			return s
		}
		time.Sleep(25 * time.Millisecond)
	}
	b, _ := os.ReadFile(dir + ".log")
	panic("PostgreSQL didn't start: " + string(b))
}

// Stop ends the server at once, like a power cut.
func (s *Server) Stop() {
	if s.cmd.ProcessState == nil {
		s.cmd.Process.Signal(syscall.SIGQUIT)
		done := make(chan struct{})
		go func() { s.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			s.cmd.Process.Kill()
			<-done
		}
	}
}

func (s *Server) URL(db string) string { return URL(s.Port, db, "museum") }

func URL(port, db, user string) string {
	return fmt.Sprintf("host=127.0.0.1 port=%s dbname=%s user=%s sslmode=disable connect_timeout=2", port, db, user)
}

func (s *Server) Open(db string) *sql.DB { return Open(s.URL(db)) }

func Open(url string) *sql.DB { db, err := sql.Open("postgres", url); must(err); return db }

// Exec runs statements, one after another.
func (s *Server) Exec(db string, statements ...string) {
	c := s.Open(db)
	defer c.Close()
	for _, x := range statements {
		if _, err := c.Exec(x); err != nil {
			panic(fmt.Sprintf("%s: %v", x, err))
		}
	}
}

// Column returns the first column of a query as text.
func Column(ctx context.Context, db *sql.DB, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Copy makes a second server's folder from a running one, ready to follow it if follow is set.
func (s *Server) Copy(dir, port string, follow bool) {
	Folder(dir)
	args := []string{"-h", "127.0.0.1", "-p", port, "-U", "museum", "-D", dir, "-c", "fast", "-X", "stream", "--no-sync"}
	if follow {
		args = append(args, "-R")
	}
	_, err := Run("pg_basebackup", args...)
	must(err)
}

func must(err error) {
	if err != nil {
		panic(strings.TrimSpace(err.Error()))
	}
}
