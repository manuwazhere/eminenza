package view

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

func TestWhereToWatchGroupsByService(t *testing.T) {
	t.Parallel()
	a := tmdb.Availability{
		Flatrate: []tmdb.Provider{
			{ID: 1, Name: "Netflix Standard with Ads", LogoPath: "/ads.jpg", Priority: 9},
			{ID: 2, Name: "Netflix", LogoPath: "/n.jpg", Priority: 3},
			{ID: 3, Name: "Disney Plus", LogoPath: "/d.jpg", Priority: 1},
		},
		Rent: []tmdb.Provider{{ID: 4, Name: "Apple TV", LogoPath: "/a.jpg", Priority: 1}, {ID: 2, Name: "Netflix", Priority: 3}},
		Buy:  []tmdb.Provider{{ID: 4, Name: "Apple TV", Priority: 1}, {ID: 5, Name: "Google Play Movies", LogoPath: "/g.jpg", Priority: 2}},
	}
	got := WhereToWatch(a)
	want := []WhereRow{
		{Name: "Disney Plus", LogoPath: "/d.jpg", Offers: []string{"Abbonamento"}},
		{Name: "Netflix", LogoPath: "/n.jpg", Offers: []string{"Abbonamento", "Noleggio"}}, // one row, and the logo of the plain one
		{Name: "Apple TV", LogoPath: "/a.jpg", Offers: []string{"Noleggio", "Acquisto"}},
		{Name: "Google Play Movies", LogoPath: "/g.jpg", Offers: []string{"Acquisto"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if len(WhereToWatch(tmdb.Availability{})) != 0 {
		t.Error("no offers must give no rows")
	}
	// A variant alone is still the service.
	only := WhereToWatch(tmdb.Availability{Flatrate: []tmdb.Provider{{Name: "Amazon Prime Video con pubblicità", LogoPath: "/p.jpg"}}})
	if len(only) != 1 || only[0].Name != "Amazon Prime Video" || only[0].LogoPath != "/p.jpg" {
		t.Errorf("only = %+v", only)
	}
}

// The rows of the services on a wide screen (R8, 29 November): the long ones
// (all three ways) three to a row, one or two left over filled to three with
// short ones, then the short ones four to a row, never a last row with a
// service alone (4+1 → 3+2, 3+1 → 2+2, on three columns); a last row of short
// ones not split so stays on four columns. In each group the order of before.
// With short ones only the rows are balanced (R9, 30 November): ⌈n/4⌉ rows
// of the same columns, the last one maybe shorter; one row on four columns.
func TestLayOutWhere(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, want string }{
		// The cases of the user.
		{"LLLCCCC", "3[L1 L2 L3] 4[C1 C2 C3 C4]"},
		{"LLCCCCC", "3[L1 L2 C1] 4[C2 C3 C4 C5]"},
		{"LLCC", "3[L1 L2] 3[C1 C2]"},
		{"LLC", "3[L1 L2 C1]"},
		{"CCCCC", "3[C1 C2 C3] 3[C4 C5]"},
		{"CC", "4[C1 C2]"},
		// A last row of short ones that is not split stays on four columns.
		{"CCC", "4[C1 C2 C3]"},
		{"CCCCCC", "3[C1 C2 C3] 3[C4 C5 C6]"},
		{"CCCCCCC", "4[C1 C2 C3 C4] 4[C5 C6 C7]"},
		// One service is a row of one.
		{"", ""},
		{"C", "4[C1]"},
		{"L", "3[L1]"},
		{"LC", "3[L1 C1]"},
		// The long ones first, whatever the order of the list.
		{"CLCLCL", "3[L1 L2 L3] 4[C1 C2 C3]"},
		{"CCCCL", "3[L1 C1 C2] 4[C3 C4]"},
		// Up to 12.
		{"LLLL", "3[L1 L2] 3[L3 L4]"},
		{"LLLLC", "3[L1 L2 L3] 3[L4 C1]"},
		{"LLLLCCC", "3[L1 L2 L3] 3[L4 C1] 3[C2 C3]"},
		{"LLCCCCCC", "3[L1 L2 C1] 3[C2 C3 C4] 3[C5 C6]"},
		{"CCCCCCCCC", "3[C1 C2 C3] 3[C4 C5 C6] 3[C7 C8 C9]"},
		{"LLLLLLLLLL", "3[L1 L2 L3] 3[L4 L5 L6] 3[L7 L8] 3[L9 L10]"},
		{"CCCCCCCCCCC", "4[C1 C2 C3 C4] 4[C5 C6 C7 C8] 4[C9 C10 C11]"},
		{"CCCCCCCCCCCC", "4[C1 C2 C3 C4] 4[C5 C6 C7 C8] 4[C9 C10 C11 C12]"},
		{"LLLLLLLLLLLL", "3[L1 L2 L3] 3[L4 L5 L6] 3[L7 L8 L9] 3[L10 L11 L12]"},
		{"LLLLLLLCCCCC", "3[L1 L2 L3] 3[L4 L5 L6] 3[L7 C1 C2] 4[C3 C4 C5]"},
		{"LLLLCCCCCCCC", "3[L1 L2 L3] 3[L4 C1 C2] 4[C3 C4 C5 C6] 4[C7 C8]"},
		{"LLLLLCCCCCCC", "3[L1 L2 L3] 3[L4 L5 C1] 4[C2 C3 C4 C5] 4[C6 C7]"},
		{"LCCCCC", "3[L1 C1 C2] 4[C3 C4 C5]"},
		{"LCCCCCC", "3[L1 C1 C2] 4[C3 C4 C5 C6]"},
		// Short ones only, balanced (R9): ⌈n/4⌉ rows of the same columns.
		{"CCCCCCCC", "4[C1 C2 C3 C4] 4[C5 C6 C7 C8]"},
		{"CCCCCCCCCC", "4[C1 C2 C3 C4] 4[C5 C6 C7 C8] 4[C9 C10]"},
		// Over 12 the last row is never a service alone, as in R8.
		{"CCCCCCCCCCCCC", "4[C1 C2 C3 C4] 4[C5 C6 C7 C8] 3[C9 C10 C11] 3[C12 C13]"},
	} {
		var in []WhereRow
		nl, nc := 0, 0
		for _, k := range c.in {
			r := WhereRow{LogoPath: "/x.jpg"}
			if k == 'L' {
				nl++
				r.Name, r.Offers = fmt.Sprintf("L%d", nl), []string{"Abbonamento", "Noleggio", "Acquisto"}
			} else {
				nc++
				r.Name, r.Offers = fmt.Sprintf("C%d", nc), []string{"Noleggio", "Acquisto"}[:1+nc%2]
			}
			in = append(in, r)
		}
		before := fmt.Sprint(in)
		got := LayOutWhere(in)
		if fmt.Sprint(in) != before {
			t.Errorf("%s: the list given changed", c.in)
		}
		if len(got) != len(in) {
			t.Fatalf("%s: %d services, want %d", c.in, len(got), len(in))
		}
		var b strings.Builder
		for i, r := range got {
			switch {
			case r.First && i > 0:
				b.WriteString("] ")
				fallthrough
			case r.First:
				fmt.Fprintf(&b, "%d[%s", r.Cols, r.Name)
			default:
				if r.Cols != got[i-1].Cols {
					t.Errorf("%s: %s has %d columns, the service before it in its row %d", c.in, r.Name, r.Cols, got[i-1].Cols)
				}
				b.WriteString(" " + r.Name)
			}
			if r.LogoPath != "/x.jpg" || len(r.Offers) == 0 {
				t.Errorf("%s: %s lost its logo or its offers", c.in, r.Name)
			}
		}
		if len(got) > 0 {
			b.WriteString("]")
		}
		if b.String() != c.want {
			t.Errorf("%s:\n got  %s\n want %s", c.in, b.String(), c.want)
		}
	}
}
