package cardigann

import (
	"fmt"
	"maps"
	"strings"
	"text/template"
)

// The templates of the definitions are Go templates ({{ if .Keywords }},
// {{ .Config.sort }}, {{ join .Categories "," }}, {{ re_replace … }}), so
// text/template reads them. Missing keys give "": every map of the data is a
// map of strings.

var templateFuncs = template.FuncMap{
	"join": func(list []string, sep string) string { return strings.Join(list, sep) },
	"re_replace": func(s, pattern, repl string) (string, error) {
		re, err := compileRegexp(pattern)
		if err != nil {
			return "", err
		}
		return re.Replace(s, repl, -1, -1)
	},
}

func parseTemplate(text string) (*template.Template, error) {
	return template.New("").Funcs(templateFuncs).Option("missingkey=zero").Parse(text)
}

// vars are the variables of a template: .Config, .Query, .Result and
// .Today are maps of strings, .Categories a list, the others strings.
type vars struct {
	Config     map[string]string
	Query      map[string]string
	Result     map[string]string
	Keywords   string
	Categories []string
	// Match is what andmatch looks for in the title: the words searched,
	// without the season or the episode the app added. Not for the templates.
	Match string
	// DownloadURI is .DownloadUri, the link of a release in the download
	// block.
	DownloadURI map[string]any
}

func (v vars) data(escape func(string) string, year int) map[string]any {
	esc := func(m map[string]string) map[string]string {
		if escape == nil {
			return m
		}
		out := make(map[string]string, len(m))
		for k, s := range m {
			out[k] = escape(s)
		}
		return out
	}
	kw := v.Keywords
	cats := v.Categories
	if escape != nil {
		kw = escape(kw)
		cats = make([]string, len(v.Categories))
		for i, c := range v.Categories {
			cats[i] = escape(c)
		}
	}
	return map[string]any{
		"Config":      esc(v.Config),
		"Query":       esc(v.Query),
		"Result":      esc(maps.Clone(v.Result)),
		"Keywords":    kw,
		"Categories":  cats,
		"Today":       map[string]string{"Year": fmt.Sprint(year)},
		"DownloadUri": v.DownloadURI,
		"True":        "True",
		"False":       "",
	}
}

// render runs a template of the definition. escape, when set, is applied to
// every variable (the path of a search URL-encodes them, as Prowlarr does).
func (e *Engine) render(text string, v vars, escape func(string) string) (string, error) {
	return renderText(text, v, escape, e.now().Year())
}

// renderText runs a template with the year of .Today.Year.
func renderText(text string, v vars, escape func(string) string, year int) (string, error) {
	if !strings.Contains(text, "{{") {
		return text, nil
	}
	t, err := parseTemplate(text)
	if err != nil {
		return "", fmt.Errorf("template %q: %w", text, err)
	}
	var b strings.Builder
	if err := t.Execute(&b, v.data(escape, year)); err != nil {
		return "", fmt.Errorf("template %q: %w", text, err)
	}
	return b.String(), nil
}
