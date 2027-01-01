package view

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/absolute"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// The texts of the ways out of a failed import (message 389, G1-4).

// FailedActionLabel is the label of the button of a way out in the list of
// the releases.
func FailedActionLabel(a requests.FailedAction) string {
	switch a {
	case requests.FailedRetry:
		return "Riprova l'import"
	case requests.FailedAsIs:
		return "Importa così com'è"
	case requests.FailedDiscard:
		return "Scarta e cerca un'altra"
	case requests.FailedMatch:
		return "Riconosci le puntate con TMDB"
	case requests.FailedSeries:
		return SeriesLabel
	case requests.FailedTitles:
		return "Importa secondo i titoli"
	case requests.FailedNumbers:
		return "Importa secondo i numeri"
	}
	return string(a)
}

// FailedActionHelp says, in one line, when a way out is the one to take, on
// the page «Risolvi…» (message 403, step 3). FailedMatch and FailedSeries
// have their lines from their plans (ResolveWays).
func FailedActionHelp(a requests.FailedAction) string {
	switch a {
	case requests.FailedRetry:
		return "Conviene quando hai sistemato la causa (una cartella della libreria, un file al suo posto): il monitor riprova con i file come sono adesso."
	case requests.FailedMatch:
		return "Conviene per un pacchetto numerato di seguito su tutte le stagioni (001, 002, …): le puntate si riconoscono dai titoli su TMDB."
	case requests.FailedAsIs:
		return "Conviene quando le puntate non si riconoscono in altro modo: i file vanno nella cartella della serie con i loro nomi, e le riconosce Jellyfin."
	case requests.FailedSeries:
		return "Conviene quando il torrent ha più stagioni di quelle chieste: le aggiunge alla richiesta e le prende tutte da qui, senza scaricare di nuovo."
	case requests.FailedTitles:
		return "Ogni file va alla puntata del suo titolo, gli altri a quella del loro numero."
	case requests.FailedNumbers:
		return "Ogni file va alla puntata del suo numero, qualunque titolo abbia."
	case requests.FailedDiscard:
		return "Conviene quando la release è sbagliata (un'altra serie, file rovinati): la scarta per sempre, toglie il torrent (i file solo se nessun altro torrent li usa) e cerca un'altra release."
	}
	return ""
}

// ResolveWay is a way out as the page «Risolvi…» shows it: a label and the
// lines under it, built from the plans of the page (FailedChoices), so they
// cannot say something else than the plans do.
type ResolveWay struct {
	Action      requests.FailedAction
	Label       string
	Lines       []string
	Danger      bool
	Unavailable string
	// Recommended: the way the state makes clear (message 403, step 5); Why
	// says why, in one line.
	Recommended bool
	Why         string
	cause       requests.FailedCause
}

// ResolveWays are the ways out of a failed import, in the order of the
// choices, with the recommended one first when there is one: the whole
// series when the torrent has seasons out of the request and the matching
// is automatic (one click imports them all); «Importa…» when the matching
// is automatic and there is no season to add. Otherwise none.
//
// For an import stopped because the numbers and the titles of its files are of
// different episodes it is the one by the titles; when that cannot be done,
// another release if the episode is there already, the same import if the numbers
// and the titles agree now, and none for any other reason (review 571, 3.1).
func ResolveWays(ch requests.FailedChoices) []ResolveWay {
	ways := resolveWays(ch)
	if ch.AllThere {
		return recommend(ways, requests.FailedDiscard, "le sue puntate ci sono già tutte, da altri download")
	}
	if ch.Titles != nil {
		return recommendTitles(ways)
	}
	auto := ch.Match != nil && ch.Match.Problem == "" && ch.Match.Match.Confirmable() && ch.Match.Match.Plan.Auto
	// A pack whose files say their episodes, stopped for its seasons
	// outside the request (K4a): one click takes them, as with a matching.
	named := !auto && requests.OutsideSeasons(ch.Grab.Note) && len(ch.Scope.Outside) > 0 && ch.Series != nil && ch.Series.Series != nil && !ch.Series.Series.Absolute
	if !auto && !named {
		return ways
	}
	pick, why := requests.FailedMatch, "le puntate sono riconosciute dai titoli su TMDB, tutti i titoli corrispondono, e non ci sono stagioni da aggiungere"
	switch {
	case named:
		pick = requests.FailedSeries
		why = "i nomi dei file dicono le puntate e il torrent ha anche " + theSeasons(ch.Scope.Outside) + ": con un clic si aggiungono e si importa tutto, senza scaricare di nuovo"
	case len(ch.Scope.Outside) > 0:
		pick = requests.FailedSeries
		why = "le puntate sono riconosciute dai titoli su TMDB e il torrent ha anche " + theSeasons(ch.Scope.Outside) + ": con un clic si aggiungono e si importa tutto, senza scaricare di nuovo"
	}
	for i, w := range ways {
		// A plan that replaces or removes downloads is never the recommended
		// one (message 407): that stays a choice of the person.
		if w.Action != pick || w.Unavailable != "" || pick == requests.FailedSeries && (ch.Series == nil || ch.Series.Series == nil || !named && !ch.Series.Series.Matched() || len(ch.Series.Series.Replaces) > 0) {
			continue
		}
		w.Recommended, w.Why = true, why
		return append([]ResolveWay{w}, append(ways[:i:i], ways[i+1:]...)...)
	}
	return ways
}

