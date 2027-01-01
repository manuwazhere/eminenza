package integrated

import (
	"slices"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Origins are the names of the indexers of the table whose domains are
// among hosts (indexer.TorrentHosts, MagnetHosts): the links and the legacy
// links of the definition, and the domain chosen for the row (BaseURL).
// Hosts are compared as indexer.Host gives them (no port, no path, no
// «www.»), never the passkey. In the order of the table; none when no
// indexer matches.
func Origins(ixs []store.Indexer, hosts []string) []string {
	if len(hosts) == 0 {
		return nil
	}
	var out []string
	for _, ix := range ixs {
		if slices.Contains(out, ix.Name) {
			continue
		}
		for _, h := range indexerHosts(ix) {
			if slices.Contains(hosts, h) {
				out = append(out, ix.Name)
				break
			}
		}
	}
	return out
}

// indexerHosts are the hosts of the domains of ix.
func indexerHosts(ix store.Indexer) []string {
	links := []string{ix.BaseURL}
	if def, err := cardigann.Parse(ix.DefYAML); err == nil {
		links = append(links, def.Links...)
		links = append(links, def.LegacyLinks...)
	}
	var hosts []string
	for _, l := range links {
		if h := indexer.Host(l); h != "" && !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	return hosts
}
