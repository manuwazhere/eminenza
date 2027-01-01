package web

import (
	"cmp"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/view"
)

// groupReleaseRows puts the copies of the same release (view.SameCopy, from
// the saved search: a row built from a grab is never a copy) in one row,
// the first one in the order of the page leading it (message 470): the
// indexers of all of them, the most seeders and leechers (one swarm seen
// from more trackers: never the sum), the note «N copie» and every copy,
// the first one too, in Copies, the most seeders first. The copies are told
// by name and size, or by the info hash whatever the name (message 500).
// Its buttons are the ones of the first copy;
// when that one was never sent and another copy was, CopyTaken says which.
// A row that already leads the copies of its grab (leadCopies) brings them
// into the group, not itself twice.
func groupReleaseRows(rows []releaseRow) []releaseRow {
	groups := view.GroupCopies(len(rows), func(i int) string { return rows[i].Title }, func(i int) int64 {
		if rows[i].FromGrab {
			return 0
		}
		return rows[i].bytes
	}, func(i int) string { return rows[i].hash })
	groups = followGrabs(rows, groups)
	out := make([]releaseRow, 0, len(groups))
	for _, g := range groups {
		lead := rows[g[0]]
		if len(g) > 1 {
			var copies []releaseRow
			for _, i := range g {
				if c := rows[i]; len(c.ofGrab) > 0 {
					copies = append(copies, c.ofGrab...)
				} else {
					copies = append(copies, c)
				}
			}
			lead.Copies = nil
			// In the detail the copies go by seeders (message 500); the
			// order of the list stays the one of the choice.
			slices.SortStableFunc(copies, func(a, b releaseRow) int { return cmp.Compare(b.Seeders, a.Seeders) })
			lead = withCopies(lead, copies)
			for _, c := range copies {
				if lead.Taken == "" && lead.CopyTaken == "" && c.Taken != "" {
					lead.CopyTaken = c.Taken + " (la copia di " + c.Indexers + ")"
				}
			}
			maybeSame(lead.Copies)
		}
		out = append(out, lead)
	}
	return out
}

// followGrabs joins to the group of a grab that has its torrent in the
// search (leadCopies) the groups that are copies by name and size of one of
// its releases (message 502): a copy with another name found to be that
// torrent brings its namesakes along, each with its own note and button. A
// group with the row of another grab stays where it is.
func followGrabs(rows []releaseRow, groups [][]int) [][]int {
	ofGrab := func(i int) bool { return rows[i].FromGrab || len(rows[i].ofGrab) > 0 }
	named := func(r releaseRow) search.Named { return search.NewNamed(r.Title, r.bytes) }
	if !slices.ContainsFunc(rows, func(r releaseRow) bool { return len(r.ofGrab) > 0 }) {
		return groups
	}
	firsts := make([]search.Named, len(groups))
	for n, g := range groups {
		firsts[n] = named(rows[g[0]])
	}
	for n, g := range groups {
		var names []search.Named
		for _, i := range g {
			for _, c := range rows[i].ofGrab {
				names = append(names, named(c))
			}
		}
		for m, o := range groups {
			if m != n && len(o) > 0 && !slices.ContainsFunc(o, ofGrab) && slices.ContainsFunc(names, func(a search.Named) bool { return a.Same(firsts[m]) }) {
				groups[n] = append(groups[n], o...)
				groups[m] = nil
			}
		}
	}
	return slices.DeleteFunc(groups, func(g []int) bool { return len(g) == 0 })
}

// maybeSame notes on each copy with no info hash, never sent nor discarded,
// the copies of its group that were (message 490): «forse lo stesso torrent
// di <indexers> (già inviata: …)» or «(scartata: …)». The group is the one
// of the copies (view.GroupCopies: name and size), so it is only a note.
func maybeSame(copies []releaseRow) {
	var sent, gone []string
	var sentAs, goneWhy string
	for _, c := range copies {
		switch {
		case c.rawIndexers == "":
		case c.Taken != "":
			sent = append(sent, c.rawIndexers)
			sentAs = cmp.Or(sentAs, c.Taken)
		case c.discardWhy != "":
			gone = append(gone, c.rawIndexers)
			goneWhy = cmp.Or(goneWhy, c.discardWhy)
		}
	}
	note := ""
	switch {
	case len(sent) > 0:
		note = "forse lo stesso torrent di " + view.IndexerList(strings.Join(sent, ",")) + " (già inviata: " + sentAs + ")"
	case len(gone) > 0:
		note = "forse lo stesso torrent di " + view.IndexerList(strings.Join(gone, ",")) + " (scartata: " + goneWhy + ")"
	default:
		return
	}
	for i := range copies {
		if c := copies[i]; c.hash == "" && c.Taken == "" && c.discardWhy == "" {
			copies[i].Maybe = note
		}
	}
}

