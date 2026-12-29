// Package study runs every safeguard against every outage, several times, and says what it did.
package study

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/exhibits"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

// Case is one outage with some safeguards on, and what came out of each run.
type Case struct {
	Exhibit    string            `json:"exhibit"`
	Safeguards []world.Safeguard `json:"safeguards"`
	Damage     []float64         `json:"damage"`
	Failed     []float64         `json:"failed"` // % of requests, also where the damage is something else
	Middle     world.Record      `json:"middle"` // the run in the middle, to look at

	records []world.Record
}

// Results is everything that is kept in results/results.json.
type Results struct {
	Date    string  `json:"date"`
	Machine string  `json:"machine"`
	Times   int     `json:"times"`
	Cases   []*Case `json:"cases"`
}

func (c *Case) is(exhibit string, on ...world.Safeguard) bool {
	return c.Exhibit == exhibit && slices.Equal(c.Safeguards, on)
}

// Find returns a case, or nil. No safeguards means the outage as it happened.
func (r *Results) Find(exhibit string, on ...world.Safeguard) *Case {
	for _, c := range r.Cases {
		if c.is(exhibit, on...) {
			return c
		}
	}
	return nil
}

// Load reads results from a file. A file that isn't there gives empty results.
func Load(path string) (*Results, error) {
	r := &Results{}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return r, nil
	}
	if err == nil {
		err = json.Unmarshal(b, r)
	}
	return r, err
}

func (r *Results) Save(path string) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// Play runs one exhibit once in a folder of its own, which is gone afterwards.
func Play(e exhibits.Exhibit, on []world.Safeguard, echo io.Writer, ready func(*world.World)) world.Record {
	dir, err := os.MkdirTemp("", "museum-")
	world.Must(err)
	defer os.RemoveAll(dir)
	w := world.New(dir, echo, on...)
	if ready != nil {
		ready(w)
	}
	return e.Play(w)
}

// Every lists each outage as it happened, then with every safeguard that has a place in it, then with all of them.
func Every() []*Case {
	var out []*Case
	for _, e := range exhibits.All {
		out = append(out, &Case{Exhibit: e.ID, Safeguards: []world.Safeguard{}})
		var all []world.Safeguard
		for _, g := range world.Safeguards {
			if e.Matters(g.ID) {
				out = append(out, &Case{Exhibit: e.ID, Safeguards: []world.Safeguard{g.ID}})
				all = append(all, g.ID)
			}
		}
		out = append(out, &Case{Exhibit: e.ID, Safeguards: all})
	}
	return out
}

// With is one case per outage, with these safeguards on wherever they have a place.
func With(kit []world.Safeguard) []*Case {
	var out []*Case
	for _, e := range exhibits.All {
		on := []world.Safeguard{}
		for _, g := range world.Safeguards {
			if slices.Contains(kit, g.ID) && e.Matters(g.ID) {
				on = append(on, g.ID)
			}
		}
		out = append(out, &Case{Exhibit: e.ID, Safeguards: on})
	}
	return out
}

// Measure plays every case the given number of times. It goes round all cases before it starts again,
// so that a slow hour on this machine doesn't hit one case only.
func Measure(cases []*Case, times int, log io.Writer) {
	for t := range times {
		for i, c := range cases {
			e, _ := exhibits.Find(c.Exhibit)
			r := Play(e, c.Safeguards, nil, nil)
			c.records = append(c.records, r)
			c.Damage = append(c.Damage, round(r.Damage))
			c.Failed = append(c.Failed, round(r.Failed()))
			fmt.Fprintf(log, "%s  round %d/%d  %d/%d  %-16s %-40s %8.1f %s\n", time.Now().Format("15:04:05"), t+1, times, i+1, len(cases),
				c.Exhibit, words(c.Safeguards), r.Damage, e.Unit)
		}
	}
	for _, c := range cases {
		sort.Slice(c.records, func(i, j int) bool { return c.records[i].Damage < c.records[j].Damage })
		c.Middle = c.records[len(c.records)/2]
		c.Middle.Damage = round(c.Middle.Damage)
		for i := range c.Middle.Events {
			c.Middle.Events[i].At = round(c.Middle.Events[i].At)
		}
	}
}

func words(on []world.Safeguard) string {
	if len(on) == 0 {
		return "as it happened"
	}
	s := []string{}
	for _, g := range on {
		s = append(s, string(g))
	}
	return strings.Join(s, "+")
}

func round(x float64) float64 { return float64(int(x*10+0.5)) / 10 }

// Average is the average damage.
func (c *Case) Average() float64 {
	sum := 0.0
	for _, d := range c.Damage {
		sum += d
	}
	return sum / float64(len(c.Damage))
}

// Verdict says what a safeguard did to an outage.
type Verdict string

const (
	Stopped Verdict = "stopped"  // a tenth of the damage or less
	Smaller Verdict = "smaller"  // clearly less, but still an outage
	Same    Verdict = "no help"  // no clear change
	Worse   Verdict = "worse"    // clearly more
	NoPlace Verdict = "no place" // there was nowhere to put it
)

// Judge compares a case with the outage as it happened. "Clearly" means that no run with the safeguard
// falls among the runs without it, and that the average moved by at least a sixth.
func Judge(plain, with *Case) (Verdict, float64) {
	if with == nil {
		return NoPlace, 0
	}
	share := with.Average() / plain.Average()
	switch {
	case share <= 0.1:
		return Stopped, share
	case share < 5.0/6 && slices.Max(with.Damage) < slices.Min(plain.Damage):
		return Smaller, share
	case share > 7.0/6 && slices.Min(with.Damage) > slices.Max(plain.Damage):
		return Worse, share
	}
	return Same, share
}

// Kit finds the smallest groups of safeguards in which every outage that can be stopped is stopped by at least one.
func (r *Results) Kit() (kits [][]world.Safeguard, unstoppable []string) {
	stops := map[world.Safeguard]map[string]bool{}
	left := map[string]bool{}
	for _, e := range exhibits.All {
		can := false
		for _, g := range world.Safeguards {
			if v, _ := Judge(r.Find(e.ID), r.Find(e.ID, g.ID)); v == Stopped {
				if stops[g.ID] == nil {
					stops[g.ID] = map[string]bool{}
				}
				stops[g.ID][e.ID] = true
				can = true
			}
		}
		if can {
			left[e.ID] = true
		} else {
			unstoppable = append(unstoppable, e.ID)
		}
	}
	all := world.Safeguards
	for size := 1; size <= len(all) && len(kits) == 0; size++ {
		var try func(from int, kit []world.Safeguard)
		try = func(from int, kit []world.Safeguard) {
			if len(kit) == size {
				covered := map[string]bool{}
				for _, g := range kit {
					for id := range stops[g] {
						covered[id] = true
					}
				}
				if len(covered) == len(left) {
					kits = append(kits, slices.Clone(kit))
				}
				return
			}
			for i := from; i < len(all); i++ {
				try(i+1, append(kit, all[i].ID))
			}
		}
		try(0, nil)
	}
	return kits, unstoppable
}
