package view

import (
	"fmt"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The texts of «Prendi la serie completa» (deviation 13, G2-6b).

// SeriesLabel is the label of the button, in the list of the releases, on
// the page «Risolvi…» and on the confirmation.
const SeriesLabel = "Prendi la serie completa"

// SeriesTitle is the title of its plan.
const SeriesTitle = "Prendere la serie completa"

// SeriesPlanText describes a plan of «Prendi la serie completa» by itself
// (from a release of the list).
func SeriesPlanText(plan requests.SeriesPlan) PlanText {
	pt := PlanText{Heading: fmt.Sprintf("Richiesta %d, %s: «%s»", plan.Request.ID, RequestTitle(plan.Request), plan.Title)}
	pt.Sections = seriesSections(plan)
	return pt
}

// seriesSections are the seasons of the plan, the torrent and what stops it.
func seriesSections(plan requests.SeriesPlan) []Section {
	var out []Section
	if plan.Problem != "" {
		out = append(out, Section{Title: "Non si può prendere: " + plan.Problem + "."})
	}
	if len(plan.Seasons) > 0 {
		total := 0
		sec := Section{Title: fmt.Sprintf("Le stagioni del pacchetto (%s):", plan.Range()), Bullets: true}
		for _, sn := range plan.Seasons {
			total += sn.Episodes
			line := fmt.Sprintf("stagione %d, %d puntate su TMDB: ", sn.Number, sn.Episodes)
			switch {
			case sn.Busy && plan.Problem == "":
				line += "ha già " + sn.Covered + ": si sostituisce, e la stagione va con questo torrent"
			case sn.Covered != "":
				line += "ha già " + sn.Covered + ", resta com'è"
			case sn.Linked:
				line += "ha già questo torrent"
			case sn.Add:
				line += "si aggiunge alla richiesta e va con questo torrent"
			default:
				line += "va con questo torrent"
			}
			sec.Lines = append(sec.Lines, line)
		}
		out = append(out, sec, Section{Title: fmt.Sprintf("In tutto %d puntate su TMDB.", total)})
	}
	tor := Section{Title: "Il torrent:"}
	switch {
	case plan.Payload != nil:
		tor.Lines = append(tor.Lines, "si invia ai download ("+requests.SizeText(plan.Size)+")")
	case plan.Base != nil:
		tor.Lines = append(tor.Lines, "è già fra i download: niente da scaricare di nuovo")
	case plan.InClient:
		tor.Lines = append(tor.Lines, "è già fra i download: si collega alla richiesta")
	}
	if plan.Refused != "" {
		tor.Lines = append(tor.Lines, "la ricerca l'aveva scartata: "+plan.Refused)
	}
	switch {
	case plan.Matched():
		tor.Lines = append(tor.Lines, "i file sono numerati di seguito (001, 002, …) e le puntate sono riconosciute dai titoli su TMDB: si importano subito, con l'abbinamento qui sotto")
	case plan.Absolute:
		tor.Lines = append(tor.Lines, "i file sono in numerazione assoluta (001, 002, …): si abbinano con TMDB prima dell'import, da soli se tutto torna, altrimenti da «Risolvi…»")
	}
	if len(tor.Lines) > 0 {
		out = append(out, tor)
	}
	if rep, ok := replacesSection(plan.Request, plan.Replaces); ok && plan.Problem == "" {
		rep.Title = "Sostituisce, nella stessa conferma, gli altri download di queste stagioni:"
		out = append(out, rep)
		out = append(out, libraryLeavesSections(plan.Replaces)...)
	}
	if b := plan.Base; b != nil && b.State == store.GrabImportFailed && plan.Problem == "" {
		out = append(out, Section{Title: "L'import non riuscito riparte con tutte le stagioni."})
	}
	return out
}
