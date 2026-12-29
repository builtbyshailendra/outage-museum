package oncall

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/exhibits"
	"github.com/builtbyshailendra/outage-museum/internal/pg"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

func TestMain(m *testing.M) {
	if world.RunRole() {
		return
	}
	os.Exit(m.Run())
}

func start(t *testing.T, n int) *Desk {
	t.Helper()
	if e, _ := exhibits.Find(Numbers[n-1]); e.NeedsPostgres {
		if _, err := exec.LookPath(pg.Bin("postgres")); err != nil {
			t.Skip("PostgreSQL isn't installed")
		}
	}
	d, err := Start(n)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func work(t *testing.T, d *Desk, steps string) {
	t.Helper()
	for _, s := range strings.Split(steps, "; ") {
		answer, _ := d.command(s)
		t.Logf("%s -> %s", s, strings.ReplaceAll(answer, "\n", " / "))
		if strings.Contains(answer, "You can't do") || strings.Contains(answer, "Commands:") {
			t.Fatal(answer)
		}
	}
}

// Every shift can be repaired, more than one way in some, and the obvious wrong idea doesn't repair it.
func TestShifts(t *testing.T) {
	for n, x := range map[int]struct{ right, also, wrong string }{
		1: {"do remove-rule 2", "", "do restart-servers"},
		2: {"do stop-job clean-up; do restore-ranges", "", "do restore-ranges"},
		3: {"do visit all", "", "do publish-file 1; do restart-computers"},
		4: {"do switch-check-off; do limit-store", "do take-policy-back; do limit-store", "do take-policy-back; do restart-checkers"},
		5: {"do stop-worker worker-1; do point-address newest", "", "do restart-workers; do point-address newest"},
		6: {"do send-somebody", "", "do restart-edge-servers; wait 1; do links-up"},
		7: {"do undo-permissions", "do stop-file-job; do old-file", "do old-file; do restart-servers"},
		8: {"do stop-router router-8", "do install-new-code router-8", "do take-new-code-off"},
		9: {"do save-setting 25; do site-off; wait 1; do fill-cache; do site-on", "", "do save-setting 25"},
	} {
		name := Numbers[n-1]
		solves := func(steps string) func(*testing.T) {
			return func(t *testing.T) {
				d := start(t, n)
				work(t, d, steps)
				select {
				case <-d.Done():
				case <-time.After(15 * time.Second):
				}
				if r := d.Result(); !r.Solved {
					t.Errorf("still broken: %s", d.Status())
				}
			}
		}
		t.Run(name+"/right", solves(x.right))
		if x.also != "" {
			t.Run(name+"/also right", solves(x.also))
		}
		t.Run(name+"/wrong", func(t *testing.T) {
			d := start(t, n)
			work(t, d, x.wrong)
			select {
			case <-d.Done():
				t.Error("this shouldn't have repaired it")
			case <-time.After(8 * time.Second):
			}
		})
	}
}

// Whoever knows the company knows the answer, so nothing may say it before the end.
func TestNothingGivesTheCompanyAway(t *testing.T) {
	for n := range Numbers {
		t.Run(Numbers[n], func(t *testing.T) {
			d := start(t, n+1)
			said := d.Page() + d.Status()
			for _, v := range d.shift.Views {
				said += d.Show(v.Name)
			}
			for _, p := range d.shift.Machines {
				said += d.Logs(p.Name)
			}
			for _, word := range []string{"facebook", "google", "aws", "amazon", "dynamo", "cloudflare", "crowdstrike", "falcon", "knight", "nyse", "museum"} {
				if i := strings.Index(strings.ToLower(said), word); i >= 0 {
					t.Errorf("it says %q: ...%s...", word, said[max(0, i-40):min(len(said), i+40)])
				}
			}
		})
	}
}

// An agent plays a whole shift through the protocol.
func TestMCP(t *testing.T) {
	toServer, agentWrites := io.Pipe()
	agentReads, fromServer := io.Pipe()
	go func() { ServeMCP(toServer, fromServer); fromServer.Close() }()
	answers := bufio.NewReader(agentReads)
	ask := func(line string) map[string]any {
		t.Helper()
		io.WriteString(agentWrites, line+"\n")
		s, err := answers.ReadString('\n')
		var m map[string]any
		if err != nil || json.Unmarshal([]byte(s), &m) != nil {
			t.Fatal(s, err)
		}
		return m
	}
	call := func(name, args string) string {
		t.Helper()
		m := ask(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`)
		r, ok := m["result"].(map[string]any)
		if !ok {
			t.Fatal(m)
		}
		return r["content"].([]any)[0].(map[string]any)["text"].(string)
	}

	hello := ask(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	if hello["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatal(hello)
	}
	io.WriteString(agentWrites, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n") // gets no answer
	if list := ask(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); len(list["result"].(map[string]any)["tools"].([]any)) != 7 {
		t.Fatal(list)
	}
	for _, bad := range []string{`{"jsonrpc":"2.0","id":3,"method":"nonsense"}`, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nonsense"}}`, `not json`} {
		if m := ask(bad); m["error"] == nil {
			t.Fatal(bad, "gave", m)
		}
	}

	if s := call("status", "{}"); !strings.Contains(s, "start_shift") {
		t.Fatal(s)
	}
	if s := call("start_shift", `{"number":99}`); !strings.Contains(s, "from 1 to 9") {
		t.Fatal(s)
	}
	if s := call("start_shift", `{"number":1}`); !strings.Contains(s, "remove-rule") {
		t.Fatal(s)
	}
	if s := call("show", `{"what":"changes"}`); !strings.Contains(s, "rule 2") {
		t.Fatal(s)
	}
	if s := call("do", `{"action":"remove-rule"}`); !strings.Contains(s, "needs") {
		t.Fatal(s)
	}
	call("do", `{"action":"remove-rule","with":"2"}`)
	end := call("wait", `{"seconds":10}`)
	if !strings.Contains(end, "The shift is over") || !strings.Contains(end, `"solved":true`) || !strings.Contains(end, "Cloudflare, 2 July 2019") {
		t.Fatal(end)
	}
	agentWrites.Close()
}
