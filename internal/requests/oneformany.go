package requests

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// One file does not take the place of many by itself (message 546, 2). A name
// read badly makes one file stand for a season: "S01E03 - 24.mkv", whose title
// is a number, reads as the episodes 3 to 24, and the swap would take away the
// files of all of them. The names are not chased one by one: the rule is here,
// and swapWith, where every swap passes, applies it to all that nobody chose.

// manyEpisodes is from how many episodes a file is looked at: a double in the
// place of two single episodes is common, and taken.
const manyEpisodes = 3

// errManyForOne is what an errOneForMany is, for errors.Is.
var errManyForOne = errors.New("one file in the place of many of the library")

// errOneForMany: a new file that says manyEpisodes or more would take the
// place, by itself, of more than one file of the library.
type errOneForMany struct {
	file  string
	eps   []int
	files int // of the library
}

func (e *errOneForMany) Error() string {
	return fmt.Sprintf("un file solo (%s) al posto di %d della libreria: per il suo nome ha %s", e.file, e.files, episodesLabel(e.eps))
}

func (e *errOneForMany) Is(target error) bool { return target == errManyForOne }

// oneForMany finds a video of items that says manyEpisodes or more and has them
// in common with more than one video of gone, the rows of the library that go
// when items come; nil when there is none. The subtitles do not count.
func oneForMany(items []library.Item, gone []store.Import) error {
	for _, it := range items {
		if it.Subtitle || len(it.Episodes) < manyEpisodes {
			continue
		}
		var dests []string
		for _, im := range gone {
			if im.Season == it.Season && !library.IsSubtitle(im.Dest) && !slices.Contains(dests, im.Dest) &&
				slices.ContainsFunc(ImportedEpisodes(im), func(e int) bool { return slices.Contains(it.Episodes, e) }) {
				dests = append(dests, im.Dest)
			}
		}
		if len(dests) > 1 {
			return &errOneForMany{file: filepath.Base(it.Source), eps: it.Episodes, files: len(dests)}
		}
	}
	return nil
}

// rowsOfAll are the imports rows of the grabs.
func rowsOfAll(grabs []store.Grab, imports []store.Import) []store.Import {
	var out []store.Import
	for _, g := range grabs {
		out = append(out, rowsOf(g, imports)...)
	}
	return out
}
