package integrated

import (
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

func defWithLinks(id string, links ...string) []byte {
	y := "id: " + id + "\nname: " + id + "\nlinks:\n"
	for _, l := range links {
		y += "  - " + l + "\n"
	}
	return []byte(y + "legacylinks:\n  - https://vecchio-" + id + ".example/\n")
}

// The indexers whose domains a torrent names, by host: the links, the
// legacy links and the domain of the row; every one that matches, in the
// order of the table (message 485, A).
func TestOriginsByHost(t *testing.T) {
	ixs := []store.Indexer{
		{Name: "Isola", DefYAML: defWithLinks("isola", "https://isola.example/", "https://isola2.example/")},
		{Name: "Altro", DefYAML: defWithLinks("altro", "https://altro.example/")},
		{Name: "Dominio", DefYAML: defWithLinks("dominio", "https://primo.example/"), BaseURL: "https://www.scelto.example:8443/"},
		{Name: "Doppio", DefYAML: defWithLinks("doppio", "https://isola2.example/")},
	}
	for _, c := range []struct {
		hosts []string
		want  []string
	}{
		{[]string{"isola.example"}, []string{"Isola"}},
		{[]string{"isola2.example"}, []string{"Isola", "Doppio"}},
		{[]string{"vecchio-altro.example"}, []string{"Altro"}},
		{[]string{"scelto.example"}, []string{"Dominio"}},
		{[]string{"tracker.isola.example"}, nil},
		{nil, nil},
	} {
		if got := Origins(ixs, c.hosts); !slices.Equal(got, c.want) {
			t.Errorf("Origins(%q) = %q, want %q", c.hosts, got, c.want)
		}
	}
}
