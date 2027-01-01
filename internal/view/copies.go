package view

import (
	"strconv"
	"strings"

	"github.com/manuwazhere/eminenza/internal/search"
)

// Copies of the same release (message 470): the pages «Release trovate» and
// «Cerca torrent» show them as one row, only in the view. The choice, the
// discards and what is saved do not change. The criterion is the one of
// search, which the monitor uses for the twins of a blocked download.

// GroupCopies is search.GroupCopies: hash gives the info hash of a release,
// "" when it is not known.
func GroupCopies(n int, title func(i int) string, size func(i int) int64, hash func(i int) string) [][]int {
	return search.GroupCopies(n, title, size, hash)
}

// CopyTorrents counts the different info hashes among the copies of a group:
// a copy without one may be any of them, and is not counted.
func CopyTorrents(hashes []string) int {
	seen := map[string]bool{}
	for _, h := range hashes {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			seen[h] = true
		}
	}
	return len(seen)
}

// CopiesNote is the note of a group of n copies with torrents different info
// hashes: «3 copie», or «2 copie, 2 torrent diversi» when the hashes say they
// are not one torrent. "" for a release alone.
func CopiesNote(n, torrents int) string {
	if n < 2 {
		return ""
	}
	s := strconv.Itoa(n) + " copie"
	if torrents > 1 {
		s += ", " + strconv.Itoa(torrents) + " torrent diversi"
	}
	return s
}