// recommendTitles is ways for an import stopped for the titles of its files.
func recommendTitles(ways []ResolveWay) []ResolveWay {
	pick, why := requests.FailedTitles, "chi ha fatto la release ha seguito un altro ordine delle puntate, e il titolo dice qual è davvero"
	i := slices.IndexFunc(ways, func(w ResolveWay) bool { return w.Action == pick })
	if i >= 0 && ways[i].Unavailable != "" {
		switch ways[i].cause {
		case requests.CauseThere:
			pick, why = requests.FailedDiscard, "secondo il titolo il file non è quello che serve"
		case requests.CauseAgree:
			pick, why = requests.FailedRetry, "i titoli di TMDB sono cambiati, e ora ogni file ha il numero e il titolo della stessa puntata"
		default:
			return ways
		}
	}
	return recommend(ways, pick, why)
}

// recommend is ways with the one of pick first, recommended for why, when it can
// be done.
func recommend(ways []ResolveWay, pick requests.FailedAction, why string) []ResolveWay {
	i := slices.IndexFunc(ways, func(w ResolveWay) bool { return w.Action == pick })
	if i < 0 || ways[i].Unavailable != "" {
		return ways
	}
	ways[i].Recommended, ways[i].Why = true, why
	return append([]ResolveWay{ways[i]}, append(ways[:i:i], ways[i+1:]...)...)
}

// resolveWays are the ways out, labels and lines, in the order of the
// choices.
func resolveWays(ch requests.FailedChoices) []ResolveWay {
	var out []ResolveWay
	for _, c := range ch.Choices {
		w := ResolveWay{Action: c.Action, Label: FailedActionLabel(c.Action), Danger: c.Action == requests.FailedDiscard, Unavailable: c.Unavailable, cause: c.Cause}
		switch {
		case c.Action == requests.FailedMatch && c.Unavailable == "":
			w.Label, w.Lines = importLabel(ch.Scope), importLines(ch)
		case c.Action == requests.FailedRetry && requests.OutsideSeasons(ch.Grab.Note) && ch.Grab.Season > 0:
			w.Label = fmt.Sprintf("Importa solo la stagione %d", ch.Grab.Season)
			w.Lines = []string{"si importano le puntate della stagione " + fmt.Sprint(ch.Grab.Season) + "; le altre stagioni restano nel torrent, fuori dalla richiesta"}
		case c.Action == requests.FailedSeries && ch.Series != nil && ch.Series.Series != nil && (len(ch.Scope.Outside) > 0 || len(ch.Series.Series.Replaces) > 0):
			w.Label = SeriesChoiceLabel(*ch.Series.Series)
			w.Lines = []string{seriesChoiceLine(ch)}
		case c.Action == requests.FailedTitles && ch.Titles != nil:
			w.Lines = append([]string{FailedActionHelp(c.Action)}, movedLines(*ch.Titles, 3)...)
			if n := unsure(*ch.Titles); n == 1 {
				w.Lines = append(w.Lines, "un file non ha un titolo che dica la puntata: guarda il piano")
			} else if n > 1 {
				w.Lines = append(w.Lines, fmt.Sprintf("%d file non hanno un titolo che dica la puntata: guarda il piano", n))
			}
		case c.Action == requests.FailedNumbers && ch.Numbers != nil:
			w.Lines = append([]string{FailedActionHelp(c.Action)}, movedLines(*ch.Numbers, 1)...)
		default:
			w.Lines = []string{FailedActionHelp(c.Action)}
		}
		out = append(out, w)
	}
	return out
}

