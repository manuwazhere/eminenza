package cardigann

import (
	"strings"
	"testing"
	"time"
)

func TestFilters(t *testing.T) {
	e := &Engine{now: func() time.Time { return testNow }}
	v := vars{Config: map[string]string{"x": "X"}}
	for _, c := range []struct {
		in   string
		f    Filter
		want string
	}{
		{"a.b.c", Filter{"replace", Args{".", " "}}, "a b c"},
		{"Il Film [GRP]", Filter{"re_replace", Args{`\[(\w+)\]`, "($1)"}}, "Il Film (GRP)"},
		{"id=123&x", Filter{"regexp", Args{`id=(\d+)`}}, "123"},
		{"abc", Filter{"regexp", Args{`zz`}}, ""},
		{"a/b/c", Filter{"split", Args{"/", "-1"}}, "c"},
		{"a/b/c", Filter{"split", Args{"/", "1"}}, "b"},
		{"  x  ", Filter{"trim", nil}, "x"},
		{"--x--", Filter{"trim", Args{"-"}}, "x"},
		{"x", Filter{"append", Args{"{{ .Config.x }}!"}}, "xX!"},
		{"x", Filter{"prepend", Args{"/"}}, "/x"},
		{"AbC", Filter{"tolower", nil}, "abc"},
		{"a+b%20c", Filter{"urldecode", nil}, "a b c"},
		{"a b", Filter{"urlencode", nil}, "a+b"},
		{"&amp;&lt;", Filter{"htmldecode", nil}, "&<"},
		{`a:b/c?`, Filter{"validfilename", nil}, "abc"},
		{"https://x.example/d?id=7&n=a", Filter{"querystring", Args{"id"}}, "7"},
		{"05/03/2024 21:30", Filter{"dateparse", Args{"dd/MM/yyyy HH:mm"}}, "2024-03-05T21:30:00Z"},
		{"1 day, 3 hours ago", Filter{"timeago", nil}, "2026-12-17T12:00:00Z"},
		{"an hour ago", Filter{"timeago", nil}, "2026-12-18T14:00:00Z"},
		{"Yesterday 10:30", Filter{"fuzzytime", nil}, "2026-12-17T10:30:00Z"},
		{"Dec 1, 2025", Filter{"fuzzytime", nil}, "2025-12-01T00:00:00Z"},
		{"1700000000", Filter{"fuzzytime", nil}, "2023-11-14T22:13:20Z"},
	} {
		got, err := e.applyFilter(c.in, c.f, v)
		if err != nil || got != c.want {
			t.Errorf("%s %q (%q) = %q, %v; want %q", c.f.Name, c.f.Args, c.in, got, err, c.want)
		}
	}
}

func TestDateLayoutWithoutYear(t *testing.T) {
	got, err := parseLayout("MMM d HH:mm", "Dec 25 10:00", testNow)
	if err != nil || got.Year() != 2025 {
		t.Errorf("a day ahead without the year = %v, %v; want the year before", got, err)
	}
	got, err = parseLayout("MMM d", "Dec 1", testNow)
	if err != nil || got.Year() != 2026 {
		t.Errorf("a day behind without the year = %v, %v; want this year", got, err)
	}
}

func TestSizesAndCounts(t *testing.T) {
	for in, want := range map[string]int64{
		"1.5 GB": 1610612736, "700 MiB": 700 << 20, "1,5 GB": 1610612736, "1,024.5 KB": 1049088,
		"12345": 12345, "3 TB": 3 << 40, "10 bytes": 10,
	} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
}

// The replacement of re_replace is read as in .NET: $1 and ${name} are
// groups, $$ is a dollar, a $ that starts no group stays as it is.
func TestReReplaceDotnetReplacement(t *testing.T) {
	e := &Engine{now: func() time.Time { return testNow }}
	for repl, want := range map[string]string{"$1x": "ax", "${name}": "a", "$$": "$", "a$": "a$", "$x": "$x"} {
		got, err := e.applyFilter("a", Filter{"re_replace", Args{`(?<name>a)`, repl}}, vars{})
		if err != nil || got != want {
			t.Errorf("re_replace with %q = %q, %v; want %q", repl, got, err, want)
		}
	}
}