// withCopies is lead with copies in Copies (two or more): the indexers of
// all of them, the most seeders and leechers, and the note.
func withCopies(lead releaseRow, copies []releaseRow) releaseRow {
	var names, hashes []string
	for _, c := range copies {
		names = append(names, c.rawIndexers)
		hashes = append(hashes, c.hash)
		lead.Seeders, lead.NoSeeders = max(lead.Seeders, c.Seeders), lead.NoSeeders && c.NoSeeders
		lead.Leechers = maxCount(lead.Leechers, c.Leechers)
	}
	lead.Copies = copies
	lead.Indexers = view.IndexerList(strings.Join(names, ","))
	lead.CopiesNote = view.CopiesNote(len(copies), view.CopyTorrents(hashes))
	return lead
}

// SeedersText is the seeders as the page says them: "—" when the indexer
// has them and they could not be read.
func (r releaseRow) SeedersText() string { return seedersText(r.Seeders, r.NoSeeders) }

func seedersText(n int, unknown bool) string {
	if unknown {
		return "—"
	}
	return strconv.Itoa(n)
}

// foundSize is the size of a release found by a search.
func foundSize(n int64) string {
	if n <= 0 {
		return "dimensione sconosciuta"
	}
	return requests.SizeText(n)
}

// countOr is the count n, or none when the indexer did not give it.
func countOr(n *int, none int) int {
	if n == nil {
		return none
	}
	return *n
}

// maxCount is the larger of two counts an indexer may not give (nil).
func maxCount(a, b *int) *int {
	if a == nil || b != nil && *b > *a {
		return b
	}
	return a
}

// leadCopies is the row of a grab, lead, with the rows of the search that are
// its torrent (take: the same release ID or info hash, never the name;
// message 483): the copies of what is already there, so none of them offers
// «Usa questa» (Same). A row built from the grab shows their indexers, the
// most seeders and leechers and, for one copy, its page on the indexer;
// with two or more they are in Copies, as a group of groupReleaseRows; its
// points, quality, codec and limit are the ones of the first copy. A
// row of the search with no other copy is lead itself, unchanged.
func leadCopies(lead releaseRow, copies []releaseRow) releaseRow {
	if lead.FromGrab && len(copies) > 0 {
		lead.Found = true
		lead.Seeders, lead.NoSeeders, lead.Leechers = 0, true, nil
		// The same torrent: points, quality, codec and the limit are the
		// ones the search gave its first copy (message 488).
		c := copies[0]
		lead.Score, lead.Scored, lead.Quality, lead.Codec, lead.OverLimit = c.Score, c.Scored, c.Quality, c.Codec, c.OverLimit
	}
	if len(copies) == 1 {
		if lead.FromGrab {
			c := copies[0]
			c.Same = true
			lead.ofGrab = []releaseRow{c}
			lead.Indexers, lead.Seeders, lead.NoSeeders, lead.Leechers, lead.Details = c.Indexers, c.Seeders, c.NoSeeders, c.Leechers, c.Details
		}
		return lead
	}
	if len(copies) == 0 {
		return lead
	}
	for i := range copies {
		copies[i].Same = true
	}
	lead.ofGrab = copies
	return withCopies(lead, copies)
}

// The sorts of «Release trovate» (message 470): key, label, and whether the
// first click goes from the largest. With no sort in the address the list
// is in the order of the choice of the search.
type relSort struct {
	Key, Label string
	Desc       bool
}

