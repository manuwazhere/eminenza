package view

import (
	"strings"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// IndexerNames says in Italian where a release was found, from the names of
// its indexers (indexer.Release.Indexers, or the comma separated list saved
// in found_releases): an indexer found both through Prowlarr and by the
// embedded engine is named once, «LagoTorrents · Prowlarr e integrato»; one
// found only through Prowlarr is «LagoTorrents», only by the engine
// «LagoTorrents · integrato» (message 466). Different indexers stay apart,
// in the order they first appear, separated by commas, without repetitions.
func IndexerNames(names []string) string { return strings.Join(IndexerGroups(names), ", ") }

// IndexerGroups is IndexerNames before the join: one name for each
// indexer, the first one the indexer of the first name.
func IndexerGroups(names []string) []string {
	type seen struct{ prowlarr, embedded bool }
	var order []string
	by := map[string]*seen{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		base, emb := strings.CutSuffix(n, indexer.EmbeddedSuffix)
		s := by[base]
		if s == nil {
			s = &seen{}
			by[base] = s
			order = append(order, base)
		}
		if emb {
			s.embedded = true
		} else {
			s.prowlarr = true
		}
	}
	out := make([]string, len(order))
	for i, base := range order {
		switch s := by[base]; {
		case s.prowlarr && s.embedded:
			out[i] = base + " · Prowlarr e integrato"
		case s.embedded:
			out[i] = base + indexer.EmbeddedSuffix
		default:
			out[i] = base
		}
	}
	return out
}

// IndexerList is IndexerNames of a comma separated list (found_releases).
func IndexerList(list string) string { return IndexerNames(strings.Split(list, ",")) }
