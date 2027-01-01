// Package cardigann reads indexer definitions in the Cardigann format
// (schema v11 of the Prowlarr catalog) and runs their searches.
//
// Only a subset of the format is implemented (docs/note/m7.md, steps G1 and
// G4): HTML answers, Go-like templates, CSS selectors, the text and date
// filters, the fields of a release and the download block. Check lists what
// a definition uses beyond that subset. No definition is part of the code:
// they are read from files the user downloaded.
package cardigann

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Definition is a parsed definition file.
type Definition struct {
	ID           string    `yaml:"id"`
	Name         string    `yaml:"name"`
	Description  string    `yaml:"description"`
	Language     string    `yaml:"language"`
	Type         string    `yaml:"type"` // public, semi-private, private
	Encoding     string    `yaml:"encoding"`
	RequestDelay float64   `yaml:"requestDelay"`
	Links        []string  `yaml:"links"`
	LegacyLinks  []string  `yaml:"legacylinks"`
	Caps         Caps      `yaml:"caps"`
	Settings     []Setting `yaml:"settings"`
	Login        *Login    `yaml:"login"`
	Search       Search    `yaml:"search"`
	Download     *Download `yaml:"download"`
}

// Login is the login block of a definition (G3): how a session is opened
// and how it is told to be open.
type Login struct {
	Path       string `yaml:"path"`
	Submitpath string `yaml:"submitpath"`
	// Method is post, form, cookie or get; oneurl is not implemented.
	Method         string              `yaml:"method"`
	Form           string              `yaml:"form"` // the selector of the form of method form; "" is "form"
	Selectors      bool                `yaml:"selectors"`
	Inputs         map[string]Scalar   `yaml:"inputs"`
	SelectorInputs map[string]Selector `yaml:"selectorinputs"`
	Cookies        []string            `yaml:"cookies"` // fixed cookies, "name=value"
	Headers        map[string]Args     `yaml:"headers"`
	Error          []ErrorBlock        `yaml:"error"`
	Test           *LoginTest          `yaml:"test"`
	Captcha        any                 `yaml:"captcha"`
}

// LoginTest is the page that shows an open session: Selector is there.
type LoginTest struct {
	Path     string `yaml:"path"`
	Selector string `yaml:"selector"`
}

// Caps are the categories and search modes of a definition.
type Caps struct {
	CategoryMappings []CategoryMapping   `yaml:"categorymappings"`
	Categories       map[string]Scalar   `yaml:"categories"` // older form: tracker id -> torznab name
	Modes            map[string][]string `yaml:"modes"`
}

// CategoryMapping maps a tracker category to a Torznab one.
type CategoryMapping struct {
	ID   Scalar `yaml:"id"`
	Cat  string `yaml:"cat"`
	Desc string `yaml:"desc"`
}

// Setting is a field the user fills in (or an info_* notice).
type Setting struct {
	Name    string            `yaml:"name"`
	Type    string            `yaml:"type"`
	Label   string            `yaml:"label"`
	Default Scalar            `yaml:"default"`
	Options map[string]string `yaml:"options"`
}

// Search is the search block.
type Search struct {
	Path   string            `yaml:"path"`
	Paths  []Path            `yaml:"paths"`
	Inputs map[string]Scalar `yaml:"inputs"`
	// AllowEmptyInputs sends the inputs whose value is empty or only
	// spaces, of the search and of its paths; without it they are left out,
	// as in Prowlarr.
	AllowEmptyInputs bool            `yaml:"allowEmptyInputs"`
	Headers          map[string]Args `yaml:"headers"`
	KeywordsFilters  []Filter        `yaml:"keywordsfilters"`
	Error            []ErrorBlock    `yaml:"error"`
	Rows             Rows            `yaml:"rows"`
	Fields           Fields          `yaml:"fields"`
	Preprocessing    []Filter        `yaml:"preprocessingfilters"`
}

// Path is one search request.
type Path struct {
	Path           string            `yaml:"path"`
	Method         string            `yaml:"method"`
	Inputs         map[string]Scalar `yaml:"inputs"`
	InheritInputs  *bool             `yaml:"inheritinputs"`
	Categories     []Scalar          `yaml:"categories"`
	Response       Response          `yaml:"response"`
	FollowRedirect bool              `yaml:"followredirect"`
}

// Response tells how an answer is read.
type Response struct {
	Type string `yaml:"type"` // "" or html, json; xml is not implemented
	// NoResultsMessage is an answer that means no results.
	NoResultsMessage *string `yaml:"noResultsMessage"`
}

// ErrorBlock turns a page into an error when its selector matches.
type ErrorBlock struct {
	Selector string    `yaml:"selector"`
	Message  *Selector `yaml:"message"`
}

