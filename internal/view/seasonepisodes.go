package view

import (
	"fmt"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// SpecialsNumber is the number TMDB gives to the specials of a show
// («Speciali»). They are always episodes one by one, never a season asked
// for as a whole.
const SpecialsNumber = 0

// SeasonName is how a season is called on its row: «Speciali» for season 0,
// else «Stagione N».
func SeasonName(number int) string {
	if number == SpecialsNumber {
		return "Speciali"
	}
	return fmt.Sprintf("Stagione %d", number)
}

// Summary is the line of a season that opens into its episodes: «Speciali —
// 80 (3 in libreria)».
func (r SeasonRow) Summary() string {
	return fmt.Sprintf("%s — %d (%d in libreria)", SeasonName(r.Number), r.Total, r.Library)
}

// EpisodeLine is an episode in the list a season opens into.
type EpisodeLine struct {
	Number int    // 5
	Code   string // S00E05
	Name   string // from TMDB; empty when it is not known
	Air    string // dd/mm/yyyy, empty when unknown
	State  string // in Italian
	Key    string // the kind of the state, for its colour: library, download, manual, wait
	// Text is the text the episode is searched by name with (the title of the
	// show and the name of the episode); empty when it has no name. Set by
	// the page, which knows the show.
	Text string
	// ToChoose: the person has to choose its release (message 684).
	ToChoose *ToChoose
}

// The states of an episode in the list of a season.
const (
	EpisodeInLibrary  = "in libreria"
	EpisodeInDownload = "in download"
	EpisodeByHand     = "da cercare a mano"
	EpisodeNotAired   = "non ancora uscito"
	EpisodeToChoose   = toChooseLabel
)

// SeasonEpisodes lists the episodes saved for a season, in the order they are saved (by number), with
// their state: in the library if an import holds the episode, in download
// if a torrent on its way holds it (as SeasonRows counts them), not aired
// yet if its date is after now, else to search by hand (an episode of the
// specials is not searched by itself). names are the titles TMDB gives, by
// episode number.
func SeasonEpisodes(number int, eps []store.Episode, names map[int]string, imports []store.Import, grabs []store.Grab, now time.Time) []EpisodeLine {
	facts := seasonFacts(eps, nil, imports, grabs)[number]
	var out []EpisodeLine
	for _, e := range eps {
		if e.Season != number {
			continue
		}
		l := EpisodeLine{Number: e.Episode, Code: fmt.Sprintf("S%02dE%02d", number, e.Episode), Name: names[e.Episode]}
		if !e.AirDate.IsZero() {
			l.Air = e.AirDate.Format("02/01/2006")
		}
		switch {
		case facts != nil && facts.library[e.Episode]:
			l.State, l.Key = EpisodeInLibrary, "library"
		case facts != nil && facts.download[e.Episode]:
			l.State, l.Key = EpisodeInDownload, "download"
		case !e.AirDate.IsZero() && e.AirDate.After(now):
			l.State, l.Key = EpisodeNotAired, "wait"
		default:
			l.State, l.Key = EpisodeByHand, "manual"
		}
		out = append(out, l)
	}
	return out
}

// MarkEpisodesToChoose puts in the lines of a season the episodes whose release
// the person has to choose (message 684).
func MarkEpisodesToChoose(lines []EpisodeLine, season int, items map[requests.ItemKey]requests.Choice) {
	for i := range lines {
		if c, ok := items[requests.ItemKey{Season: season, Episode: lines[i].Number}]; ok {
			lines[i].ToChoose = &ToChoose{ChoiceText(c), season, lines[i].Number}
			lines[i].State, lines[i].Key = EpisodeToChoose, "choose"
		}
	}
}
