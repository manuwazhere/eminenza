package view

import "testing"

// Message 466: the names of the indexers of a merged release, as
// «Release trovate» and «Cerca torrent» show them. The lists are in
// the form of found_releases.indexers.
func TestIndexerNames(t *testing.T) {
	for _, c := range []struct{ list, want string }{
		{"LagoTorrents,LagoTorrents · integrato", "LagoTorrents · Prowlarr e integrato"},
		{"Alfa,Alfa · integrato", "Alfa · Prowlarr e integrato"},
		{"Il Corallo Blu,Il Corallo Blu · integrato", "Il Corallo Blu · Prowlarr e integrato"},
		{"LagoTorrents", "LagoTorrents"},
		{"LagoTorrents · integrato", "LagoTorrents · integrato"},
		{"The Pirate Bay,Il Corallo Blu,The Pirate Bay · integrato,Il Corallo Blu · integrato", "The Pirate Bay · Prowlarr e integrato, Il Corallo Blu · Prowlarr e integrato"},
		{"MagnetoDue · integrato,Alfa", "MagnetoDue · integrato, Alfa"},
		{"Alfa,Alfa", "Alfa"},
		{"", ""},
	} {
		if got := IndexerList(c.list); got != c.want {
			t.Errorf("IndexerList(%q) = %q, want %q", c.list, got, c.want)
		}
	}
}
