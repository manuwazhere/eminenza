package build

import "testing"

func TestVersion(t *testing.T) {
	defer func(c, d string) { Commit, Date = c, d }(Commit, Date)
	for _, c := range []struct{ commit, date, want string }{
		{"", "", Number + " · build di sviluppo"},
		{"3643595aa11", "2026-12-27", Number + " · 3643595 · 27/12/2026"},
		{"3643595aa11", "ieri", Number + " · 3643595"},
	} {
		Commit, Date = c.commit, c.date
		if got := Version(); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}
