package study

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"os"
	"path/filepath"

	"github.com/builtbyshailendra/outage-museum/internal/exhibits"
	"github.com/builtbyshailendra/outage-museum/internal/world"
)

//go:embed web
var web embed.FS

// view is one case the way the page needs it.
type view struct {
	On      []world.Safeguard `json:"on"`
	Verdict Verdict           `json:"verdict"`
	Share   float64           `json:"share"`
	Damage  float64           `json:"damage"`
	Failed  float64           `json:"failed"`
	Run     world.Record      `json:"run"`
}

func (r *Results) view(plain, c *Case) view {
	v, share := Judge(plain, c)
	if plain == c {
		v = ""
	}
	failed := 0.0
	for _, f := range c.Failed {
		failed += f / float64(len(c.Failed))
	}
	return view{c.Safeguards, v, share, c.Average(), failed, c.Middle}
}

// Page builds the web page: one file, with the results, the style and the font inside.
func Page(r *Results, path string) error {
	type room struct {
		exhibits.Exhibit
		Plain view                     `json:"plain"`
		One   map[world.Safeguard]view `json:"one"`
		Kit   *view                    `json:"kit"`
	}
	kit := r.Chosen()
	var rooms []room
	for _, e := range exhibits.All {
		plain := r.Find(e.ID)
		x := room{Exhibit: e, Plain: r.view(plain, plain), One: map[world.Safeguard]view{}}
		for _, g := range world.Safeguards {
			if c := r.Find(e.ID, g.ID); c != nil {
				x.One[g.ID] = r.view(plain, c)
			}
		}
		if c := r.KitCase(e.ID, kit); c != nil {
			v := r.view(plain, c)
			x.Kit = &v
		}
		rooms = append(rooms, x)
	}
	data, err := json.Marshal(map[string]any{"rooms": rooms, "safeguards": world.Safeguards, "kit": kit,
		"times": r.Times, "date": r.Date, "machine": r.Machine})
	if err != nil {
		return err
	}
	read := func(name string) string { b, err := web.ReadFile("web/" + name); world.Must(err); return string(b) }
	t, err := template.New("page").Parse(read("page.html"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return t.Execute(f, map[string]any{
		"Style":    template.CSS(read("page.css")),
		"Script":   template.JS(read("page.js")),
		"Font":     template.URL("data:font/woff2;base64," + base64.StdEncoding.EncodeToString([]byte(read("archivo.woff2")))),
		"Data":     template.JS(data),
		"Findings": r.Findings(),
		"Results":  r,
	})
}
