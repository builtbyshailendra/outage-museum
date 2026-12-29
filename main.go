// Outage Museum: famous outages, rebuilt small enough to run on a laptop.
package main

import (
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/exhibits"
	"github.com/builtbyshailendra/outage-museum/internal/oncall"
	"github.com/builtbyshailendra/outage-museum/internal/study"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

const usage = `Outage Museum: famous outages, rebuilt small enough to run on a laptop.

  museum list                          the outages and the safeguards
  museum run aws-2025                  watch an outage as it happened
  museum run aws-2025 --with fence     the same outage with a safeguard (several: fence,cap)
  museum oncall                        get paged in the middle of an outage, and repair it
  museum oncall 5                      the same, for one of the numbers 1 (easiest) to 9
  museum mcp                           let an AI agent do that, over the Model Context Protocol
  museum study --times 5               every safeguard against every outage (about an hour)
  museum study --kit staged,cap        only these safeguards, all on together
  museum table                         the results as a table
  museum page                          put the results into docs/index.html and README.md
`

func main() {
	if world.RunRole() { // this process is a server in an exhibit
		return
	}
	if len(os.Args) < 2 {
		fmt.Print(usage)
		return
	}
	args := os.Args[2:]
	switch os.Args[1] {
	case "list":
		list()
	case "run":
		run(args)
	case "oncall":
		onCall(args)
	case "mcp":
		check(oncall.ServeMCP(os.Stdin, os.Stdout))
	case "study":
		doStudy(args)
	case "table":
		r := load()
		fmt.Println(study.Table(r))
		fmt.Println(study.KitText(r))
	case "page":
		r := load()
		check(study.Page(r, "docs/index.html"))
		check(study.Readme(r, "README.md"))
	default:
		fmt.Print(usage)
		os.Exit(2)
	}
}

const file = "results/results.json"

func load() *study.Results {
	r, err := study.Load(file)
	check(err)
	if len(r.Cases) == 0 {
		check(fmt.Errorf("%s is empty: run \"museum study\" first", file))
	}
	return r
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "museum:", err)
		os.Exit(1)
	}
}

func list() {
	fmt.Println("Outages")
	for _, e := range exhibits.All {
		fmt.Printf("  %-16s %s, %s: %s\n", e.ID, e.Company, e.Date, e.Title)
	}
	fmt.Println("\nSafeguards")
	for _, g := range world.Safeguards {
		fmt.Printf("  %-12s %s\n", g.ID, g.Means)
	}
}

// parse reads "a,b" into safeguards and stops at names that don't exist.
func parse(s string) []world.Safeguard {
	var on []world.Safeguard
	for _, name := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		known := false
		for _, g := range world.Safeguards {
			known = known || string(g.ID) == name
		}
		if !known {
			check(fmt.Errorf("there is no safeguard %q. See \"museum list\"", name))
		}
		on = append(on, world.Safeguard(name))
	}
	return on
}

func run(args []string) {
	if len(args) == 0 {
		check(fmt.Errorf("which outage? See \"museum list\""))
	}
	flags := flag.NewFlagSet("run", flag.ExitOnError)
	with := flags.String("with", "", "safeguards to switch on, with commas between them")
	flags.Parse(args[1:])
	e, ok := exhibits.Find(args[0])
	if !ok {
		check(fmt.Errorf("there is no outage %q. See \"museum list\"", args[0]))
	}
	on := parse(*with)
	fmt.Printf("%s, %s: %s\n\n", e.Company, e.Date, e.Title)
	for _, g := range on {
		if !e.Matters(g) {
			check(fmt.Errorf("%q has no place in this outage. %s", g, e.Nowhere[g]))
		}
		fmt.Printf("  with %s: %s\n", g, e.Places[g])
	}
	r := study.Play(e, on, os.Stdout, func(w *world.World) {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
		go func() { <-stop; w.Stop() }()
	})
	fmt.Printf("\n  %s\n  one mark is a tenth of a second: █ all answered, _ none\n\n  damage: %.4g %s\n", study.Picture(r), r.Damage, e.Unit)
	if len(on) == 0 {
		names := []string{}
		for _, g := range world.Safeguards {
			if e.Matters(g.ID) {
				names = append(names, string(g.ID))
			}
		}
		fmt.Printf("  try it again --with one of: %s\n", strings.Join(names, ", "))
	}
}

func onCall(args []string) {
	n := 1 + rand.IntN(len(oncall.Numbers))
	if len(args) > 0 {
		var err error
		n, err = strconv.Atoi(args[0])
		if err != nil {
			check(fmt.Errorf("choose a number from 1 to %d", len(oncall.Numbers)))
		}
	}
	r, err := oncall.Terminal(n, os.Stdin, os.Stdout)
	check(err)
	if !r.Solved {
		os.Exit(1)
	}
}

func doStudy(args []string) {
	flags := flag.NewFlagSet("study", flag.ExitOnError)
	times := flags.Int("times", 5, "how often to run each case")
	kit := flags.String("kit", "", "only these safeguards, all on together")
	machine := flags.String("machine", "", "a note about this machine")
	flags.Parse(args)
	r, err := study.Load(file)
	check(err)
	cases := study.Every()
	if *kit != "" {
		cases = study.With(parse(*kit))
	}
	study.Measure(cases, *times, os.Stdout)
	r.Merge(cases)
	r.Times = *times
	r.Date = time.Now().Format("2 January 2006")
	if *machine != "" {
		r.Machine = *machine
	}
	check(os.MkdirAll("results", 0o755))
	check(r.Save(file))
}