// The patterns of the definitions are read as .NET reads them (regexp2):
// \w, \W, \d and \b are Unicode, so an Italian title stays intact;
// lookaround and the blocks \p{Is…} work.
func TestDefinitionRegexpsAreDotnet(t *testing.T) {
	e := &Engine{now: func() time.Time { return testNow }}
	for _, c := range []struct {
		in   string
		f    Filter
		want string
	}{
		{"Città più", Filter{"re_replace", Args{`\W+`, "."}}, "Città.più"},
		{"Città più", Filter{"regexp", Args{`(\w+)$`}}, "più"},
		{"Città più bella", Filter{"re_replace", Args{`\bpiù\b`, "X"}}, "Città X bella"},
		{"anno ١٢", Filter{"regexp", Args{`(\d+)`}}, "١٢"},
		{"Film MULTI ITA", Filter{"re_replace", Args{`MULTI(?!.*(?:FRENCH|ENGLISH))`, "MULTi-ITA"}}, "Film MULTi-ITA ITA"},
		{"Film MULTI FRENCH", Filter{"re_replace", Args{`MULTI(?!.*(?:FRENCH|ENGLISH))`, "MULTi-ITA"}}, "Film MULTI FRENCH"},
		{"Città 中文 più", Filter{"re_replace", Args{`([\p{IsCJKUnifiedIdeographs}\W]+)`, "."}}, "Città.più"},
		{"x(1)y", Filter{"re_replace", Args{`(.)\(1\)\1?`, "$1"}}, "xy"},
	} {
		got, err := e.applyFilter(c.in, c.f, vars{})
		if err != nil || got != c.want {
			t.Errorf("%s %q on %q = %q, %v; want %q", c.f.Name, c.f.Args, c.in, got, err, c.want)
		}
	}
	if f := checkFilter(Filter{"re_replace", Args{`([\p{IsCJKUnifiedIdeographs}\W]+)`, "."}}); f != nil {
		t.Errorf("checkFilter of a block pattern = %v, want nil", f)
	}
	got, err := renderText(`{{ re_replace .Keywords "\\bpiù\\b" "meno" }}`, vars{Keywords: "Città più bella"}, nil, 2026)
	if err != nil || got != "Città meno bella" {
		t.Errorf("template re_replace = %q, %v; want the Unicode \\b", got, err)
	}
}

// A pattern that backtracks without end on a text from a site stops at the
// timeout, and the timeout is an error of the filter.
func TestDefinitionRegexpTimeout(t *testing.T) {
	e := &Engine{now: func() time.Time { return testNow }}
	in := strings.Repeat("a", 40) + "!"
	start := time.Now()
	_, err := e.applyFilter(in, Filter{"re_replace", Args{`^(a+)+$`, ""}}, vars{})
	if err == nil {
		t.Fatal("no error on a pattern that backtracks without end")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("stopped after %v, want about %v", d, regexpTimeout)
	}
	if _, err := e.applyFilter(in, Filter{"regexp", Args{`^(a+)+$`}}, vars{}); err == nil {
		t.Error("regexp: no error on a pattern that backtracks without end")
	}
}

func TestDotnetBlocks(t *testing.T) {
	for in, want := range map[string]string{
		`\p{IsCyrillic}+`:                   `[Ѐ-ӿ]+`,
		`\P{IsCyrillic}`:                    `[^Ѐ-ӿ]`,
		`([\p{IsCJKUnifiedIdeographs}\W]+)`: `([一-鿿\W]+)`,
		`[^\p{IsCyrillic}a]`:                `[^Ѐ-ӿa]`,
		`[\P{IsCyrillic}]`:                  `[\P{IsCyrillic}]`,
		`\\p{IsCyrillic}`:                   `\\p{IsCyrillic}`,
		`[]\p{IsCyrillic}]\p{IsCyrillic}`:   `[]Ѐ-ӿ][Ѐ-ӿ]`,
		`[a-z-[\p{IsBasicLatin}]]`:          `[a-z-[\u0000-\u007F]]`,
		`\p{IsNessunBlocco}`:                `\p{IsNessunBlocco}`,
		`\p{L}`:                             `\p{L}`,
	} {
		if got := dotnetBlocks(in); got != want {
			t.Errorf("dotnetBlocks(%q) = %q, want %q", in, got, want)
		}
	}
}
