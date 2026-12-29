package study

import (
	"fmt"
	"os"
	"strings"

	"github.com/builtbyshailendra/outage-museum/internal/exhibits"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

// Picture draws a run as one line of text.
func Picture(r world.Record) string {
	var b strings.Builder
	for i := range r.Good {
		n := r.Good[i] + r.Bad[i]
		if n == 0 {
			b.WriteString(" ")
			continue
		}
		b.WriteString([]string{"█", "▆", "▅", "▄", "▂", "_"}[(r.Bad[i]*5+n-1)/n])
	}
	return b.String()
}

// Merge puts new cases in the place of old ones.
func (r *Results) Merge(cases []*Case) {
	for _, c := range cases {
		if old := r.Find(c.Exhibit, c.Safeguards...); old != nil {
			*old = *c
		} else {
			r.Cases = append(r.Cases, c)
		}
	}
}

// Sign is how a verdict looks in a table.
var Sign = map[Verdict]string{Stopped: "**stopped**", Smaller: "smaller", Same: "no help", Worse: "**worse**", NoPlace: ""}

// Table is the result in Markdown: outages down, safeguards across.
func Table(r *Results) string {
	var b strings.Builder
	b.WriteString("| |")
	for _, g := range world.Safeguards {
		b.WriteString(" " + g.Name + " |")
	}
	b.WriteString("\n|---|" + strings.Repeat("---|", len(world.Safeguards)) + "\n")
	for _, e := range exhibits.All {
		fmt.Fprintf(&b, "| **%s %s** |", e.Company, e.Date[len(e.Date)-4:])
		plain := r.Find(e.ID)
		for _, g := range world.Safeguards {
			v, share := Judge(plain, r.Find(e.ID, g.ID))
			if v == NoPlace {
				b.WriteString(" |")
				continue
			}
			fmt.Fprintf(&b, " %s %.0f%% |", Sign[v], 100*share)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Count says how often a safeguard got each verdict.
func (r *Results) Count(g world.Safeguard) map[Verdict]int {
	out := map[Verdict]int{}
	for _, e := range exhibits.All {
		v, _ := Judge(r.Find(e.ID), r.Find(e.ID, g))
		out[v]++
	}
	return out
}

// KitText says which small groups of safeguards would have stopped everything.
func KitText(r *Results) string {
	kits, left := r.Kit()
	var b strings.Builder
	for _, k := range kits {
		fmt.Fprintln(&b, "smallest kit:", words(k))
	}
	if len(left) > 0 {
		fmt.Fprintln(&b, "no single safeguard stops:", strings.Join(left, ", "))
	}
	for _, g := range world.Safeguards {
		c := r.Count(g.ID)
		fmt.Fprintf(&b, "%-12s stopped %d, smaller %d, no help %d, worse %d, no place %d\n", g.ID, c[Stopped], c[Smaller], c[Same], c[Worse], c[NoPlace])
	}
	return b.String()
}

// KitCase finds the runs in which a kit was on, for one outage.
func (r *Results) KitCase(exhibit string, kit []world.Safeguard) *Case {
	for _, c := range With(kit) {
		if c.Exhibit == exhibit {
			return r.Find(exhibit, c.Safeguards...)
		}
	}
	return nil
}

// Readme puts the table and the findings into the README, between their markers.
func Readme(r *Results, path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(b)
	for name, part := range map[string]string{"table": Table(r), "findings": r.FindingsText()} {
		open, end := "<!-- "+name+" -->\n", "<!-- /"+name+" -->"
		before, rest, ok := strings.Cut(text, open)
		_, after, ok2 := strings.Cut(rest, end)
		if !ok || !ok2 {
			return fmt.Errorf("%s has no place for the %s", path, name)
		}
		text = before + open + part + end + after
	}
	return os.WriteFile(path, []byte(text), 0o644)
}