// importLabel is «Importa solo la stagione 1», «Importa le stagioni 1-4»:
// "solo" when a season of the pack stays out.
func importLabel(sc requests.ImportScope) string {
	if len(sc.Seasons) == 0 {
		return "Riconosci le puntate con TMDB"
	}
	label := "Importa "
	if len(sc.Outside)+len(sc.Pending)+len(sc.Covered) > 0 {
		label += "solo "
	}
	if len(sc.Seasons) == 1 {
		return label + fmt.Sprintf("la stagione %d", sc.Seasons[0])
	}
	return label + "le stagioni " + seasonList(sc.Seasons, true)
}

// importLines are the lines under «Importa…»: how the files are recognized,
// then the seasons asked that this import does not take, and why.
func importLines(ch requests.FailedChoices) []string {
	sc := ch.Scope
	numbered := "i file numerati di seguito"
	if m := ch.Match; m != nil && m.Match != nil && m.Match.Files > 0 {
		numbered = "i file numerati " + requests.NumberRange(1, m.Match.Files)
	}
	lines := []string{numbered + " vengono riconosciuti dai titoli delle puntate su TMDB"}
	if len(sc.Pending) > 0 {
		lines = append(lines, theSeasons(sc.Pending)+plural(sc.Pending, " è nel torrent: si collega", " sono nel torrent: si collegano")+" al prossimo giro")
	}
	var busy []int
	for _, sn := range sc.Covered {
		if sn.Busy {
			busy = append(busy, sn.Number)
		} else {
			lines = append(lines, fmt.Sprintf("la %d resta fuori: %s", sn.Number, sn.Covered))
		}
	}
	if len(busy) > 0 {
		lines = append(lines, theSeasons(busy)+plural(busy, " ha", " hanno")+" già un altro download")
	}
	if len(sc.Missing) > 0 {
		lines = append(lines, theSeasons(sc.Missing)+plural(sc.Missing, " non è nel torrent: si cerca", " non sono nel torrent: si cercano")+" a parte")
	}
	return lines
}

// SeriesChoiceLabel is «Prendi la serie completa» for a pack of every
// season of the show, «Prendi anche la stagione 2 (tutto il torrent)»
// otherwise: on «Risolvi…» and on the confirmation of its plan.
func SeriesChoiceLabel(sp requests.SeriesPlan) string {
	var add []int
	for _, sn := range sp.Seasons {
		if sn.Add {
			add = append(add, sn.Number)
		}
	}
	switch {
	case sp.Complete || len(add) == 0:
		return SeriesLabel
	case len(add) == 1:
		return fmt.Sprintf("Prendi anche la stagione %d (tutto il torrent)", add[0])
	}
	return "Prendi anche le stagioni " + seasonList(add, false) + " (tutto il torrent)"
}

// seriesChoiceLine is the line under the choice of the whole pack.
func seriesChoiceLine(ch requests.FailedChoices) string {
	sp, sc := ch.Series.Series, ch.Scope
	files := 0
	if m := ch.Match; m != nil && m.Match != nil {
		files = m.Match.Files
	}
	var does []string
	switch {
	case len(sc.Outside) == 1:
		does = append(does, "aggiunge la stagione "+seasonList(sc.Outside, false)+" alla richiesta")
	case len(sc.Outside) > 1:
		does = append(does, "aggiunge le stagioni "+seasonList(sc.Outside, false)+" alla richiesta")
	}
	if r := replacedSeasons(*sp); len(r) > 0 {
		does = append(does, "sostituisce "+plural(r, "l'altro download della stagione ", "gli altri download delle stagioni ")+seasonList(r, false))
	}
	if sc.Complete {
		what := sp.Range()
		if files > 0 {
			what += fmt.Sprintf(", %d file", files)
		}
		return "nel torrent ci sono tutte le puntate della serie (" + what + "): " + joinAnd(does)
	}
	what := "le stagioni " + sp.Range()
	if files > 0 {
		what += fmt.Sprintf(" (%d file)", files)
	}
	return "nel torrent ci sono " + what + ", non tutta la serie: " + joinAnd(does)
}

// replacedSeasons are the seasons whose other downloads the plan replaces.
func replacedSeasons(sp requests.SeriesPlan) []int {
	var out []int
	for _, rp := range sp.Replaces {
		if !slices.Contains(out, rp.Grab.Season) {
			out = append(out, rp.Grab.Season)
		}
	}
	slices.Sort(out)
	return out
}

