package cardigann

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The JSON answers are read as Prowlarr reads them with Json.NET: the
// selectors are simple paths ("response.docs", "$[0].id", "files[0].name",
// "['a b']"), and the rows selector can add :has(x), :not(x) and
// :contains(text) after the path. Wildcards, filters ("?(…)") and
// recursive descent are not implemented; Check reports them.

// decodeJSON reads an answer keeping the numbers as they are written.
func decodeJSON(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("read JSON: %w", err)
	}
	return v, nil
}

// jsonStep is one step of a path: a key, or an index when key is "".
type jsonStep struct {
	key   string
	index int
	isKey bool
}

// parseJSONPath reads a path; "" and "$" are the token itself.
func parseJSONPath(p string) ([]jsonStep, error) {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "$")
	var out []jsonStep
	for p != "" {
		switch {
		case p[0] == '.':
			p = p[1:]
			if p == "" || p[0] == '.' || p[0] == '[' {
				return nil, errors.New("recursive descent or empty key")
			}
		case p[0] == '[':
			end := strings.IndexByte(p, ']')
			if end < 0 {
				return nil, errors.New("no ]")
			}
			in := strings.TrimSpace(p[1:end])
			p = p[end+1:]
			if len(in) >= 2 && (in[0] == '\'' || in[0] == '"') && in[len(in)-1] == in[0] {
				out = append(out, jsonStep{key: in[1 : len(in)-1], isKey: true})
				continue
			}
			n, err := strconv.Atoi(in)
			if err != nil {
				return nil, fmt.Errorf("index %q", in)
			}
			out = append(out, jsonStep{index: n})
			continue
		}
		i := strings.IndexAny(p, ".[")
		if i < 0 {
			i = len(p)
		}
		key := p[:i]
		if key == "" || strings.ContainsAny(key, "*?()]'\" ") {
			return nil, fmt.Errorf("key %q", key)
		}
		out = append(out, jsonStep{key: key, isKey: true})
		p = p[i:]
	}
	return out, nil
}

// jsonSelect follows a path; a step that is not there gives false. A
// negative index counts from the end, as in Json.NET.
func jsonSelect(tok any, p string) (any, bool, error) {
	steps, err := parseJSONPath(p)
	if err != nil {
		return nil, false, fmt.Errorf("JSON path %q: %w", p, err)
	}
	for _, s := range steps {
		if s.isKey {
			m, ok := tok.(map[string]any)
			if !ok {
				return nil, false, nil
			}
			if tok, ok = m[s.key]; !ok {
				return nil, false, nil
			}
			continue
		}
		a, ok := tok.([]any)
		if !ok {
			return nil, false, nil
		}
		i := s.index
		if i < 0 {
			i += len(a)
		}
		if i < 0 || i >= len(a) {
			return nil, false, nil
		}
		tok = a[i]
	}
	return tok, true, nil
}

// jsonModifier is a :has(x), :not(x) or :contains(x) after a path.
type jsonModifier struct{ name, arg string }

// splitJSONSelector splits "path:has(a:contains(b)):not(c)" into the path
// and its modifiers, parentheses balanced.
func splitJSONSelector(s string) (string, []jsonModifier, error) {
	i := strings.IndexByte(s, ':')
	if i < 0 {
		return s, nil, nil
	}
	path, rest := s[:i], s[i:]
	var mods []jsonModifier
	for rest != "" {
		open := strings.IndexByte(rest, '(')
		if rest[0] != ':' || open < 0 {
			return "", nil, fmt.Errorf("JSON selector %q", s)
		}
		name := rest[1:open]
		depth, end := 0, -1
		for j := open; j < len(rest); j++ {
			if rest[j] == '(' {
				depth++
			} else if rest[j] == ')' {
				if depth--; depth == 0 {
					end = j
					break
				}
			}
		}
		if end < 0 {
			return "", nil, fmt.Errorf("JSON selector %q: no )", s)
		}
		if name != "has" && name != "not" && name != "contains" {
			return "", nil, fmt.Errorf("JSON selector %q: :%s", s, name)
		}
		mods = append(mods, jsonModifier{name: name, arg: rest[open+1 : end]})
		rest = rest[end+1:]
	}
	return path, mods, nil
}

