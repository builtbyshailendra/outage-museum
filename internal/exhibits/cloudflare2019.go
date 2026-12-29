package exhibits

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var cloudflare2019 = Exhibit{
	ID: "cloudflare-2019", Company: "Cloudflare", Title: "The expensive pattern", Date: "2 July 2019",
	Source: "https://blog.cloudflare.com/details-of-the-cloudflare-outage-on-july-2-2019/",
	Unit:   failedRequests,
	Took:   "27 minutes",
	Happened: "A new firewall rule held a pattern that made the matching engine try the same text over and over. It went to every server in the world within seconds, " +
		"and every one of them spent all its processor time on it for 27 minutes. A limit on that time had been removed by mistake some weeks before.",
	Rebuilt: "Four firewall servers. Each hands every request to Perl's pattern engine, which backtracks like the one Cloudflare used. The new rule holds the part of the pattern " +
		"that Cloudflare named as the critical one. On a 12 KB form that takes Perl about a tenth of a second, instead of almost nothing.",
	Different: "Each server handles one request at a time. The real ones ran the rule in test mode, where it blocks nobody but still costs the time, and so does this one.",
	Places: map[world.Safeguard]string{
		world.Staged:    "The rule goes to one server first.",
		world.TryFirst:  "A spare server answers five real requests with the rule, one after the other.",
		world.LastGood:  "A server that dies on a rule goes back to the rules before it.",
		world.AutoUndo:  "The rule is taken back as soon as requests fail.",
		world.Shed:      "A server refuses requests when three are already inside.",
		world.TimeLimit: "Matching is cut off after 20 milliseconds, and the request goes through.",
	},
	Why: map[world.Safeguard]string{
		world.TryFirst: "One request at a time, the rule is slow but quick enough to pass. It only hurts under load.",
		world.LastGood: "Nothing crashed, so nothing went back.",
		world.AutoUndo: "It took about half a second to be sure, and a moment more to clear the queue.",
		world.Shed:     "Refusing some requests didn't make the others cheaper.",
	},
	Run:  runCloudflare2019,
	Live: liveCloudflare2019,
}

const oldRule = `<script[^>]*>`
const newRule = oldRule + "\n" + `.*(?:.*=.*)`

// matcher is the Perl side: one text per line comes in, and the number of rules that hit it goes out.
const matcher = `$| = 1; my @r = map { chomp; qr/$_/ } split /\t/, $ENV{RULES};
while (my $t = <STDIN>) { my $n = 0; for my $r (@r) { $n++ if $t =~ $r } print "$n\n" }`

type engine struct {
	mu    sync.Mutex
	rules string
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *bufio.Reader
}

func (e *engine) start() {
	if e.cmd != nil {
		e.cmd.Process.Kill()
		e.cmd.Wait()
	}
	e.cmd = exec.Command("perl", "-e", matcher)
	e.cmd.Env = append(os.Environ(), "RULES="+strings.ReplaceAll(e.rules, "\n", "\t"))
	e.in, _ = e.cmd.StdinPipe()
	out, _ := e.cmd.StdoutPipe()
	e.out = bufio.NewReader(out)
	world.Must(e.cmd.Start())
}

// match runs the rules on one text. With a limit, a slow match is killed and counts as "nothing found".
func (e *engine) match(user context.Context, text string, limit time.Duration) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if user.Err() != nil {
		return "the user left while waiting"
	}
	io.WriteString(e.in, text+"\n")
	answer := make(chan string, 1)
	out := e.out
	go func() { line, _ := out.ReadString('\n'); answer <- line }()
	if limit > 0 {
		select {
		case a := <-answer:
			return a
		case <-time.After(limit):
			e.start()
			return "cut off\n"
		}
	}
	return <-answer
}

func init() {
	world.Roles["firewall"] = func(self world.Self) {
		e := &engine{}
		mux := http.NewServeMux()
		self.LoadData(mux, func(data []byte) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.rules = string(data)
			e.start()
			return nil
		})
		limit := time.Duration(0)
		if self.Has(world.TimeLimit) {
			limit = 20 * time.Millisecond
		}
		mux.HandleFunc("POST /form", world.ShedOver(self.Has(world.Shed), 3, func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			fmt.Fprint(w, "page, rules that hit: ", e.match(r.Context(), string(b), limit))
		}))
		self.Serve(mux)
	}
}

// firewalls starts the servers and their users.
func firewalls(w *world.World) *world.Fleet {
	form := "comment=" + strings.Repeat("lorem ipsum dolor sit amet ", 600)[:12000]
	probe := func(url string) error { _, err := world.Quick("POST", url+"/form", form); return err }
	servers := w.NewFleet("firewall", 4, []byte(oldRule), probe)
	w.Begin()
	w.Load(60, func(ctx context.Context, i int) error {
		_, err := world.Do(ctx, "POST", servers.URL(i)+"/form", form)
		return err
	})
	return servers
}

func runCloudflare2019(w *world.World) world.Record {
	servers := firewalls(w)

	w.Until(1 * sec)
	w.Note("a new firewall rule goes out, in test mode")
	servers.Publish("the rule", []byte(newRule))

	w.Until(5500 * ms)
	w.Note("engineers switch the new rules off everywhere")
	servers.Force([]byte(oldRule))
	return w.Finish(8 * sec)
}

func liveCloudflare2019(w *world.World) *Shift {
	servers := firewalls(w)
	w.Until(2 * sec)
	rules := []string{oldRule, `.*(?:.*=.*)`}
	servers.Force([]byte(newRule))
	return &Shift{
		Pager:    "Pages time out everywhere. The processors of all firewall servers are at 100%. Traffic looks normal.",
		Machines: servers.Procs,
		Views: []View{
			{"changes", "What was changed today.", text("1 minute ago: firewall rule 2 added, in test mode (it only writes down what it would block)", "yesterday: new certificate installed")},
			{"rules", "The firewall rules, one pattern each.", func() string {
				out := []string{}
				for i, r := range rules {
					out = append(out, fmt.Sprintf("rule %d: %s", i+1, r))
				}
				return strings.Join(out, "\n")
			}},
		},
		Actions: []Action{
			restartAll("restart-servers", servers.Procs),
			{"remove-rule", "Take a firewall rule out, on all servers.", "the number of the rule", func(with string) string {
				if with != "1" && with != "2" || len(rules) < 2 {
					return "There is no such rule."
				}
				rules = append(rules[:with[0]-'1'], rules[with[0]-'0':]...)
				servers.Force([]byte(rules[0]))
				return "Rule " + with + " is gone everywhere."
			}},
			{"block-form-pages", "Refuse all pages that send a form. Nobody can log in or pay while this is on.", "", func(string) string {
				return "Refused: this needs the approval of two directors, and one of them can't log in."
			}},
		},
		Repaired: "They ruled out an attack and found that the firewall was the cause. They switched the whole firewall off everywhere, took the new rule out, and switched the firewall on again.",
	}
}
