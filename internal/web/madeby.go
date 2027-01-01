package web

import (
	"fmt"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// by is who made a title, in the row of its facts: «Regia: …» for a film,
// «Ideata da: …» for a show.
type by struct {
	Label string
	Names []tmdb.Name // the first ones, each linked to their page
	More  string      // " e altri 3", " e un altro"
}

// namesShown is how many people the row says by name.
const namesShown = 2

func madeBy(kind tmdb.Kind, directors, creators []tmdb.Name) *by {
	b := by{Label: "Regia", Names: directors}
	if kind == tmdb.KindShow {
		b = by{Label: "Ideata da", Names: creators}
	}
	switch more := len(b.Names) - namesShown; {
	case len(b.Names) == 0:
		return nil
	case more == 1:
		b.More = " e un altro"
	case more > 1:
		b.More = fmt.Sprintf(" e altri %d", more)
	}
	b.Names = b.Names[:min(len(b.Names), namesShown)]
	return &b
}

// Before is what stands before the name i.
func (b *by) Before(i int) string {
	switch {
	case i == 0:
		return ""
	case i == len(b.Names)-1 && b.More == "":
		return " e "
	}
	return ", "
}
