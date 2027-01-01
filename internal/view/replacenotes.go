package view

import (
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// UpgradePartialText is what the page of the item says of a grab of the
// automatic replacement (D48) that gave only some of its episodes (partial):
// the rounds do not close it, and the item does not start again by itself.
const UpgradePartialText = "Sostituzione automatica ferma: ha dato solo una parte degli episodi e la voce non riparte da sola. Decidi tu cosa fare."

// UpgradePartialNote is UpgradePartialText for the grab of the automatic
// replacement that stopped partial (requests.UpgradeStopped), and "" for any
// other grab.
func UpgradePartialNote(g store.Grab) string {
	if requests.UpgradeStopped(g) {
		return UpgradePartialText
	}
	return ""
}

// ReplacementNotes are the notes of the grabs of a request that tell a
// replacement of an imported grab waits or did not happen (D36), «title:
// note», in the order of the grabs. Any other note of a grab is left out: the
// panel shows these only.
func ReplacementNotes(grabs []store.Grab) []string {
	var out []string
	for _, g := range grabs {
		if requests.IsReplacementNote(g.Note) {
			out = append(out, g.Title+": "+requests.NoteText(g.Note))
		}
		if n := UpgradePartialNote(g); n != "" {
			out = append(out, g.Title+": "+n)
		}
	}
	return out
}
