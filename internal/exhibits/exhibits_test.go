package exhibits

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/builtbyshailendra/outage-museum/internal/pg"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

func TestMain(m *testing.M) {
	if world.RunRole() { // the exhibits start this test program again as their servers
		return
	}
	os.Exit(m.Run())
}

// play runs an exhibit and returns what was damaged and everything that its processes printed.
func play(t *testing.T, id string, on ...world.Safeguard) (world.Record, string) {
	t.Helper()
	e, ok := Find(id)
	if !ok {
		t.Fatal("no exhibit called", id)
	}
	if _, err := exec.LookPath(pg.Bin("postgres")); err != nil && e.NeedsPostgres {
		t.Skip("PostgreSQL isn't installed")
	}
	dir, err := os.MkdirTemp("", "museum-test-") // not t.TempDir: PostgreSQL may run as another user
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	r := e.Play(world.New(dir, nil, on...)) // this closes the world too
	var said strings.Builder
	for _, pattern := range []string{"*/log", "*.log", "mail-refused"} {
		files, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, f := range files {
			b, _ := os.ReadFile(f)
			said.Write(b)
		}
	}
	return r, said.String()
}

// Every outage has to break for the documented reason, and has to stay whole with the safeguard that fits it.
func TestOutages(t *testing.T) {
	for _, x := range []struct {
		id      string
		atLeast float64 // it must do at least this much damage
		says    string  // and this must be in the logs: the real error, not a made-up one
		fix     world.Safeguard
		atMost  float64 // with the fix
	}{
		{"facebook-2010", 40, "canceling statement due to user request", world.LastGood, 2},
		{"knight-2012", 500, "", world.Fence, 0},
		{"gitlab-2017", 200, "aborting because of server version mismatch", world.SecondCopy, 0},
		{"github-2018", 10, "selected new timeline ID: 2", world.SecondCopy, 0},
		{"cloudflare-2019", 30, "", world.TimeLimit, 5},
		{"facebook-2021", 50, "I can't reach the data centre", world.Cap, 2},
		{"crowdstrike-2024", 40, "index out of range [20] with length 20", world.TryFirst, 2},
		{"google-2025", 40, "nil pointer dereference", world.TryFirst, 2},
		{"aws-2025", 40, "which doesn't exist", world.Fence, 2},
		{"cloudflare-2025", 30, "index out of range [200] with length 200", world.LastGood, 6},
		{"cloudflare-2026", 20, "", world.TryFirst, 2},
		{"ripe-2026", 5, "certificate has expired or is not yet valid", world.LastGood, 1},
	} {
		t.Run(x.id, func(t *testing.T) {
			r, said := play(t, x.id)
			t.Logf("as it happened: %.1f", r.Damage)
			if r.Damage < x.atLeast {
				t.Errorf("damage is %.1f, but the outage should do at least %.1f", r.Damage, x.atLeast)
			}
			if !strings.Contains(said, x.says) {
				t.Errorf("nothing said %q, only:\n%s", x.says, said[max(0, len(said)-3000):])
			}
			r, _ = play(t, x.id, x.fix)
			t.Logf("with %s: %.1f", x.fix, r.Damage)
			if r.Damage > x.atMost {
				t.Errorf("with %s the damage is still %.1f", x.fix, r.Damage)
			}
		})
	}
}

// Some results are surprising, so they are tested too.
func TestSurprises(t *testing.T) {
	t.Run("undoing the change makes Knight worse", func(t *testing.T) {
		plain, _ := play(t, "knight-2012")
		undone, _ := play(t, "knight-2012", world.AutoUndo)
		if undone.Damage < 1.2*plain.Damage {
			t.Errorf("%.0f with the undo, %.0f without", undone.Damage, plain.Damage)
		}
	})
	t.Run("sending the old file again doesn't reach a computer that can't start", func(t *testing.T) {
		if r, _ := play(t, "crowdstrike-2024", world.AutoUndo); r.Damage < 40 {
			t.Errorf("only %.1f%% failed", r.Damage)
		}
	})
	t.Run("nobody at GitHub sees an error while orders go missing", func(t *testing.T) {
		r, _ := play(t, "github-2018")
		if r.Damage < 10 || r.Failed() > 5 {
			t.Errorf("%.0f orders missing, %.1f%% of requests failed", r.Damage, r.Failed())
		}
	})
}

// The page and the README are made from these texts, so none may be missing.
func TestEveryExhibitIsExplained(t *testing.T) {
	names := map[world.Safeguard]bool{}
	for _, g := range world.Safeguards {
		names[g.ID] = true
	}
	for _, e := range All {
		for what, s := range map[string]string{"company": e.Company, "title": e.Title, "date": e.Date, "source": e.Source,
			"unit": e.Unit, "what happened": e.Happened, "what runs": e.Rebuilt, "what's different": e.Different} {
			if s == "" {
				t.Errorf("%s doesn't say its %s", e.ID, what)
			}
		}
		if !strings.HasPrefix(e.Source, "https://") {
			t.Errorf("%s has no link to its report", e.ID)
		}
		for g := range e.Places {
			if !names[g] {
				t.Errorf("%s: there is no safeguard %q", e.ID, g)
			}
			if e.Nowhere[g] != "" {
				t.Errorf("%s: %s can't have a place and no place", e.ID, g)
			}
		}
		for g := range e.Why {
			if e.Places[g] == "" {
				t.Errorf("%s explains %s, which has no place in it", e.ID, g)
			}
		}
	}
}
