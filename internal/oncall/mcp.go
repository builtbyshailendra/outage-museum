package oncall

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
)

// MCP lets an AI agent work shifts. It speaks the Model Context Protocol: one JSON message per line.

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *problem        `json:"error,omitempty"`
}

type problem struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	call        func(s *server, a map[string]any) string
}

type server struct{ desk *Desk }

func schema(required []string, fields map[string]string) map[string]any {
	p := map[string]any{}
	for name, about := range fields {
		kind := "string"
		if name == "number" || name == "seconds" {
			kind = "number"
		}
		p[name] = map[string]string{"type": kind, "description": about}
	}
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": p, "required": required, "additionalProperties": false}
}

func str(a map[string]any, k string) string { s, _ := a[k].(string); return strings.TrimSpace(s) }

// during runs fn if a shift is going on.
func during(fn func(d *Desk, a map[string]any) string) func(*server, map[string]any) string {
	return func(s *server, a map[string]any) string {
		if s.desk == nil {
			return "No shift is going on. Call start_shift first."
		}
		if s.desk.Over() {
			return s.finish()
		}
		answer := fn(s.desk, a)
		if s.desk.Over() {
			return answer + "\n\n" + s.finish()
		}
		return answer
	}
}

func (s *server) finish() string {
	d := s.desk
	s.desk = nil
	d.Close()
	b, _ := json.Marshal(d.Result())
	return "The shift is over.\n" + d.Story() + "\n\nresult: " + string(b)
}

var tools = []tool{
	{"start_shift", "Start a shift on call. Something breaks, and the answer is the message on your pager, with everything you can look at and do. " +
		"The outage goes on in real time while you think. Repair it.",
		schema(nil, map[string]string{"number": fmt.Sprintf("Which outage, from 1 (easiest) to %d. Leave it out for a random one.", len(Numbers))}),
		func(s *server, a map[string]any) string {
			if s.desk != nil {
				s.desk.Close()
				s.desk = nil
			}
			n, given := a["number"].(float64)
			if !given {
				n = float64(1 + rand.IntN(len(Numbers)))
			}
			d, err := Start(int(n))
			if err != nil {
				return err.Error()
			}
			s.desk = d
			return d.Page()
		}},
	{"status", "How users and machines are doing now.", schema(nil, nil), during(func(d *Desk, _ map[string]any) string { return d.Status() })},
	{"show", "Look at something, such as the latest changes. It changes nothing.", schema([]string{"what"}, map[string]string{"what": "One of the names after \"show\" in the page."}),
		during(func(d *Desk, a map[string]any) string { return d.Show(str(a, "what")) })},
	{"logs", "Read the newest log lines of one machine.", schema([]string{"machine"}, map[string]string{"machine": "The name of the machine."}),
		during(func(d *Desk, a map[string]any) string { return d.Logs(str(a, "machine")) })},
	{"do", "Do something to the running system. Some actions help, some do nothing, and some do harm.",
		schema([]string{"action"}, map[string]string{"action": "One of the names after \"do\" in the page.", "with": "The value it needs, if it needs one."}),
		during(func(d *Desk, a map[string]any) string { return d.Act(str(a, "action"), str(a, "with")) })},
	{"wait", "Let some seconds pass and see how things are then.", schema([]string{"seconds"}, map[string]string{"seconds": "How long, at most 10."}),
		during(func(d *Desk, a map[string]any) string { n, _ := a["seconds"].(float64); return d.Wait(n) })},
	{"give_up", "End the shift without a repair and read what it was.", schema(nil, nil), func(s *server, _ map[string]any) string {
		if s.desk == nil {
			return "No shift is going on."
		}
		return s.finish()
	}},
}

// ServeMCP answers messages until the input ends.
func ServeMCP(in io.Reader, out io.Writer) error {
	s := &server{}
	defer func() {
		if s.desk != nil {
			s.desk.Close()
		}
	}()
	enc := json.NewEncoder(out)
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var m message
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			if err := enc.Encode(message{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &problem{-32700, "this isn't JSON"}}); err != nil {
				return err
			}
			continue
		}
		if m.ID == nil { // a notification wants no answer
			continue
		}
		answer := message{JSONRPC: "2.0", ID: m.ID}
		answer.Result, answer.Error = s.handle(m)
		if err := enc.Encode(answer); err != nil {
			return err
		}
	}
	return lines.Err()
}

func (s *server) handle(m message) (any, *problem) {
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(m.Params, &p)
		switch p.ProtocolVersion {
		case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25": // nothing here differs between them
		default:
			p.ProtocolVersion = "2025-11-25"
		}
		return map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]string{"name": "outage-museum", "version": "1"},
			"instructions":    "You are the engineer on call. Call start_shift, find out what is wrong, and repair it.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, &problem{-32602, "I can't read these parameters"}
		}
		for _, t := range tools {
			if t.Name == p.Name {
				return map[string]any{"content": []map[string]string{{"type": "text", "text": t.call(s, p.Arguments)}}, "isError": false}, nil
			}
		}
		return nil, &problem{-32602, "there is no tool called " + p.Name}
	}
	return nil, &problem{-32601, "I don't know the method " + m.Method}
}