// Rows selects the releases of a page.
type Rows struct {
	Selector    string    `yaml:"selector"`
	After       int       `yaml:"after"`
	Remove      string    `yaml:"remove"`
	DateHeaders *Selector `yaml:"dateheaders"`
	Filters     []Filter  `yaml:"filters"`
	Count       *Selector `yaml:"count"`
	Attribute   string    `yaml:"attribute"`
	Multiple    bool      `yaml:"multiple"`
	// MissingAttributeEqualsNoResults: a row without the attribute means
	// no results (JSON).
	MissingAttributeEqualsNoResults bool `yaml:"missingAttributeEqualsNoResults"`
}

// Selector reads one value from a row or a page.
type Selector struct {
	Selector  string   `yaml:"selector"`
	Optional  bool     `yaml:"optional"`
	Default   *Scalar  `yaml:"default"`
	Text      *Scalar  `yaml:"text"`
	Attribute string   `yaml:"attribute"`
	Remove    string   `yaml:"remove"`
	Filters   []Filter `yaml:"filters"`
	Case      Cases    `yaml:"case"`
}

// Case is one entry of the case block of a selector: the value given when
// the element matches the selector Key (or holds an element that does).
type Case struct {
	Key   string
	Value string
}

// Cases keep the order of the definition: the first match wins, and "*"
// is usually the last.
type Cases []Case

// UnmarshalYAML reads the mapping in order.
func (c *Cases) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("case: line %d: not a mapping", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if v.Kind != yaml.ScalarNode {
			return fmt.Errorf("case %s: line %d: not a scalar", k.Value, v.Line)
		}
		*c = append(*c, Case{Key: k.Value, Value: v.Value})
	}
	return nil
}

// Field is a named selector of the fields block. Name is the part before
// "|", Modifiers the parts after it ("noappend").
type Field struct {
	Key       string
	Name      string
	Modifiers []string
	Selector
}

// Fields keeps the order of the definition: a field can read the ones before
// it (.Result.name).
type Fields []Field

// UnmarshalYAML reads the mapping in order.
func (f *Fields) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("fields: line %d: not a mapping", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		var s Selector
		if err := n.Content[i+1].Decode(&s); err != nil {
			return fmt.Errorf("field %s: %w", n.Content[i].Value, err)
		}
		parts := strings.Split(n.Content[i].Value, "|")
		*f = append(*f, Field{Key: n.Content[i].Value, Name: parts[0], Modifiers: parts[1:], Selector: s})
	}
	return nil
}

// Filter is a filter with its arguments.
type Filter struct {
	Name string `yaml:"name"`
	Args Args   `yaml:"args"`
}

// Download is the block that turns a details page into a download link.
type Download struct {
	Selectors []Selector `yaml:"selectors"`
	Method    string     `yaml:"method"`
	Before    *Before    `yaml:"before"`
	Infohash  *Infohash  `yaml:"infohash"`
}

// Before is a request sent before the download (.DownloadUri is the link
// of the release); its answer can be the page the infohash is read from.
type Before struct {
	Path         string            `yaml:"path"`
	Method       string            `yaml:"method"`
	Inputs       map[string]Scalar `yaml:"inputs"`
	PathSelector *yaml.Node        `yaml:"pathselector"`
}

// Infohash reads the hash and the title of a magnet from a page.
type Infohash struct {
	Hash              Selector `yaml:"hash"`
	Title             Selector `yaml:"title"`
	UseBeforeResponse bool     `yaml:"usebeforeresponse"`
}

// Scalar is a YAML scalar read as text (numbers and booleans included).
type Scalar string

// UnmarshalYAML accepts any scalar.
func (s *Scalar) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: not a scalar", n.Line)
	}
	*s = Scalar(n.Value)
	return nil
}

// Args is a scalar or a list of scalars.
type Args []string

// UnmarshalYAML accepts a scalar or a sequence of scalars.
func (a *Args) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		*a = Args{n.Value}
	case yaml.SequenceNode:
		for _, c := range n.Content {
			if c.Kind != yaml.ScalarNode {
				return fmt.Errorf("line %d: argument not a scalar", c.Line)
			}
			*a = append(*a, c.Value)
		}
	default:
		return fmt.Errorf("line %d: arguments not a scalar or a list", n.Line)
	}
	return nil
}

// Parse reads a definition.
func Parse(data []byte) (*Definition, error) {
	var d Definition
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("read definition: %w", err)
	}
	if d.ID == "" || d.Name == "" {
		return nil, fmt.Errorf("read definition: no id or name")
	}
	if len(d.Links) == 0 {
		return nil, fmt.Errorf("definition %s: no links", d.ID)
	}
	if d.Search.Path != "" {
		d.Search.Paths = append([]Path{{Path: d.Search.Path}}, d.Search.Paths...)
	}
	return &d, nil
}

