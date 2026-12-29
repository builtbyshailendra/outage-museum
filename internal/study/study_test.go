package study

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/builtbyshailendra/outage-museum/internal/exhibits"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

func TestJudge(t *testing.T) {
	plain := &Case{Damage: []float64{50, 52, 54}}
	for _, x := range []struct {
		with []float64
		want Verdict
	}{
		{[]float64{0, 0, 1}, Stopped},
		{[]float64{5, 5, 5}, Stopped},
		{[]float64{20, 25, 22}, Smaller},
		{[]float64{48, 53, 51}, Same},
		{[]float64{20, 20, 51}, Same}, // one run as bad as before, so nothing is clear
		{[]float64{80, 90, 85}, Worse},
		{[]float64{53, 90, 95}, Same},
	} {
		if got, _ := Judge(plain, &Case{Damage: x.with}); got != x.want {
			t.Errorf("%v: %s, not %s", x.with, got, x.want)
		}
	}
	if got, _ := Judge(plain, nil); got != NoPlace {
		t.Error(got)
	}
}

func results(t *testing.T) *Results {
	t.Helper()
	r, err := Load("../../" + "results/results.json")
	if err != nil || len(r.Cases) == 0 {
		t.Fatal("no results: ", err)
	}
	return r
}

// The recorded results must cover every outage and every safeguard that has a place in it, the same number of times.
func TestResultsAreComplete(t *testing.T) {
	r := results(t)
	for _, c := range append(Every(), With(r.Chosen())...) {
		got := r.Find(c.Exhibit, c.Safeguards...)
		if got == nil {
			t.Errorf("%s with %s was never run", c.Exhibit, words(c.Safeguards))
		} else if len(got.Damage) != r.Times {
			t.Errorf("%s with %s was run %d times, not %d", c.Exhibit, words(c.Safeguards), len(got.Damage), r.Times)
		}
	}
}

// Whoever reads "no help" or "smaller" wants to know why.
func TestSurprisesAreExplained(t *testing.T) {
	r := results(t)
	for _, e := range exhibits.All {
		for _, g := range world.Safeguards {
			v, _ := Judge(r.Find(e.ID), r.Find(e.ID, g.ID))
			if v != Stopped && v != NoPlace && e.Why[g.ID] == "" {
				t.Errorf("%s with %s: %s, and nothing says why", e.ID, g.ID, v)
			}
		}
	}
}

// The kit on the page has to be one of the smallest, and it was really run: every outage stopped.
func TestTheKitWorks(t *testing.T) {
	r := results(t)
	kits, left := r.Kit()
	if len(left) > 0 {
		t.Error("no single safeguard stops", left)
	}
	if !slices.ContainsFunc(kits, func(k []world.Safeguard) bool { return slices.Equal(k, sorted(r.Chosen())) }) {
		t.Errorf("%v isn't one of the smallest kits: %v", r.Chosen(), kits)
	}
	for _, e := range exhibits.All {
		if v, share := Judge(r.Find(e.ID), r.KitCase(e.ID, r.Chosen())); v != Stopped {
			t.Errorf("%s with the kit: %s (%.0f%%)", e.ID, v, 100*share)
		}
	}
}

func sorted(kit []world.Safeguard) []world.Safeguard {
	var out []world.Safeguard
	for _, g := range world.Safeguards {
		if slices.Contains(kit, g.ID) {
			out = append(out, g.ID)
		}
	}
	return out
}

func TestReadmeAndPageShowTheResults(t *testing.T) {
	r := results(t)
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{Table(r), r.FindingsText()} {
		if !strings.Contains(string(b), part) {
			t.Error("the README is out of date: run \"museum page\"")
		}
	}
	path := t.TempDir() + "/index.html"
	if err := Page(r, path); err != nil {
		t.Fatal(err)
	}
	page, _ := os.ReadFile(path)
	old, _ := os.ReadFile("../../docs/index.html")
	if string(page) != string(old) {
		t.Error("docs/index.html is out of date: run \"museum page\"")
	}
	for _, e := range exhibits.All {
		if !strings.Contains(string(page), e.Title) {
			t.Error("the page doesn't show", e.Title)
		}
	}
}
