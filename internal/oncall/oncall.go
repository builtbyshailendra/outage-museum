// Package oncall lets a person or an AI agent repair an outage while it goes on.
package oncall

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/exhibits"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

// Quiet is how long users have to be happy before a shift is over.
const Quiet = 5 * time.Second

// Numbers are the outages that somebody can repair, easiest first. They're called by number,
// because a name would give the answer away.
var Numbers = []string{"cloudflare-2019", "cloudflare-2026", "crowdstrike-2024", "google-2025", "aws-2025",
	"facebook-2021", "cloudflare-2025", "knight-2012", "facebook-2010"}

// Desk is one shift.
type Desk struct {
	Number  int
	exhibit exhibits.Exhibit
	shift   *exhibits.Shift
	w       *world.World
	dir     string
	paged   time.Duration
	happy   time.Duration // since when, or 0

	mu      sync.Mutex
	did     []string
	over    bool
	solved  bool
	took    time.Duration
	failed  float64
	overNow chan struct{}
}

// Start breaks outage number n and returns when it's time to wake somebody up.
func Start(n int) (*Desk, error) {
	if n < 1 || n > len(Numbers) {
		return nil, fmt.Errorf("choose a number from 1 to %d", len(Numbers))
	}
	e, _ := exhibits.Find(Numbers[n-1])
	dir, err := os.MkdirTemp("", "museum-")
	if err != nil {
		return nil, err
	}
	d := &Desk{Number: n, exhibit: e, dir: dir, w: world.New(dir, nil), overNow: make(chan struct{})}
	d.shift = e.Live(d.w)
	for range 80 { // the alarm goes off when users are really hurt
		if d.w.Failing() > 0.05 {
			break
		}
		time.Sleep(world.Bucket)
	}
	d.paged = d.w.Now()
	d.w.Every(world.Bucket, d.watch)
	return d, nil
}

// watch ends the shift after enough good seconds in a row.
func (d *Desk) watch() {
	now := d.w.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.over {
		return
	}
	if d.w.Failing() > 0.02 || !d.w.Busy() {
		d.happy = 0
		return
	}
	if d.happy == 0 {
		d.happy = now
	}
	if now-d.happy >= Quiet {
		d.solved = true
		d.end(d.happy)
	}
}

func (d *Desk) end(at time.Duration) {
	d.over = true
	d.took = at - d.paged
	d.failed = d.w.FailedBetween(d.paged, at)
	close(d.overNow)
}

// Over says if the shift has ended, by itself or not.
func (d *Desk) Over() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.over }

// Done is closed when the shift ends.
func (d *Desk) Done() <-chan struct{} { return d.overNow }

// Close stops everything. It can be called at any time.
func (d *Desk) Close() {
	d.mu.Lock()
	if !d.over {
		d.end(d.w.Now())
	}
	d.mu.Unlock()
	d.w.Close()
	os.RemoveAll(d.dir)
}

// Page is the message on the pager, and what there is to work with.
func (d *Desk) Page() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nYou can look at:\n", d.shift.Pager)
	for _, v := range d.shift.Views {
		fmt.Fprintf(&b, "  show %-28s %s\n", v.Name, v.About)
	}
	names := []string{}
	for _, p := range d.shift.Machines {
		names = append(names, p.Name)
	}
	fmt.Fprintf(&b, "  logs %-28s The newest lines of a machine: %s\n", "<machine>", strings.Join(names, ", "))
	fmt.Fprintf(&b, "  status %-26s How users and machines are doing.\n\nYou can do:\n", "")
	for _, a := range d.shift.Actions {
		name := a.Name
		if a.Takes != "" {
			name += " <" + a.Takes + ">"
		}
		fmt.Fprintf(&b, "  do %s\n       %s\n", name, a.About)
	}
	fmt.Fprintf(&b, "\nNot everything helps, and some of it can do harm. It's over when users have been fine for %.0f seconds.", Quiet.Seconds())
	return b.String()
}

