package view

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// MaxFunc is the maximum resolution of the settings now, for a movie or a show.
type MaxFunc = func(ctx context.Context, tv bool) (int, error)

// ChoiceOption is an entry of the menu «Scelta» of a title (message 684).
type ChoiceOption struct {
	Value  string // of the field: config.ChoiceAuto, config.ChoiceManual
	Label  string
	Note   string // the line under the menu
	Ask    string // what the button that requests the title says with it
	Chosen bool
}

// ChoiceOptions is that menu: byHand is who chooses now, requested whether the
// title has its request, so that the choice is saved at once.
func ChoiceOptions(byHand, requested bool) []ChoiceOption {
	auto, hand := "", "Eminenza cerca e ti mostra le release trovate: non scarica niente finché non ne scegli una."
	if requested {
		auto = "Sceglie Eminenza: quello che era da scegliere lo prende al prossimo giro di ricerche."
		hand = "Scegli tu: niente si ferma e niente si toglie. Da ora Eminenza cerca e non scarica finché non scegli."
	}
	return []ChoiceOption{
		{config.ChoiceAuto, "Scelta: automatica", auto, RequestLabel(false), !byHand},
		{config.ChoiceManual, "Scelta: la faccio io", hand, RequestLabel(true), byHand},
	}
}

// AskButton is the button that requests a title and the choice its label comes
// from, which the form sends along: the page keeps what it promises.
type AskButton struct{ Label, Value string }

// AskButtonOf is that button for who chooses the releases.
func AskButtonOf(byHand bool) AskButton {
	if byHand {
		return AskButton{RequestLabel(true), config.ChoiceManual}
	}
	return AskButton{RequestLabel(false), config.ChoiceAuto}
}

// RequestLabel is the button that makes a request.
func RequestLabel(byHand bool) string {
	if byHand {
		return "Cerca e scegli"
	}
	return "Richiedi"
}

// ChoiceText says how much there is to choose from: «14 release trovate, 6 adatte».
func ChoiceText(c requests.Choice) string {
	return fmt.Sprintf("%d %s, %d %s", c.Found, Plural(c.Found, "release trovata", "release trovate"), c.Fit, Plural(c.Fit, "adatta", "adatte"))
}

// ToChoose is what there is to choose for a title, a season or an episode, and
// the item whose list «Scegli…» opens: the first one.
type ToChoose struct {
	Text            string
	Season, Episode int
}

// ToChooseOf puts together the items to choose; nil when there is none.
func ToChooseOf(items map[requests.ItemKey]requests.Choice) *ToChoose {
	if len(items) == 0 {
		return nil
	}
	first := chooseKeys(items)[0]
	t := &ToChoose{Text: ChoiceText(requests.ToChooseTotal(items)), Season: first.Season, Episode: first.Episode}
	if len(items) > 1 {
		t.Text = fmt.Sprintf("%d voci: %s", len(items), t.Text)
	}
	return t
}

func chooseKeys(items map[requests.ItemKey]requests.Choice) []requests.ItemKey {
	return slices.SortedFunc(maps.Keys(items), func(a, b requests.ItemKey) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode))
	})
}

// ToChooseOfSeason is the same for a season: its pack, or else its episodes.
func ToChooseOfSeason(items map[requests.ItemKey]requests.Choice, season int) *ToChoose {
	if c, ok := items[requests.ItemKey{Season: season}]; ok {
		return &ToChoose{Text: ChoiceText(c), Season: season}
	}
	eps := maps.Clone(items)
	maps.DeleteFunc(eps, func(k requests.ItemKey, _ requests.Choice) bool { return k.Season != season })
	t := ToChooseOf(eps)
	if t != nil && len(eps) > 1 {
		t.Text = fmt.Sprintf("%d puntate da scegliere", len(eps))
	}
	return t
}

// StoppedByHand is the download that stopped of a title by hand, which stays as
// it is until the person chooses another release: what to say and the item whose
// list to open; nil when there is none.
func StoppedByHand(r store.Request, grabs []store.Grab) *ToChoose {
	if !r.ByHand {
		return nil
	}
	for _, g := range grabs {
		switch g.State {
		case store.GrabStalled:
			return &ToChoose{"Il download si è bloccato: resta dov'è, e puoi scegliere un'altra release.", g.Season, g.Episode}
		case store.GrabMissing:
			return &ToChoose{"Il torrent non è più fra i download: puoi scegliere di nuovo una release, anche la stessa.", g.Season, g.Episode}
		}
	}
	return nil
}
