package requests

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An import of a season whose torrent has episodes of seasons the request
// does not have stops before anything is placed (message 416, K4a): by the
// automatic matching of a pack in absolute numbering (MatchPending does not
// apply it) or by the SxxEyy names of its files. «Risolvi…» then takes the
// whole pack («Prendi la serie completa») or only the season asked
// («Riprova l'import» / «Importa solo la stagione N»).

// outsideSeasonsMark is the fixed part of the note of such a stop; the
// grabs in that state are recognized by it, never by the whole sentence.
const outsideSeasonsMark = "apri «Risolvi…» per prenderle o per importare solo"

// onlyAskedNote is the note of an import put back in the queue by
// «Risolvi…» to take only the seasons of the request: the check of the
// seasons outside is not made again.
const onlyAskedNote = "import da riprovare, solo le stagioni della richiesta"

// OutsideSeasons reports whether note is the one of an import stopped for
// the seasons outside the request.
func OutsideSeasons(note string) bool { return strings.Contains(note, outsideSeasonsMark) }

// errOutside is the stop of an import for the seasons outside the request.
type errOutside struct {
	season  int
	outside []int
}

func (e *errOutside) Error() string {
	return fmt.Sprintf("il torrent ha anche %s, che non %s nella richiesta: %s la stagione %d",
		seasonsLabel(e.outside), plural(len(e.outside), "è", "sono"), outsideSeasonsMark, e.season)
}

// outsideNote is the note of a grab whose matching was not applied for the
// seasons outside the request.
func outsideNote(season int, outside []int) string {
	return "import non riuscito: " + (&errOutside{season, outside}).Error()
}

func seasonsLabel(ns []int) string {
	if len(ns) == 1 {
		return fmt.Sprintf("la stagione %d", ns[0])
	}
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = fmt.Sprint(n)
	}
	return "le stagioni " + strings.Join(parts[:len(parts)-1], ", ") + " e " + parts[len(parts)-1]
}

// outsideOf returns the seasons of have that the request has not, sorted.
func outsideOf(have []int, items []store.Item) []int {
	var out []int
	for _, n := range have {
		if n > 0 && !slices.Contains(out, n) && !slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == n }) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// namedOutside returns the seasons, other than season, that the SxxEyy names
// of the videos have and the request has not. The extras count for nothing, as
// in the import (library.WithoutExtras): a preview of the next season is not
// that season (finding 1.11 of review 571).
func namedOutside(files []library.File, season int, items []store.Item) []int {
	var have []int
	for _, v := range library.WithoutExtras(library.Videos(files)) {
		if info := release.Parse(filepath.Base(v.Path)); info.TV && info.Season > 0 && info.Season != season && len(info.Episodes) > 0 {
			have = append(have, info.Season)
		}
	}
	return outsideOf(have, items)
}

// checkOutside stops the import of the season grab g when the names of its
// files have seasons outside the request, unless «Risolvi…» asked for the
// seasons of the request only.
func (s *Service) checkOutside(ctx context.Context, g store.Grab, files []library.File) error {
	if g.Season <= 0 || g.Episode != 0 || g.Note == onlyAskedNote {
		return nil
	}
	items, err := s.Store.Items(ctx, g.RequestID)
	if err != nil {
		return err
	}
	if out := namedOutside(files, g.Season, items); len(out) > 0 {
		return &errOutside{g.Season, out}
	}
	return nil
}

// isOutside reports whether err is the stop for the seasons outside.
func isOutside(err error) bool {
	var e *errOutside
	return errors.As(err, &e)
}
