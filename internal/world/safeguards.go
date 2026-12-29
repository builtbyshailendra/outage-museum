package world

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"time"
)

// Safeguard is one habit that is supposed to keep an outage small, switched on by name.
// The ones that work the same way everywhere are written once, here, in fleet.go and in Changed. The others, such as a
// second copy of a database, are built where they belong, in the exhibit, and follow the one sentence below that defines them.
type Safeguard string

const (
	Staged     Safeguard = "staged"      // one machine first, watch it, then the rest
	TryFirst   Safeguard = "try-first"   // run the change in a throwaway copy before anyone gets it
	LastGood   Safeguard = "last-good"   // if the new version doesn't work, go back to the one before by itself
	AutoUndo   Safeguard = "auto-undo"   // undo the last change when the numbers look wrong
	Fence      Safeguard = "fence"       // refuse work that is based on something old
	Cap        Safeguard = "cap"         // automation may never touch more than a small share at once
	Backoff    Safeguard = "backoff"     // wait longer after each failure, by a random amount
	Shed       Safeguard = "shed"        // say no quickly when full
	TimeLimit  Safeguard = "time-limit"  // stop work that takes too long
	ServeStale Safeguard = "serve-stale" // carry on with what you have when a dependency fails
	SecondCopy Safeguard = "second-copy" // say "saved" only when a second machine has it too
	Drill      Safeguard = "drill"       // restore every backup, every time
)

// Info is how a safeguard is described on the page and in the README.
type Info struct {
	ID    Safeguard `json:"id"`
	Name  string    `json:"name"`
	Means string    `json:"means"`
	Costs string    `json:"costs"`
}

var Safeguards = []Info{
	{Staged, "Roll out in steps", "One machine gets the change first. If it gets sick, nobody else gets it.",
		"Every change takes longer, the urgent ones too."},
	{TryFirst, "Try it on a copy", "The change runs in a throwaway process with real requests before it's published.",
		"It needs a copy that is close to the real thing, and it only finds what you try."},
	{LastGood, "Keep the last good version", "A machine that can't work with the new version goes back to the old one by itself.",
		"A machine can run an old version for a long time without anybody noticing."},
	{AutoUndo, "Undo when users hurt", "If too many requests fail right after a change, the change is taken back without asking anyone.",
		"It needs a signal you can trust and an old version that still works."},
	{Fence, "Refuse old decisions", "Every write carries a version. Whoever acts on old information is turned away.",
		"Every writer and every store has to agree on the version numbers."},
	{Cap, "Limit what automation may touch", "No tool may change or remove more than a small share at once.",
		"When a big change is right, a person has to be there to allow it."},
	{Backoff, "Retry slowly, at random", "Each failure doubles the wait, with a random part, so everybody doesn't come back together.",
		"When the problem is already gone, recovery is slower."},
	{Shed, "Say no when full", "A busy server refuses extra work at once, so the work it accepts gets done.",
		"Some users get an error so that others get an answer."},
	{TimeLimit, "Stop slow work", "Work that takes too long is cut off.",
		"Slow work that was right is thrown away too."},
	{ServeStale, "Carry on with old data", "If a dependency fails, use the last answer it gave.",
		"Users may see something, or be allowed something, that isn't true any more."},
	{SecondCopy, "Wait for a second copy", "A write counts as saved only when another machine has it too.",
		"Every write is slower, and writing stops when the second machine is gone."},
	{Drill, "Practise the restore", "Every backup is restored and counted, and a failure wakes somebody up.",
		"A spare machine, and some time for every backup."},
}

// Wait is the pause before attempt n (from 1). Without Backoff it's always the same, which is how herds are made.
func Wait(on bool, n int, base, most time.Duration) time.Duration {
	if !on {
		return base
	}
	d := base << min(n, 10)
	if d > most {
		d = most
	}
	return d/4 + rand.N(d)
}

// Allowed is the Cap safeguard: nil if touching n of total is a small enough share.
func Allowed(n, total int, share float64) error {
	if limit := max(1, int(float64(total)*share)); n > limit {
		return fmt.Errorf("refused: %d of %d at once, the limit is %d", n, total, limit)
	}
	return nil
}

// ShedOver is the Shed safeguard: at most n requests inside, the rest get a quick 503.
func ShedOver(on bool, n int, next http.HandlerFunc) http.HandlerFunc {
	if !on {
		return next
	}
	inside := make(chan struct{}, n)
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case inside <- struct{}{}:
			defer func() { <-inside }()
			next(w, r)
		default:
			http.Error(w, "full", http.StatusServiceUnavailable)
		}
	}
}
