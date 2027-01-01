package view

import (
	"regexp"
	"sort"
	"strings"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// WhereRow is a service where a title can be watched, once, with the ways:
// "Abbonamento", "Noleggio" and "Acquisto".
type WhereRow struct {
	Name     string
	LogoPath string
	Offers   []string
	// Cols and First place the service on a wide screen (LayOutWhere): its
	// row has Cols columns (4 or 3), and First starts a row.
	Cols  int
	First bool
}

// adsVariant matches the name of a cheaper variant of the same service:
// "Netflix Standard with Ads", "Amazon Prime Video con pubblicità".
var adsVariant = regexp.MustCompile(`(?i)\s+(standard\s+|basic\s+|premium\s+)?(with|con)\s+(ads|pubblicit[àa]|annunci)$`)

// WhereToWatch groups the offers by service: a service that is in a
// subscription and for rent is one row with both ways, and the variants of a
// service (with ads) are the same service. Subscriptions come first, then
// rent, then purchase; within each, the services TMDB puts forward come first.
func WhereToWatch(a tmdb.Availability) []WhereRow {
	type entry struct {
		row      WhereRow
		rank     int // 0 subscription, 1 rent, 2 purchase: the best way it has
		priority int
		plain    bool // the logo is of a variant without "with ads"
	}
	byName := map[string]*entry{}
	var order []string
	add := func(ps []tmdb.Provider, offer string, rank int) {
		for _, p := range ps {
			base := strings.TrimSpace(adsVariant.ReplaceAllString(p.Name, ""))
			key := strings.ToLower(base)
			e := byName[key]
			if e == nil {
				e = &entry{row: WhereRow{Name: base}, rank: rank, priority: p.Priority}
				byName[key] = e
				order = append(order, key)
			}
			if !contains(e.row.Offers, offer) {
				e.row.Offers = append(e.row.Offers, offer)
			}
			e.rank = min(e.rank, rank)
			if p.Priority < e.priority {
				e.priority = p.Priority
			}
			plain := !adsVariant.MatchString(p.Name)
			if p.LogoPath != "" && (e.row.LogoPath == "" || plain && !e.plain) {
				e.row.LogoPath, e.plain = p.LogoPath, plain
			}
		}
	}
	add(a.Flatrate, "Abbonamento", 0)
	add(a.Rent, "Noleggio", 1)
	add(a.Buy, "Acquisto", 2)
	sort.SliceStable(order, func(i, j int) bool {
		x, y := byName[order[i]], byName[order[j]]
		if x.rank != y.rank {
			return x.rank < y.rank
		}
		if x.priority != y.priority {
			return x.priority < y.priority
		}
		return x.row.Name < y.row.Name
	})
	var out []WhereRow
	for _, k := range order {
		out = append(out, byName[k].row)
	}
	return out
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Long reports whether a service has all three ways: it takes a wider column.
func (r WhereRow) Long() bool { return len(r.Offers) == 3 }

// LayOutWhere places the services in rows for a wide screen, keeping their
// order within the long ones and within the short ones. With short ones only,
// the rows are balanced: ⌈n/4⌉ rows of ⌈n/rows⌉ columns each, the last one
// maybe shorter (6 → 3+3, 9 → 3+3+3); one row keeps four columns (R9).
// Otherwise (R8): the long ones first,
// three to a row; one or two long ones left over fill their row to three with
// short ones; then the short ones, four to a row. The last row never has a
// service alone: 4+1 becomes 3+2 and 3+1 becomes 2+2, on three columns. A
// last row of short ones that is not split so keeps four columns, aligned
// with the row above. It returns a copy with Cols and First set.
func LayOutWhere(rows []WhereRow) []WhereRow {
	var long, short []WhereRow
	for _, r := range rows {
		if r.Long() {
			long = append(long, r)
		} else {
			short = append(short, r)
		}
	}
	type line struct {
		items []WhereRow
		cols  int
	}
	var lines []line
	if len(long) == 0 && len(short) > 4 {
		rows := (len(short) + 3) / 4
		cols := (len(short) + rows - 1) / rows
		for len(short) > 0 {
			n := min(cols, len(short))
			lines = append(lines, line{short[:n:n], cols})
			short = short[n:]
		}
	}
	for len(long) >= 3 {
		lines = append(lines, line{long[:3:3], 3})
		long = long[3:]
	}
	if len(long) > 0 {
		n := min(3-len(long), len(short))
		lines = append(lines, line{append(append([]WhereRow{}, long...), short[:n]...), 3})
		short = short[n:]
	}
	for len(short) > 0 {
		n := min(4, len(short))
		lines = append(lines, line{short[:n:n], 4})
		short = short[n:]
	}
	if n := len(lines); n >= 2 && len(lines[n-1].items) == 1 {
		both := append(append([]WhereRow{}, lines[n-2].items...), lines[n-1].items...)
		k := len(both) - 2 // 4+1 → 3+2, 3+1 → 2+2
		lines[n-2] = line{both[:k:k], 3}
		lines[n-1] = line{both[k:], 3}
	}
	out := make([]WhereRow, 0, len(rows))
	for _, l := range lines {
		for i, r := range l.items {
			r.Cols, r.First = l.cols, i == 0
			out = append(out, r)
		}
	}
	return out
}
