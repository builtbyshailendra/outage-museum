package exhibits

import (
	"fmt"
	"strings"

	"github.com/builtbyshailendra/outage-museum/internal/world"
)

// Shift is an outage that is going on right now, and everything that the person on call can see and do.
// Nothing in it may name the company, because the story of the outage is easy to find.
type Shift struct {
	Pager    string // the message that wakes somebody up
	Machines []*world.Proc
	Views    []View
	Actions  []Action
	Repaired string // what the real engineers did, told at the end
}

// View is something to look at. It changes nothing.
type View struct {
	Name, About string
	Look        func() string
}

// Action is something to do. Some of them help, some do nothing, and some do harm, like in real life.
type Action struct {
	Name, About string
	Takes       string // what has to be given with it, or ""
	Do          func(with string) string
}

func text(lines ...string) func() string { return func() string { return strings.Join(lines, "\n") } }

// machine finds a machine by name, for actions that take one.
func machine(all []*world.Proc, name string) (*world.Proc, string) {
	names := []string{}
	for _, p := range all {
		if p.Name == strings.TrimSpace(name) {
			return p, ""
		}
		names = append(names, p.Name)
	}
	return nil, fmt.Sprintf("There is no machine %q. There are: %s.", name, strings.Join(names, ", "))
}

func restartAll(name string, all []*world.Proc) Action {
	return Action{Name: name, About: "Restart all of them.", Do: func(string) string {
		for _, p := range all {
			p.Restart()
		}
		return "All restarted."
	}}
}
