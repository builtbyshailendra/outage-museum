package exhibits

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var crowdstrike2024 = Exhibit{
	ID: "crowdstrike-2024", Company: "CrowdStrike", Title: "The 21st field", Date: "19 July 2024",
	Source: "https://www.crowdstrike.com/wp-content/uploads/2024/08/Channel-File-291-Incident-Root-Cause-Analysis-08.06.2024.pdf",
	Unit:   failedRequests,
	Took:   "78 minutes until the file was taken back, and days until the computers were repaired",
	Happened: "A new detection file used a 21st input field. The sensor on each computer supplied only 20, so it read past the end of its list " +
		"and took Windows down with it. The computer then read the same file at every start. The checker had passed the file because it also believed there were 21.",
	Rebuilt: "Eight computers, each a process that reads its detection file when it starts. The checker counts 21 fields and is happy. " +
		"The sensor has 20 values and reads the 21st, which is a real crash. A crashed computer can't receive a corrected file, so someone has to visit each one.",
	Different: "The sensor here is a Go program, so the bad read is caught and ends the process. In the Windows kernel it ended the machine. The visits take half a second each.",
	Places: map[world.Safeguard]string{
		world.Staged:   "The file goes to one computer first.",
		world.TryFirst: "The file is loaded by a real sensor before it's published.",
		world.LastGood: "A computer that crashed on a file starts from the file before it.",
		world.AutoUndo: "The old file is sent out again as soon as computers fail.",
		world.Backoff:  "The computer waits longer between restarts.",
	},
	Why: map[world.Safeguard]string{
		world.Staged:   "One computer in eight was lost, and stayed lost until somebody visited it.",
		world.AutoUndo: "The old file was sent out again, but a computer that can't start can't receive it.",
		world.Backoff:  "Waiting doesn't change the file on the disk.",
	},
	Nowhere: map[world.Safeguard]string{
		world.Cap: "The file was one small, normal update. What was missing is a limit on who gets it at once, and that's the rollout in steps.",
	},
	Run:  runCrowdstrike,
	Live: liveCrowdstrike,
}

type template struct{ Fields []string }

func init() {
	world.Roles["sensor"] = func(self world.Self) {
		var rules atomic.Pointer[[]template]
		mux := http.NewServeMux()
		inputs := make([]string, 20) // what the operating system tells the sensor about each event
		for i := range inputs {
			inputs[i] = fmt.Sprint("value", i+1)
		}
		look := func() (hits int) {
			for _, t := range *rules.Load() {
				hit := true
				for i, want := range t.Fields {
					if want != "*" && inputs[i] != want { // a "*" is never compared, which is why nobody noticed
						hit = false
					}
				}
				if hit {
					hits++
				}
			}
			return hits
		}
		self.LoadData(mux, func(data []byte) error {
			var t []template
			if err := json.Unmarshal(data, &t); err != nil {
				return err
			}
			rules.Store(&t)
			look()
			return nil
		})
		mux.HandleFunc("GET /check-in", func(w http.ResponseWriter, _ *http.Request) {
			world.Crashable(func() { fmt.Fprintln(w, "boarding pass printed,", look(), "threats") })
		})
		self.Serve(mux)
	}
}

// fieldsOK is the checker that ran before publishing. It believes what the definition says: 21 fields.
func fieldsOK(data []byte) error {
	var ts []template
	if err := json.Unmarshal(data, &ts); err != nil {
		return err
	}
	for _, t := range ts {
		if len(t.Fields) != 21 {
			return errors.New("a template must have 21 fields")
		}
	}
	return nil
}

func detection(last string) []byte {
	t := template{make([]string, 21)}
	for i := range t.Fields {
		t.Fields[i] = "*"
	}
	t.Fields[0], t.Fields[20] = "value1", last
	b, _ := json.Marshal([]template{t})
	return b
}

// office starts the computers and the people who use them.
func office(w *world.World, good []byte) *world.Fleet {
	computers := w.NewFleet("sensor", 8, good, ask("/check-in"))
	computers.OnlyAwake = true
	w.Begin()
	w.Load(80, fromFleet(computers, "/check-in"))
	return computers
}

func runCrowdstrike(w *world.World) world.Record {
	good, bad := detection("*"), detection("pipe")
	computers := office(w, good)

	w.Until(1 * sec)
	world.Must(fieldsOK(bad))
	w.Note("a new detection file passes the checker and is published")
	computers.Publish("the new file", bad)

	w.Until(2500 * ms)
	w.Note("the company takes the file back, but a computer that can't start can't receive that")
	computers.Force(good)

	w.Until(4 * sec)
	w.Note("people start walking to each computer")
	for i, p := range computers.Procs {
		w.Until(4*sec + 500*ms*world.D(i))
		p.Put(good)
	}
	w.Note("the last computer is repaired by hand")
	return w.Finish(9 * sec)
}

func liveCrowdstrike(w *world.World) *Shift {
	good, bad := detection("*"), detection("pipe")
	computers := office(w, good)
	w.Until(2 * sec)
	computers.Force(bad)
	on := "file 2 (new)"
	return &Shift{
		Pager:    "Check-in desks are down. All eight computers keep restarting. It began a minute ago, everywhere at once.",
		Machines: computers.Procs,
		Views: []View{
			{"changes", "What was changed today.", text("1 minute ago: detection file 2 sent to all computers. The checker passed it: 21 fields in each rule", "last week: detection file 1")},
			{"published-file", "Which detection file is given out at the moment.", func() string { return on }},
		},
		Actions: []Action{
			{"publish-file", "Give out a detection file to every computer that is up.", "1 or 2", func(with string) string {
				switch with {
				case "1":
					on = "file 1 (old)"
					computers.Force(good)
				case "2":
					on = "file 2 (new)"
					computers.Force(bad)
				default:
					return "There are only files 1 and 2."
				}
				return on + " is now given out. Computers fetch it when they are up."
			}},
			restartAll("restart-computers", computers.Procs),
			{"visit", "Go to a computer, start it in safe mode and put file 1 on its disk by hand. Half a second each.", "the name of a computer, or all", func(with string) string {
				if with == "all" {
					for _, p := range computers.Procs {
						time.Sleep(500 * ms)
						p.Put(good)
					}
					return "File 1 is back on all eight disks."
				}
				p, problem := machine(computers.Procs, with)
				if p == nil {
					return problem
				}
				time.Sleep(500 * ms)
				p.Put(good)
				return "File 1 is back on the disk of " + p.Name + "."
			}},
		},
		Repaired: "They took the file back after 78 minutes. That only helped computers that hadn't fetched it yet. Most of the others needed a person in front of them.",
	}
}