// seasonList is "1", "1 e 2", "1, 3 e 4"; with ranges, three or more
// seasons in a row are "1-4".
func seasonList(ns []int, ranges bool) string {
	if ranges && len(ns) >= 3 && ns[len(ns)-1]-ns[0] == len(ns)-1 {
		return fmt.Sprintf("%d-%d", ns[0], ns[len(ns)-1])
	}
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = fmt.Sprint(n)
	}
	return joinAnd(parts)
}

// theSeasons is "la 5", "la 5 e la 6".
func theSeasons(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = fmt.Sprintf("la %d", n)
	}
	return joinAnd(parts)
}

// joinAnd joins with commas and a last "e".
func joinAnd(parts []string) string {
	if len(parts) <= 1 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " e " + parts[len(parts)-1]
}

// plural is one for a single season, many otherwise.
func plural(ns []int, one, many string) string {
	if len(ns) == 1 {
		return one
	}
	return many
}

// FailedTitle is the title of the page of a way out.
func FailedTitle(a requests.FailedAction) string {
	switch a {
	case requests.FailedRetry:
		return "Riprovare l'import"
	case requests.FailedAsIs:
		return "Importare così com'è"
	case requests.FailedMatch:
		return "Riconoscere le puntate con TMDB"
	case requests.FailedSeries:
		return SeriesTitle
	case requests.FailedTitles:
		return "Importare secondo i titoli"
	case requests.FailedNumbers:
		return "Importare secondo i numeri"
	}
	return "Scartare e cercare un'altra release"
}

// unsure counts the files of a plan by the titles that have none that says their
// episode: those put where the others leave a place, those that keep their number
// and those left out.
func unsure(plan requests.FailedPlan) (n int) {
	if plan.Match == nil {
		return 0
	}
	for _, r := range plan.Match.Plan.Best.Rows {
		if r.Status == absolute.NoTitle || r.Status == absolute.Unsaid {
			n++
		}
	}
	return n + len(plan.Match.Unknown)
}

// movedLines are the files whose number and title are of different episodes, as
// the plan has them, limit at most (0: all).
func movedLines(plan requests.FailedPlan, limit int) []string {
	var out []string
	if plan.Match == nil {
		return nil
	}
	for _, r := range plan.Match.Plan.Best.Rows {
		if r.Status == absolute.Mismatch {
			out = append(out, rowText(r))
		}
	}
	if n := len(out) - limit; limit > 0 && n > 0 {
		out = append(out[:limit], fmt.Sprintf("e altri %d", n))
		if n == 1 {
			out[limit] = "e un altro"
		}
	}
	return out
}

// FailedButton is the label of the confirmation of a plan, and whether it
// is red; empty when there is nothing to confirm (the files of «così com'è»
// cannot be placed now).
func FailedButton(plan requests.FailedPlan) (string, bool) {
	switch plan.Action {
	case requests.FailedRetry:
		return "Riprova l'import", false
	case requests.FailedAsIs:
		if plan.Problem != "" || len(plan.Files) == 0 {
			return "", false
		}
		return "Importa così com'è", false
	case requests.FailedMatch:
		if plan.Problem != "" || !plan.Match.Confirmable() {
			return "", false
		}
		return "Conferma l'abbinamento", false
	case requests.FailedTitles, requests.FailedNumbers:
		if plan.Problem != "" || !plan.Match.Confirmable() {
			return "", false
		}
		return FailedActionLabel(plan.Action), false
	case requests.FailedSeries:
		if plan.Problem != "" || plan.Series == nil {
			return "", false
		}
		return SeriesChoiceLabel(*plan.Series), false
	}
	return "Scarta e cerca un'altra", true
}

