package view

import (
	"errors"
	"fmt"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// CancelPlanText describes what cancelling a replacement (D55) will do: the
// download cancelled and its release, what happens to its torrent, and the
// downloads that come back. The ratio of the torrent is a live line, never
// part of what the confirmation stands for.
func CancelPlanText(plan requests.CancelPlan) PlanText {
	g := plan.Grab
	pt := PlanText{Heading: fmt.Sprintf("Annulla la sostituzione: richiesta %d, %s", plan.Request.ID, RequestTitle(plan.Request))}
	what := Section{Title: "Si annulla:", Bullets: true}
	if plan.Moved {
		what.Lines = append(what.Lines, fmt.Sprintf("«%s» non è più il download della voce: al suo posto c'è «%s», ed è questo che si annulla", plan.Chosen.Title, g.Title))
	}
	what.Lines = append(what.Lines, fmt.Sprintf("«%s» (%s): la release è scartata e non si sceglie più da sola", g.Title, requests.GrabStateText(g.State)))
	pt.Sections = append(pt.Sections, what)

	tor := Section{Title: "Il suo torrent:"}
	switch plan.Torrent {
	case requests.CancelTorrentNone:
		tor.Lines = append(tor.Lines, "non è più fra i download: niente da togliere")
	case requests.CancelTorrentForeign:
		tor.Lines = append(tor.Lines, "non è più nella nostra categoria: resta com'è")
	case requests.CancelTorrentShared:
		tor.Lines = append(tor.Lines, "resta: serve anche a un'altra richiesta")
	case requests.CancelTorrentRetire:
		tor.Lines = append(tor.Lines, "è completo e sotto il minimo di rapporto: resta a seminare fino al minimo, poi si toglie da solo con i file")
	case requests.CancelTorrentRemove:
		if plan.Files {
			tor.Lines = append(tor.Lines, "si toglie con i file ("+plan.ContentPath+")")
		} else {
			tor.Lines = append(tor.Lines, "si toglie; i file restano ("+plan.FilesWhy+")")
		}
	}
	if plan.Torrent == requests.CancelTorrentRemove || plan.Torrent == requests.CancelTorrentRetire {
		if t := requests.SeedText(plan.Seed, plan.Progress); t != "" {
			tor.Live = append(tor.Live, "ora: "+t)
		}
	}
	pt.Sections = append(pt.Sections, tor)

	back := Section{Title: "Torna quella di prima:", Bullets: true}
	for _, o := range plan.Olds {
		switch o.How {
		case requests.CancelOldImported:
			back.Lines = append(back.Lines, fmt.Sprintf("«%s»: è ancora in libreria e resta importata; il suo torrent non si tocca", o.Grab.Title))
		case requests.CancelOldInClient:
			line := fmt.Sprintf("«%s»: il suo torrent è ancora fra i download e si riprende, senza riscaricare", o.Grab.Title)
			if o.Paused {
				line += " (è fermo: riparte)"
			}
			back.Lines = append(back.Lines, line)
		case requests.CancelOldBack:
			back.Lines = append(back.Lines, fmt.Sprintf("«%s»: è già in libreria", o.Grab.Title))
		}
	}
	pt.Sections = append(pt.Sections, back)
	pt.Sections = append(pt.Sections, Section{Title: "I file della libreria non si toccano."})
	return pt
}

// CancelOutcomeText says what a cancel did.
func CancelOutcomeText(res requests.CancelResult) []string {
	out := []string{fmt.Sprintf("«%s»: %s.", res.Grab.Title, res.Grab.Note)}
	for _, g := range res.Restored {
		out = append(out, fmt.Sprintf("«%s» torna: %s.", g.Title, requests.GrabStateText(g.State)))
	}
	for _, g := range res.NotRestored {
		out = append(out, fmt.Sprintf("«%s» non è tornata subito: ci riprova il monitor al prossimo giro.", g.Title))
	}
	return out
}

// CancelErrorText is the text of a refusal of a cancel: the message of the
// error, which says why and what to do, as a sentence.
func CancelErrorText(err error) string {
	if errors.Is(err, requests.ErrTorrentChecking) || requests.IsUserError(err) {
		return upperFirst(err.Error()) + "."
	}
	return "Errore imprevisto: la sostituzione non è stata annullata."
}
