package cardigann

import (
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// applyFilters runs the filters in order on a value.
func (e *Engine) applyFilters(value string, fs []Filter, v vars) (string, error) {
	for _, f := range fs {
		var err error
		if value, err = e.applyFilter(value, f, v); err != nil {
			return "", fmt.Errorf("filter %s: %w", f.Name, err)
		}
	}
	return value, nil
}

func arg(f Filter, i int) string {
	if i < len(f.Args) {
		return f.Args[i]
	}
	return ""
}

func (e *Engine) applyFilter(s string, f Filter, v vars) (string, error) {
	switch f.Name {
	case "replace":
		return strings.ReplaceAll(s, arg(f, 0), arg(f, 1)), nil
	case "re_replace":
		re, err := compileRegexp(arg(f, 0))
		if err != nil {
			return "", err
		}
		return re.Replace(s, arg(f, 1), -1, -1)
	case "regexp":
		re, err := compileRegexp(arg(f, 0))
		if err != nil {
			return "", err
		}
		m, err := re.FindStringMatch(s)
		switch {
		case err != nil:
			return "", err
		case m == nil:
			return "", nil
		case m.GroupCount() > 1:
			return m.GroupByNumber(1).String(), nil
		}
		return m.String(), nil
	case "split":
		sep := arg(f, 0)
		if sep == "" {
			return "", fmt.Errorf("no separator")
		}
		pos, err := strconv.Atoi(arg(f, 1))
		if err != nil {
			return "", err
		}
		parts := strings.Split(s, sep[:1])
		if pos < 0 {
			pos += len(parts)
		}
		if pos < 0 || pos >= len(parts) {
			return "", fmt.Errorf("index %s out of %d parts", arg(f, 1), len(parts))
		}
		return parts[pos], nil
	case "trim":
		if c := arg(f, 0); c != "" {
			return strings.Trim(s, c), nil
		}
		return strings.TrimSpace(s), nil
	case "append":
		a, err := e.render(arg(f, 0), v, nil)
		return s + a, err
	case "prepend":
		a, err := e.render(arg(f, 0), v, nil)
		return a + s, err
	case "tolower":
		return strings.ToLower(s), nil
	case "toupper":
		return strings.ToUpper(s), nil
	case "urldecode":
		d, err := url.QueryUnescape(s)
		if err != nil {
			return s, nil
		}
		return d, nil
	case "urlencode":
		return url.QueryEscape(s), nil
	case "htmldecode":
		return html.UnescapeString(s), nil
	case "htmlencode":
		return html.EscapeString(s), nil
	case "validfilename":
		return validFilename(s), nil
	case "querystring":
		u, err := url.Parse(s)
		if err != nil {
			return "", err
		}
		return u.Query().Get(arg(f, 0)), nil
	case "dateparse", "timeparse":
		t, err := parseLayout(arg(f, 0), s, e.now())
		if err != nil {
			return "", err
		}
		return t.Format(time.RFC3339), nil
	case "timeago", "reltime":
		t, err := timeAgo(s, e.now())
		if err != nil {
			return "", err
		}
		return t.Format(time.RFC3339), nil
	case "diacritics":
		return removeDiacritics(s), nil
	case "fuzzytime":
		t, err := fuzzyTime(s, e.now())
		if err != nil {
			return "", err
		}
		return t.Format(time.RFC3339), nil
	}
	return "", fmt.Errorf("not implemented")
}

// removeDiacritics drops the accents: "è" becomes "e" (decomposition, then
// the combining marks out), as RemoveAccent of Prowlarr.
func removeDiacritics(s string) string {
	d := norm.NFD.String(s)
	d = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, d)
	return norm.NFC.String(d)
}

// validFilename drops the characters a file name cannot have.
func validFilename(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return -1
		}
		return r
	}, s)
}
