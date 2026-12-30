// Package exhibits holds the outages. Each file rebuilds one, and says where each safeguard would plug in.
package exhibits

import (
	"context"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/world"
)

// Exhibit is one outage.
type Exhibit struct {
	ID      string `json:"id"`
	Company string `json:"company"`
	Title   string `json:"title"`
	Date    string `json:"date"`
	Source  string `json:"source"` // the company's own report
	Unit    string `json:"unit"`   // what damage is counted in
	Took    string `json:"took"`   // how long the real one lasted

	Happened  string `json:"happened"`  // the real outage
	Rebuilt   string `json:"rebuilt"`   // what runs here
	Different string `json:"different"` // where this is not like the real one

	// Places says where each safeguard plugs in. A safeguard that isn't here has no place in this outage.
	Places map[world.Safeguard]string `json:"places"`
	// Why explains a result, mostly where a safeguard didn't stop the outage.
	Why map[world.Safeguard]string `json:"why"`
	// Nowhere explains the less obvious gaps.
	Nowhere map[world.Safeguard]string `json:"nowhere,omitempty"`

	NeedsPostgres bool `json:"-"`

	Run func(w *world.World) world.Record `json:"-"`

	// Live starts the same outage and leaves the repair to somebody else. See shift.go.
	Live func(w *world.World) *Shift `json:"-"`
}

// Matters says if a safeguard has a place in this outage.
func (e Exhibit) Matters(g world.Safeguard) bool { return e.Places[g] != "" }

const failedRequests = "% of requests failed"

// All is every exhibit, oldest first.
var All = []Exhibit{facebook2010, knight2012, gitlab2017, github2018, cloudflare2019, facebook2021, crowdstrike2024,
	google2025, aws2025, cloudflare2025, cloudflare2026, ripe2026}

// Find returns the exhibit with this id.
func Find(id string) (Exhibit, bool) {
	for _, e := range All {
		if e.ID == id {
			return e, true
		}
	}
	return Exhibit{}, false
}

// Play runs the exhibit once and works out the damage.
func (e Exhibit) Play(w *world.World) world.Record {
	defer w.Close()
	r := e.Run(w)
	if e.Unit == failedRequests {
		r.Damage = r.Failed()
	}
	return r
}

const (
	ms  = time.Millisecond
	sec = time.Second
)

// ask is one user request to a machine that must be answered with 200.
func ask(path string) func(url string) error {
	return func(url string) error { _, err := world.Quick("GET", url+path, ""); return err }
}

// fromFleet is a user who picks the next machine.
func fromFleet(f *world.Fleet, path string) func(context.Context, int) error {
	return func(ctx context.Context, i int) error { _, err := world.Get(ctx, f.URL(i)+path); return err }
}