// FailedPlanText describes a plan of a way out.
func FailedPlanText(plan requests.FailedPlan) PlanText {
	g := plan.Grab
	pt := PlanText{Heading: fmt.Sprintf("Richiesta %d, %s: «%s»", plan.Request.ID, RequestTitle(plan.Request), g.Title)}
	pt.Sections = append(pt.Sections, Section{Title: "Ora: " + g.Note})
	if len(plan.Coming) > 0 {
		sec := Section{Title: "Per le sue puntate è già in arrivo:", Bullets: true}
		for _, o := range plan.Coming {
			sec.Lines = append(sec.Lines, o.Title)
		}
		pt.Sections = append(pt.Sections, sec)
	}
	files := func(title string) Section {
		sec := Section{Title: title, Bullets: true}
		for _, f := range plan.Files {
			sec.Lines = append(sec.Lines, f.Dest)
		}
		return sec
	}
	switch plan.Action {
	case requests.FailedRetry:
		if plan.Problem != "" {
			pt.Sections = append(pt.Sections, Section{Title: "Così com'è adesso, l'import non riuscirebbe di nuovo: " + plan.Problem + ". Riprova dopo aver sistemato la causa."})
		}
		if len(plan.Files) > 0 {
			pt.Sections = append(pt.Sections, files("L'import metterebbe in libreria:"))
		}
		pt.Sections = append(pt.Sections, Section{Title: "Il download torna «da importare» e il controllo dei download lo riprova fra pochi secondi; il torrent non si tocca."})
	case requests.FailedAsIs:
		if plan.Problem != "" {
			pt.Sections = append(pt.Sections, Section{Title: "Non si può importare adesso: " + plan.Problem + "."})
		}
		if len(plan.Files) > 0 {
			pt.Sections = append(pt.Sections, files("Vanno in libreria, con il loro nome e le loro cartelle:"))
		}
		pt.Sections = append(pt.Sections, Section{Title: "Quali puntate siano non si controlla: Jellyfin le riconosce dai nomi dei file. Il torrent resta a seminare."})
	case requests.FailedMatch:
		pt.Sections = append(pt.Sections, matchSections(plan)...)
	case requests.FailedTitles, requests.FailedNumbers:
		pt.Sections = append(pt.Sections, titleSections(plan)...)
	case requests.FailedSeries:
		if plan.Series != nil {
			pt.Sections = append(pt.Sections, seriesSections(*plan.Series)...)
			if plan.Series.Matched() {
				pt.Sections = append(pt.Sections, matchSections(plan)...)
			}
		} else if plan.Problem != "" {
			pt.Sections = append(pt.Sections, Section{Title: "Non si può prendere: " + plan.Problem + "."})
		}
	case requests.FailedDiscard:
		what := "La release è scartata e non si sceglie più da sola; la voce torna da cercare e la ricerca prova un'altra release."
		switch {
		case plan.AllThere:
			what = "La release è scartata e non si sceglie più da sola; le sue puntate ci sono già tutte, da altri download."
		case plan.Grab.SetAside:
			what = "La release è scartata e non si sceglie più da sola; le puntate che mancano si cercano già."
		}
		pt.Sections = append(pt.Sections, Section{Title: what})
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
			if plan.DeleteFiles {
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
		pt.Sections = append(pt.Sections, tor, Section{Title: "La libreria non si tocca."})
	}
	return pt
}

// FailedErrorText says in Italian why a way out was refused.
func FailedErrorText(err error) string {
	if requests.IsFailedUserError(err) || requests.IsUserError(err) {
		return upperFirst(err.Error()) + "."
	}
	return "Errore imprevisto: niente è stato fatto."
}

// matchSections describe the plan of «Abbina con TMDB»: the rows to check
// first, then every file by season, folded.
func matchSections(plan requests.FailedPlan) []Section {
	var out []Section
	if plan.Problem != "" {
		out = append(out, Section{Title: "Non si può abbinare: " + plan.Problem + "."})
	}
	m := plan.Match
	if m == nil {
		return append(out, Section{Title: "Se i file non si abbinano, resta «Importa così com'è»."})
	}
	best := m.Plan.Best
	head := fmt.Sprintf("%d file numerati di seguito, abbinati alle puntate di TMDB nell'ordine «%s».", m.Files, best.Order)
	if m.Plan.Part {
		head = fmt.Sprintf("%d file, abbinati alle puntate di TMDB: sono solo una parte.", m.Files)
	}
	switch {
	case m.Plan.Auto && best.OKRows() == len(best.Rows):
		head += " Tutti i titoli corrispondono."
	case m.Plan.Auto:
		head += " I numeri tornano, e nessun titolo dice altro."
	}
	out = append(out, Section{Title: head})
	if len(m.Lacks) > 0 {
		lacks := Section{Title: "Le puntate che mancano, e che si continuano a cercare:", Bullets: true}
		for _, l := range m.Lacks {
			lacks.Lines = append(lacks.Lines, fmt.Sprintf("Stagione %d: %s", l.Season, SeasonRanges(l.Episodes)))
		}
		out = append(out, lacks)
	} else if best.Leftover > 0 {
		out = append(out, Section{Title: fmt.Sprintf("%d puntate di TMDB restano senza file.", best.Leftover)})
	}
	check := Section{Title: "Da controllare:", Bullets: true}
	for _, r := range best.Rows {
		if r.Status != absolute.OK && !m.Plan.Auto {
			check.Lines = append(check.Lines, matchRowText(r))
		}
	}
	if len(check.Lines) > 0 {
		out = append(out, check)
	}
	out = append(out, rowsBySeason("L'abbinamento:", best.Rows))
	return append(out, Section{Title: "Alla conferma l'abbinamento si salva e l'import riparte da solo, stagione per stagione; i file restano nel torrent. Se non torna, c'è «Importa così com'è»."})
}

// titleSections describe the plan of «Importa secondo i titoli» and of the one
// by the numbers: the files on which the two differ first, then all of them.
func titleSections(plan requests.FailedPlan) []Section {
	var out []Section
	if plan.Problem != "" {
		out = append(out, Section{Title: "Non si può importare così: " + plan.Problem + "."})
	}
	if plan.Match == nil {
		return out
	}
	head := "Vanno alla puntata del titolo, non a quella del numero:"
	if plan.Action == requests.FailedNumbers {
		head = "Vanno alla puntata del numero, anche se il titolo è di un'altra:"
	}
	if moved := movedLines(plan, 0); len(moved) > 0 {
		out = append(out, Section{Title: head, Bullets: true, Lines: moved})
	}
	var beside, kept []string
	for _, r := range plan.Match.Plan.Best.Rows {
		if r.Status == absolute.NoTitle {
			beside = append(beside, rowText(r))
		} else if r.Status == absolute.Unsaid {
			kept = append(kept, rowText(r))
		}
	}
	if len(beside) > 0 {
		out = append(out, Section{Title: "Da controllare: senza titolo, messi dove li lasciano gli altri", Bullets: true, Lines: beside})
	}
	if len(kept) > 0 {
		out = append(out, Section{Title: "Da controllare: il titolo non dice la puntata, tengono il numero", Bullets: true, Lines: kept})
	}
	if left := slices.Concat(plan.Match.Unknown, plan.Match.Unnumbered); len(left) > 0 {
		sec := Section{Title: "Non si sa che puntata sono: restano nel torrent", Bullets: true}
		for _, f := range left {
			sec.Lines = append(sec.Lines, path.Base(f))
		}
		out = append(out, sec)
	}
	out = append(out, rowsBySeason("Tutti i file:", plan.Match.Plan.Best.Rows))
	if plan.Problem != "" {
		return out
	}
	return append(out, Section{Title: "Alla conferma la scelta si salva, e l'import riparte da solo. Il torrent non si tocca."})
}

// rowsBySeason are the files of a matching, folded by season.
func rowsBySeason(title string, rows []absolute.Row) Section {
	seasons := Section{Title: title}
	var cur *PlanGroup
	for _, r := range rows {
		if r.Status == absolute.Missing {
			continue
		}
		line := matchRowText(r)
		if cur == nil || !strings.HasPrefix(cur.Summary, fmt.Sprintf("Stagione %d:", r.Season)) {
			seasons.Groups = append(seasons.Groups, PlanGroup{Summary: fmt.Sprintf("Stagione %d:", r.Season)})
			cur = &seasons.Groups[len(seasons.Groups)-1]
		}
		cur.Lines = append(cur.Lines, line)
	}
	for i := range seasons.Groups {
		n := len(seasons.Groups[i].Lines)
		seasons.Groups[i].Summary += fmt.Sprintf(" %d file", n)
	}
	return seasons
}

// matchRowText is a file of the matching, with why it is to be checked.
func matchRowText(r absolute.Row) string {
	line := rowText(r)
	switch r.Status {
	case absolute.Mismatch:
		line += " (titolo diverso)"
	case absolute.NoTitle:
		line += " (il nome non ha un titolo: solo la posizione)"
	}
	return line
}

// rowText is a file of a matching: its name, the episodes, the titles of TMDB.
func rowText(r absolute.Row) string {
	name := path.Base(r.File.Path)
	if r.Status == absolute.Missing {
		return name + ": nessuna puntata di TMDB rimasta"
	}
	ep := fmt.Sprintf("S%02dE%02d", r.Season, r.First)
	if r.Last > r.First {
		ep += fmt.Sprintf("-E%02d", r.Last)
	}
	line := fmt.Sprintf("%s → %s", name, ep)
	if titles := slices.DeleteFunc(slices.Clone(r.Titles), func(t string) bool { return t == "" }); len(titles) > 0 {
		line += " «" + strings.Join(titles, "», «") + "»"
	}
	return line
}
