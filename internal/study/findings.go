package study

import (
	"fmt"
	"strings"

	"github.com/builtbyshailendra/outage-museum/internal/exhibits"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

// Finding is one thing that came out of the study, in words, with its numbers taken from the results.
type Finding struct{ Head, Text string }

// Chosen is the kit that the page and the README show: rolling out in steps, keeping the last good version,
// a limit on automation, and a second copy. There are other groups of the same size.
func (r *Results) Chosen() []world.Safeguard {
	return []world.Safeguard{world.Staged, world.LastGood, world.Cap, world.SecondCopy}
}

var numbers = []string{"none", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve"}

func (r *Results) Findings() []Finding {
	kits, _ := r.Kit()
	name := map[world.Safeguard]string{}
	for _, g := range world.Safeguards {
		name[g.ID] = strings.ToLower(g.Name[:1]) + g.Name[1:]
	}
	chosen := []string{}
	for _, g := range r.Chosen() {
		chosen = append(chosen, name[g])
	}
	share := func(id string, g world.Safeguard) float64 {
		_, s := Judge(r.Find(id), r.Find(id, g))
		return 100 * s
	}
	staged, undo, wait := r.Count(world.Staged), r.Count(world.AutoUndo), r.Count(world.Backoff)
	tried := func(c map[Verdict]int) int { return len(exhibits.All) - c[NoPlace] }
	return []Finding{
		{fmt.Sprintf("%s safeguards were enough for all %s", title(numbers[len(kits[0])]), numbers[len(exhibits.All)]),
			fmt.Sprintf("%s, %s, %s and %s. No smaller group did it, and %s other groups of the same size would do too.",
				title(chosen[0]), chosen[1], chosen[2], chosen[3], numbers[len(kits)-1])},
		{fmt.Sprintf("Rolling out in steps stopped %s, and didn't help with the other %s", numbers[staged[Stopped]], numbers[len(exhibits.All)-staged[Stopped]]),
			"It only helps when something is being rolled out. A database switching coasts, a deleted folder and a slow DNS worker aren't rollouts. Knight Capital did roll out in steps. The server it missed was the problem."},
		{fmt.Sprintf("Automatic undo stopped %s by itself, and made one worse", numbers[undo[Stopped]]),
			fmt.Sprintf("It had a place in %s outages and made %s of them shorter. At Knight Capital it raised the damage to %.0f%%, because the old version was the dangerous one. "+
				"At Google and at Facebook in 2010, undoing the change didn't undo the crowd.", numbers[tried(undo)], numbers[undo[Smaller]], share("knight-2012", world.AutoUndo))},
		{"The worst losses raised no alarm",
			"In the rebuilt GitHub outage, every request was answered after the switch while saved orders were missing. At GitLab, the backups had been failing and the emails that said so were refused. An error rate sees neither."},
		{fmt.Sprintf("Waiting between retries stopped %s", numbers[wait[Stopped]]),
			fmt.Sprintf("It's about coming back, not about staying up. It thinned out the crowd at Google. At Cloudflare in 2025 it raised the damage to %.0f%%, because servers were still waiting when a good file was already there.",
				share("cloudflare-2025", world.Backoff))},
	}
}

func title(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// FindingsText is the same in Markdown.
func (r *Results) FindingsText() string {
	var b strings.Builder
	for i, f := range r.Findings() {
		fmt.Fprintf(&b, "%d. **%s.** %s\n", i+1, f.Head, f.Text)
	}
	return b.String()
}
