package view

import (
	"fmt"

	"github.com/manuwazhere/eminenza/internal/scoring"
)

// QualityChoice is an entry of the menu «Qualità» of a title (message 654).
type QualityChoice struct {
	Value  string // of the field
	Label  string
	Note   string // the line under the menu
	Chosen bool
}

// QualityChoices is that menu: quality is the one of the title, most the
// maximum of the settings now (0: not known), requested whether it has its
// request, so that the choice is saved at once.
func QualityChoices(quality, most int, show, requested bool) []QualityChoice {
	auto, of, later := "Qualità: automatica", "Per questo film: ", ""
	if most > 0 {
		auto += fmt.Sprintf(" (%dp)", most)
	}
	if show {
		of = "Per questa serie: "
	}
	if requested {
		later = " Vale dalle prossime ricerche."
	}
	return []QualityChoice{
		{"auto", auto, "Come nelle Impostazioni.", quality == scoring.QualityAuto},
		{"1080p", "Qualità: 1080p", of + "mai più del 1080p, qualunque cosa dicano le Impostazioni." + later, quality == scoring.Quality1080},
		{"2160p", "Qualità: 2160p anche se pesante", of + "2160p quando c'è, anche se supera il limite di peso." + later, quality == scoring.Quality2160},
	}
}