// Status is how users and machines are doing now.
func (d *Desk) Status() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%.0f seconds since the page. %.0f%% of the newest requests failed.\n", (d.w.Now() - d.paged).Seconds(), 100*d.w.Failing())
	same := map[string][]string{}
	order := []string{}
	for _, p := range d.shift.Machines {
		s := p.State()
		if same[s] == nil {
			order = append(order, s)
		}
		same[s] = append(same[s], p.Name)
	}
	for _, s := range order {
		fmt.Fprintf(&b, "%s: %s\n", strings.Join(same[s], ", "), s)
	}
	return strings.TrimSpace(b.String())
}

// Show looks at one of the views.
func (d *Desk) Show(name string) string {
	names := []string{}
	for _, v := range d.shift.Views {
		if v.Name == name {
			return v.Look()
		}
		names = append(names, v.Name)
	}
	return fmt.Sprintf("There's no %q to look at. There are: %s.", name, strings.Join(names, ", "))
}

// Logs returns the newest lines that a machine wrote. Lines that repeat are counted.
func (d *Desk) Logs(name string) string {
	names := []string{}
	for _, p := range d.shift.Machines {
		if p.Name == name {
			lines := strings.Split(strings.TrimSpace(p.Log()), "\n")
			lines = lines[max(0, len(lines)-400):]
			var out []string
			for i := 0; i < len(lines); {
				j := i
				for j < len(lines) && lines[j] == lines[i] {
					j++
				}
				if s := lines[i]; s != "" && j-i > 1 {
					out = append(out, fmt.Sprintf("%s  (%d times)", s, j-i))
				} else if s != "" {
					out = append(out, s)
				}
				i = j
			}
			if len(out) == 0 {
				return name + " wrote nothing."
			}
			return strings.Join(out[max(0, len(out)-12):], "\n")
		}
		names = append(names, p.Name)
	}
	return fmt.Sprintf("There's no machine %q. There are: %s.", name, strings.Join(names, ", "))
}

// Act does something.
func (d *Desk) Act(name, with string) string {
	names := []string{}
	for _, a := range d.shift.Actions {
		if a.Name != name {
			names = append(names, a.Name)
			continue
		}
		with = strings.TrimSpace(with)
		if a.Takes != "" && with == "" {
			return fmt.Sprintf("%s needs %s.", name, a.Takes)
		}
		at := (d.w.Now() - d.paged).Seconds()
		answer := a.Do(with)
		d.mu.Lock()
		d.did = append(d.did, strings.TrimSpace(fmt.Sprintf("%5.1f s  %s %s", at, name, with)))
		d.mu.Unlock()
		return answer
	}
	return fmt.Sprintf("You can't do %q. You can do: %s.", name, strings.Join(names, ", "))
}

// Result is how a shift went, for programs.
type Result struct {
	Number  int     `json:"number"`
	Outage  string  `json:"outage"`
	Solved  bool    `json:"solved"`
	Seconds float64 `json:"seconds"`
	Failed  float64 `json:"failed_percent"`
	Actions int     `json:"actions"`
}

func (d *Desk) Result() Result {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Result{d.Number, d.exhibit.ID, d.solved, float64(int(d.took.Seconds()*10)) / 10, float64(int(d.failed*10)) / 10, len(d.did)}
}

// Story tells how it went and which outage it was. Only for after the shift.
func (d *Desk) Story() string {
	r := d.Result()
	var b strings.Builder
	if r.Solved {
		fmt.Fprintf(&b, "Repaired. Users were fine again %.0f seconds after the page, and %.0f%% of their requests failed until then.\n", r.Seconds, r.Failed)
	} else {
		fmt.Fprintf(&b, "Not repaired. %.0f%% of the requests failed in %.0f seconds.\n", r.Failed, r.Seconds)
	}
	if len(d.did) > 0 {
		fmt.Fprintf(&b, "You did:\n  %s\n", strings.Join(d.did, "\n  "))
	}
	e := d.exhibit
	fmt.Fprintf(&b, "\nThis was %s, %s: %s\n%s\n\nWhat the real engineers did: %s\nIt took: %s.\nThe report: %s", e.Company, e.Date, e.Title, e.Happened,
		d.shift.Repaired, strings.ToLower(e.Took[:1])+e.Took[1:], e.Source)
	return b.String()
}