var releaseSorts = []relSort{
	{"nome", "Release", false},
	{"indexer", "indexer", false},
	{"qualita", "Qualità", true},
	{"dimensione", "Dimensione", true},
	{"seeder", "Seeder", true},
	{"leecher", "Leecher", true},
	{"punti", "Punti", true},
	{"esito", "Esito", false},
}

// relSortOf is the sort the address asks for: "" (the order of the choice)
// for none or one not known; the direction of its first click when verso
// is not su or giu.
func relSortOf(q url.Values) (key string, desc bool) {
	i := slices.IndexFunc(releaseSorts, func(s relSort) bool { return s.Key == q.Get("ordina") })
	if i < 0 {
		return "", false
	}
	key, desc = releaseSorts[i].Key, releaseSorts[i].Desc
	switch q.Get("verso") {
	case "su":
		desc = false
	case "giu":
		desc = true
	}
	return key, desc
}

// relSortQuery is the part of an address that keeps a sort ("" for none).
func relSortQuery(key string, desc bool) string {
	if key == "" {
		return ""
	}
	return "&ordina=" + key + "&verso=" + map[bool]string{true: "giu", false: "su"}[desc]
}

// releaseOrders are the entries of «Ordina per», the menu of a phone (message
// 597): the order of the choice, then the sorts with the headings' own address,
// which for the current one turns the direction round.
func releaseOrders(heads map[string]sortHead, key string) []sortHead {
	out := []sortHead{{Label: "Ordine di scelta", Current: key == ""}}
	for _, s := range releaseSorts {
		h := heads[s.Key]
		switch s.Key {
		case "nome":
			h.Label = "Nome"
		case "indexer":
			h.Label = "Indexer"
		}
		out = append(out, h)
	}
	return out
}

var resolution = regexp.MustCompile(`(\d{3,4})p`)

// qualityRank is the resolution in a quality («WEBDL-2160p»): 0 when none.
func qualityRank(q string) int {
	if m := resolution.FindStringSubmatch(q); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// toneRank orders the outcomes: accepted first, then the doubtful, the
// refused, and the rows of a grab last.
func toneRank(r releaseRow) int {
	switch r.Tone {
	case view.ToneOK:
		return 0
	case view.ToneMaybe:
		return 1
	case view.ToneNo:
		return 2
	}
	return 3
}

// sortReleaseRows sorts the rows (the groups) by a key, the ones alike in
// the order of the choice they had.
func sortReleaseRows(rows []releaseRow, key string, desc bool) {
	if key == "" {
		return
	}
	slices.SortStableFunc(rows, func(a, b releaseRow) int {
		var c int
		switch key {
		case "nome":
			c = strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		case "indexer":
			c = strings.Compare(strings.ToLower(a.Indexers), strings.ToLower(b.Indexers))
		case "qualita":
			c = cmp.Or(cmp.Compare(qualityRank(a.Quality), qualityRank(b.Quality)), strings.Compare(a.Quality, b.Quality))
		case "dimensione":
			c = cmp.Compare(a.bytes, b.bytes)
		case "seeder":
			c = cmp.Compare(a.Seeders, b.Seeders)
		case "leecher":
			c = cmp.Compare(countOr(a.Leechers, -1), countOr(b.Leechers, -1))
		case "punti":
			c = cmp.Compare(a.Score, b.Score)
		case "esito":
			c = cmp.Or(cmp.Compare(toneRank(a), toneRank(b)), strings.Compare(a.Label, b.Label))
		}
		if desc {
			c = -c
		}
		return c
	})
}

// releaseHeads are the headings of «Release trovate» with the address of
// their sort: a second click turns the direction round.
func releaseHeads(base, key string, desc bool) map[string]sortHead {
	out := map[string]sortHead{}
	for _, s := range releaseSorts {
		h := sortHead{Key: s.Key, Label: s.Label, Desc: s.Desc, AriaSort: "none"}
		d := s.Desc
		if s.Key == key {
			h.Current, h.Desc = true, desc
			h.AriaSort = map[bool]string{true: "descending", false: "ascending"}[desc]
			d = !desc
		}
		h.Href = base + relSortQuery(s.Key, d)
		out[s.Key] = h
	}
	return out
}