// implementedFilters are the filters applyFilter knows.
var implementedFilters = []string{
	"replace", "re_replace", "regexp", "split", "trim", "append", "prepend",
	"tolower", "toupper", "urldecode", "urlencode", "htmldecode", "htmlencode",
	"validfilename", "querystring", "dateparse", "timeparse", "timeago",
	"reltime", "fuzzytime", "diacritics",
}

// config gives the value of every setting: the one in settings, else the
// default. A checkbox is "True" when set and "" otherwise, so a template
// can test it with if.
func (d *Definition) config(settings map[string]string) map[string]string {
	out := map[string]string{}
	for _, s := range d.Settings {
		v, ok := settings[s.Name]
		if !ok {
			v = string(s.Default)
		}
		if s.Type == "checkbox" {
			b, _ := strconv.ParseBool(v)
			v = ""
			if b {
				v = "True"
			}
		}
		out[s.Name] = v
	}
	return out
}

// isJSON tells whether the answers are JSON: then the selectors of the rows
// and of the fields are paths in the JSON, not CSS.
func (d *Definition) isJSON() bool {
	return len(d.Search.Paths) > 0 && strings.EqualFold(d.Search.Paths[0].Response.Type, "json")
}

// Check lists what the definition uses beyond the implemented subset, one
// short English name each ("login", "response json", "filter diacritics").
// An empty list means the search can run.
func (d *Definition) Check() []string {
	var out []string
	add := func(s string) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if l := d.Login; l != nil {
		switch m := strings.ToLower(l.Method); {
		case l.Captcha != nil:
			add("login captcha")
		case m == "":
			add("login without method")
		case m != "post" && m != "form" && m != "cookie" && m != "get":
			add("login " + m)
		}
		if l.Selectors {
			add("login selectors")
		}
		if strings.EqualFold(l.Method, "cookie") {
			if _, ok := l.Inputs["cookie"]; !ok {
				add("login cookie without input")
			}
		}
	}
	if e := strings.ToLower(d.Encoding); e != "" && e != "utf-8" && e != "utf8" {
		add("encoding " + d.Encoding)
	}
	if len(d.Search.Paths) == 0 {
		add("no search path")
	}
	tmpl := func(where, t string) {
		if _, err := parseTemplate(t); err != nil {
			add("template in " + where)
		}
	}
	filters := func(fs []Filter) {
		for _, f := range fs {
			if !slices.Contains(implementedFilters, f.Name) {
				add("filter " + f.Name)
				continue
			}
			if err := checkFilter(f); err != nil {
				add("filter " + f.Name + ": " + err.Error())
			}
		}
	}
	// A selector with a template is checked as the default settings
	// render it.
	defaults := vars{Config: d.config(nil), Query: map[string]string{}, Result: map[string]string{}}
	css := func(where, s string) {
		if s == "" {
			return
		}
		if strings.Contains(s, "{{") {
			r, err := renderText(s, defaults, nil, time.Now().Year())
			if err != nil {
				add("template in " + where)
				return
			}
			s = r
		}
		if _, err := compileSelector(s); err != nil {
			add("selector in " + where)
		}
	}
	jsonSel := d.isJSON()
	jsonCheck := func(where, s string, modifiers bool) {
		if s == "" {
			return
		}
		if strings.Contains(s, "{{") {
			r, err := renderText(s, defaults, nil, time.Now().Year())
			if err != nil {
				add("template in " + where)
				return
			}
			s = r
		}
		if err := checkJSONSelector(strings.TrimLeft(s, "."), modifiers); err != nil {
			add("selector in " + where)
		}
	}
	sel := func(where string, s Selector, json bool) {
		if json {
			jsonCheck(where, s.Selector, false)
			if s.Remove != "" || s.Attribute != "" {
				add("remove or attribute in " + where)
			}
		} else {
			css(where, s.Selector)
			css(where, s.Remove)
			for _, c := range s.Case {
				css(where+" case", c.Key)
			}
		}
		if s.Text != nil {
			tmpl(where, string(*s.Text))
		}
		if s.Default != nil {
			tmpl(where, string(*s.Default))
		}
		filters(s.Filters)
	}
	for _, p := range d.Search.Paths {
		tmpl("path", p.Path)
		if t := strings.ToLower(p.Response.Type); t != "" && t != "html" && t != "json" {
			add("response " + t)
		}
		if strings.EqualFold(p.Response.Type, "json") != jsonSel {
			add("response types mixed")
		}
		if m := strings.ToLower(p.Method); m != "" && m != "get" && m != "post" {
			add("method " + m)
		}
		for _, v := range p.Inputs {
			tmpl("inputs", string(v))
		}
	}
	for _, v := range d.Search.Inputs {
		tmpl("inputs", string(v))
	}
	for _, vs := range d.Search.Headers {
		for _, v := range vs {
			tmpl("headers", v)
		}
	}
	filters(d.Search.KeywordsFilters)
	if len(d.Search.Preprocessing) > 0 {
		add("preprocessingfilters")
	}
	r := d.Search.Rows
	if jsonSel {
		jsonCheck("rows", r.Selector, true)
		jsonCheck("rows attribute", r.Attribute, false)
		if r.Count != nil {
			sel("rows count", *r.Count, true)
		}
	} else {
		css("rows", r.Selector)
		css("rows", r.Remove)
	}
	for _, u := range []struct {
		used bool
		name string
	}{
		{r.Selector == "", "no rows selector"},
		{r.After > 0, "rows after"},
		{r.DateHeaders != nil, "rows dateheaders"},
		{r.Count != nil && !jsonSel, "rows count"},
		{(r.Multiple || r.Attribute != "") && !jsonSel, "rows attribute"},
		{r.Remove != "" && jsonSel, "rows remove"},
	} {
		if u.used {
			add(u.name)
		}
	}
	for _, f := range r.Filters {
		if f.Name != "andmatch" {
			add("rows filter " + f.Name)
			continue
		}
		if len(f.Args) > 1 {
			add("rows filter andmatch: arguments")
		} else if len(f.Args) == 1 {
			if n, err := strconv.Atoi(f.Args[0]); err != nil || n < 0 {
				add("rows filter andmatch: arguments")
			}
		}
	}
	for _, e := range d.Search.Error {
		if e.Selector == "" {
			add("error without selector")
		}
		css("error", e.Selector)
		if e.Message != nil {
			sel("error", *e.Message, false)
		}
	}
	if l := d.Login; l != nil {
		tmpl("login", l.Path)
		tmpl("login", l.Submitpath)
		for _, v := range l.Inputs {
			tmpl("login inputs", string(v))
		}
		for _, vs := range l.Headers {
			for _, v := range vs {
				tmpl("login headers", v)
			}
		}
		for _, c := range l.Cookies {
			tmpl("login cookies", c)
		}
		if strings.EqualFold(l.Method, "form") {
			css("login form", l.Form)
		}
		for k, si := range l.SelectorInputs {
			sel("login selectorinputs "+k, si, false)
		}
		for _, e := range l.Error {
			if e.Selector == "" {
				add("login error without selector")
			}
			css("login error", e.Selector)
			if e.Message != nil {
				sel("login error", *e.Message, false)
			}
		}
		if l.Test != nil {
			tmpl("login test", l.Test.Path)
			css("login test", l.Test.Selector)
		}
	}
	title := false
	for _, f := range d.Search.Fields {
		sel("field "+f.Key, f.Selector, jsonSel)
		title = title || f.Name == "title"
	}
	if !title {
		add("no title field")
	}
	if d.Download != nil {
		if b := d.Download.Before; b != nil {
			if b.PathSelector != nil {
				add("download before pathselector")
			}
			if b.Path == "" {
				add("download before without path")
			}
			tmpl("download before", b.Path)
			for _, v := range b.Inputs {
				tmpl("download before", string(v))
			}
			if m := strings.ToLower(b.Method); m != "" && m != "get" && m != "post" {
				add("download before method " + m)
			}
		}
		if ih := d.Download.Infohash; ih != nil {
			if ih.UseBeforeResponse && d.Download.Before == nil {
				add("download infohash without before")
			}
			sel("download infohash", ih.Hash, false)
			sel("download infohash", ih.Title, false)
		}
		if m := strings.ToLower(d.Download.Method); m != "" && m != "get" {
			add("download method " + m)
		}
		for _, s := range d.Download.Selectors {
			sel("download", s, false)
		}
	}
	return out
}

// checkFilter tells whether the arguments of an implemented filter can be
// used: the regular expressions must compile.
func checkFilter(f Filter) error {
	switch f.Name {
	case "re_replace", "regexp":
		if len(f.Args) == 0 {
			return fmt.Errorf("no pattern")
		}
		if _, err := compileRegexp(f.Args[0]); err != nil {
			return fmt.Errorf("pattern")
		}
	case "split":
		if len(f.Args) < 2 {
			return fmt.Errorf("arguments")
		}
		if _, err := strconv.Atoi(f.Args[1]); err != nil {
			return fmt.Errorf("arguments")
		}
	case "replace":
		if len(f.Args) < 2 {
			return fmt.Errorf("arguments")
		}
	case "dateparse", "timeparse":
		if len(f.Args) == 0 {
			return fmt.Errorf("no layout")
		}
	case "diacritics":
		if len(f.Args) == 0 || f.Args[0] != "replace" {
			return fmt.Errorf("arguments")
		}
	}
	return nil
}
