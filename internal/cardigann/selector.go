package cardigann

import (
	"strings"

	"github.com/andybalholm/cascadia"
)

// compileSelector compiles a CSS selector of a definition. The definitions
// are written for AngleSharp, which also takes any text of :contains
// without quotes (`:contains(Luigi Rossi)`, often from a template);
// cascadia takes a bare identifier only, so the text is quoted first.
// A selector may be a group (`a, b, font`), as AngleSharp takes it
// everywhere; Query on a group gives the first element in document
// order, as QuerySelector does.
func compileSelector(s string) (cascadia.Matcher, error) {
	return cascadia.ParseGroup(quoteContains(s))
}

// quoteContains puts between double quotes the bare argument of every
// :contains( of a selector. A quoted argument stays as it is.
func quoteContains(s string) string {
	const tag = ":contains("
	var b strings.Builder
	for {
		i := strings.Index(s, tag)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i+len(tag)])
		s = s[i+len(tag):]
		if a := strings.TrimLeft(s, " "); a != "" && (a[0] == '"' || a[0] == '\'') {
			continue
		}
		j := strings.IndexByte(s, ')')
		if j < 0 {
			b.WriteString(s)
			return b.String()
		}
		arg := strings.TrimSpace(s[:j])
		arg = strings.ReplaceAll(arg, `\`, `\\`)
		arg = strings.ReplaceAll(arg, `"`, `\"`)
		b.WriteString(`"` + arg + `"`)
		s = s[j:]
	}
}