// checkJSONSelector tells whether a selector of the rows (with modifiers)
// or of a field (a path only) can be read.
func checkJSONSelector(s string, modifiers bool) error {
	path, mods, err := splitJSONSelector(s)
	if err != nil {
		return err
	}
	if len(mods) > 0 && !modifiers {
		return fmt.Errorf("JSON selector %q: modifiers", s)
	}
	if _, err := parseJSONPath(path); err != nil {
		return err
	}
	for _, m := range mods {
		if m.name != "contains" {
			if err := checkJSONSelector(m.arg, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// jsonMatch follows the path of a selector and applies its modifiers: false
// when the path is not there or a modifier refuses the token.
func jsonMatch(tok any, s string) (any, bool, error) {
	path, mods, err := splitJSONSelector(s)
	if err != nil {
		return nil, false, err
	}
	t, ok, err := jsonSelect(tok, path)
	if err != nil || !ok {
		return nil, false, err
	}
	for _, m := range mods {
		switch m.name {
		case "has", "not":
			_, found, err := jsonMatch(t, m.arg)
			if err != nil {
				return nil, false, err
			}
			if found != (m.name == "has") {
				return nil, false, nil
			}
		case "contains":
			if !strings.Contains(jsonText(t), unquote(m.arg)) {
				return nil, false, nil
			}
		}
	}
	return t, true, nil
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// isoDate is a string Json.NET reads as a date when it parses an answer
// with its default settings, as Prowlarr does (JToken.Parse): an ISO 8601
// date and time, with up to 7 digits of fraction and an optional zone.
var isoDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,7})?(Z|[+-]\d{2}(:?\d{2})?)?$`)

// jsonDate is s as Value<string>() gives a date read by Json.NET, in the
// invariant culture: "MM/dd/yyyy HH:mm:ss", without fraction and zone. The
// definitions count on it (an API of UNIT3D appends a zone and parses
// "MM/dd/yyyy HH:mm:ss zzz"). A time with "Z" or without a zone keeps its
// clock; one with an offset is converted, to UTC here (Json.NET converts it
// to the local time of the machine). A string that is not a valid date
// stays as it is, as in Json.NET.
func jsonDate(s string) string {
	if !isoDate.MatchString(s) {
		return s
	}
	clock, zone := s[:19], strings.TrimLeft(s[19:], ".0123456789") // no fraction
	layout := "2006-01-02T15:04:05"
	switch len(zone) {
	case 0:
	case 1:
		layout += "Z"
	case 3:
		layout += "-07"
	case 5:
		layout += "-0700"
	default:
		layout += "-07:00"
	}
	t, err := time.Parse(layout, clock+zone)
	if err != nil {
		return s
	}
	if len(zone) > 1 {
		t = t.UTC()
	}
	return t.Format("01/02/2006 15:04:05")
}

// jsonText is a token as text: a string as it is (a date as Json.NET
// writes it, jsonDate), a number as written, a boolean as Json.NET writes
// it (True, False), anything else as JSON.
func jsonText(t any) string {
	switch v := t.(type) {
	case string:
		return jsonDate(v)
	case json.Number:
		return v.String()
	case bool:
		if v {
			return "True"
		}
		return "False"
	case nil:
		return ""
	}
	b, _ := json.Marshal(t)
	return string(b)
}

// jsonValue reads the selector of a field from a row: null and a missing
// path match nothing; a list gives its items joined by commas; an object is
// an error. The case block compares the value with its keys ("*" is any).
func (e *Engine) jsonValue(row, parent any, s Selector, v vars) (string, error) {
	var val string
	if s.Selector != "" {
		sel, err := e.render(s.Selector, v, nil)
		if err != nil {
			return "", err
		}
		from := row
		if strings.HasPrefix(sel, "..") {
			from = parent
		}
		t, ok, err := jsonSelect(from, strings.TrimLeft(sel, "."))
		if err != nil {
			return "", err
		}
		if !ok || t == nil {
			return "", errNoMatch
		}
		switch x := t.(type) {
		case map[string]any:
			return "", fmt.Errorf("JSON selector %q: an object", sel)
		case []any:
			parts := make([]string, len(x))
			for i, it := range x {
				parts[i] = jsonText(it)
			}
			val = strings.Join(parts, ",")
		default:
			val = jsonText(x)
		}
	}
	// As in Prowlarr the value of a case is a template, and a value that no
	// case matches stays as it is: only without a value (no selector) is it
	// an error.
	if len(s.Case) > 0 {
		for _, c := range s.Case {
			if (s.Selector != "" && c.Key == val) || c.Key == "*" {
				return e.render(c.Value, v, nil)
			}
		}
		if s.Selector == "" {
			return "", errors.New("no case matched")
		}
	}
	return normalizeSpace(val), nil
}

// jsonPicker reads the fields of a JSON row; parent is the row when the
// rows have an attribute (a selector starting with ".." reads it).
func (e *Engine) jsonPicker(row, parent any) picker {
	return func(s Selector, v vars) (string, error) { return e.jsonValue(row, parent, s, v) }
}

// parseJSON reads the releases of a JSON answer: the count (none when
// below 1), the rows, then the attribute and multiple of the rows.
func (e *Engine) parseJSON(body []byte, v vars) ([]picker, error) {
	doc, err := decodeJSON(body)
	if err != nil {
		return nil, err
	}
	r := e.def.Search.Rows
	if r.Count != nil {
		c, err := e.value(*r.Count, v, e.jsonPicker(doc, doc))
		if n, perr := strconv.Atoi(strings.TrimSpace(c)); err == nil && perr == nil && n < 1 {
			return nil, nil
		}
	}
	rs, err := e.render(r.Selector, v, nil)
	if err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}
	path, mods, err := splitJSONSelector(rs)
	if err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}
	t, ok, err := jsonSelect(doc, path)
	if err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}
	list, isList := t.([]any)
	if !ok || !isList {
		return nil, fmt.Errorf("rows: %q is not a list", path)
	}
	filter := ""
	for _, m := range mods {
		filter += ":" + m.name + "(" + m.arg + ")"
	}
	var out []picker
	for _, row := range list {
		if _, ok, err := jsonMatch(row, filter); err != nil {
			return nil, fmt.Errorf("rows: %w", err)
		} else if !ok {
			continue
		}
		sub := row
		if r.Attribute != "" {
			a, ok, err := jsonSelect(row, r.Attribute)
			if err != nil {
				return nil, fmt.Errorf("rows attribute: %w", err)
			}
			if !ok || a == nil {
				if r.MissingAttributeEqualsNoResults {
					return nil, nil
				}
				continue
			}
			sub = a
		}
		items := []any{sub}
		if r.Multiple {
			items = nil
			switch x := sub.(type) {
			case []any:
				items = x
			case map[string]any:
				for _, k := range slices.Sorted(maps.Keys(x)) {
					items = append(items, x[k])
				}
			}
		}
		for _, it := range items {
			out = append(out, e.jsonPicker(it, row))
		}
	}
	return out, nil
}
