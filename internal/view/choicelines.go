package view

import (
	"fmt"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// ToChooseLines say what there is to choose from, item by item, for a title
// whose releases the person chooses (message 684): what `request search` ends
// with, since it sent nothing.
func ToChooseLines(kind string, items map[requests.ItemKey]requests.Choice) []string {
	if len(items) == 0 {
		return []string{"Scelta a mano: nessuna release adatta da scegliere, non è stato inviato niente. L'elenco, con i motivi, è nella pagina del titolo."}
	}
	var out []string
	for _, k := range chooseKeys(items) {
		out = append(out, fmt.Sprintf("%s, scelta a mano: %s: scegli dalla pagina del titolo.", ItemName(k.Season, k.Episode, kind), ChoiceText(items[k])))
	}
	return out
}

// toChooseLabel is the state of an item with a release to choose.
const toChooseLabel = "da scegliere"

// OutcomeLabel is the state of an item after a search: «da scegliere» when the
// person has something to choose from.
func OutcomeLabel(o requests.Outcome) string {
	if o.ToChoose > 0 {
		return toChooseLabel
	}
	return StateLabel(o.State)
}
