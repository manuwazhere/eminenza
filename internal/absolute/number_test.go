package absolute

import (
	"fmt"
	"strings"
	"testing"
)

// The number alone is taken only when it is exactly what TMDB, or the title of
// the release, says (message 552, 4).
func TestByNumber(t *testing.T) {
	season := func(titles ...string) Order {
		o := Order{Name: "Stagioni"}
		for i, title := range titles {
			o.Entries = append(o.Entries, Entry{2, i + 1, []string{title}})
		}
		return o
	}
	files := func(first int, titles ...string) (out []File) {
		for i, title := range titles {
			out = append(out, File{fmt.Sprintf("%02d", first+i), first + i, title})
		}
		return out
	}
	real := season("Il pilota", "La fuga", "Il ritorno", "La resa", "Fine dei giochi")
	none := season("Episodio 1", "Episodio 2", "Episodio 3", "Episodio 4", "")
	for _, c := range []struct {
		name  string
		files []File
		o     Order
		said  Said
		want  string // the episodes, "" when it is not taken
		part  bool
	}{
		{"the whole season", files(1, "", "", "", "", ""), real, Said{}, "1 2 3 4 5", false},
		{"with the season before", files(201, "", "", "", "", ""), real, Said{}, "1 2 3 4 5", false},
		{"with another season before", files(101, "", "", "", "", ""), real, Said{}, "", false},
		{"those that came out", files(1, "", "", ""), real, Said{Aired: 3}, "1 2 3", true},
		{"one less than those that came out", files(1, "", ""), real, Said{Aired: 3}, "", false},
		{"four, and nothing says it is a part", files(1, "", "", "", ""), real, Said{Aired: 5}, "", false},
		{"one more than the season", files(1, "", "", "", "", "", ""), real, Said{}, "", false},
		{"one more, and the first part", files(1, "", "", "", "", "", ""), real, Said{First: true}, "", false},
		{"the first part", files(1, "", ""), real, Said{Aired: 5, First: true}, "1 2", true},
		{"the first part, from 2", files(2, "", ""), real, Said{Aired: 5, First: true}, "", false},
		{"what the title says", files(3, "", ""), real, Said{Aired: 5, Episodes: []int{3, 4}}, "3 4", true},
		{"other numbers than the title says", files(1, "", ""), real, Said{Aired: 5, Episodes: []int{3, 4}}, "", false},
		{"a hole", append(files(1, "", "", ""), files(5, "", "")...), real, Said{}, "", false},
		{"a double", append(files(1, "", "", "", ""), files(4, "")...), real, Said{}, "", false},
		{"some titles, all right", files(1, "Il pilota", "", "Il ritorno", "", ""), real, Said{}, "1 2 3 4 5", false},
		{"the title of another", files(1, "", "", "", "Il ritorno", ""), real, Said{}, "", false},
		{"a title of none", files(1, "", "", "", "Tutta un'altra storia", ""), real, Said{}, "", false},
		{"two in one", files(1, "Il pilota & La fuga", "", "", "", ""), real, Said{}, "", false},
		{"TMDB has no titles", files(1, "Uno", "Due", "Tre", "Quattro", "Cinque"), none, Said{}, "1 2 3 4 5", false},
		{"TMDB has one, and it is of another", files(1, "Uno", "Il finale", "Tre", "Quattro", "Cinque"), season("Episodio 1", "Episodio 2", "Il finale", "", ""), Said{}, "", false},
	} {
		p, ok := ByNumber(c.files, c.o, c.said)
		var got []string
		for _, r := range p.Best.Rows {
			if r.Season != 2 || r.First != r.Last {
				t.Errorf("%s: %+v", c.name, r)
			}
			got = append(got, fmt.Sprint(r.First))
		}
		if g := strings.Join(got, " "); g != c.want || ok != (c.want != "") || p.Auto != ok || p.Part != c.part {
			t.Errorf("%s: %q, taken %v, automatic %v, part %v; want %q, part %v", c.name, g, ok, p.Auto, p.Part, c.want, c.part)
		}
	}
	two := real
	two.Entries = append(two.Entries, Entry{3, 1, []string{"Altrove"}})
	if _, ok := ByNumber(files(1, "", "", "", "", "", ""), two, Said{}); ok {
		t.Error("two seasons taken by number alone")
	}
}
