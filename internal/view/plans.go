package view

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Section is a part of a plan shown before a destructive action: a heading
// and its lines. Bullets says the lines are a list.
type Section struct {
	Title   string
	Lines   []string
	Bullets bool
	// Live are lines that change by the second (the ratio of a torrent):
	// shown after Lines, never part of what a confirmation stands for.
	Live []string
	// Groups are lines of a long plan of a show, by season (R21d): after
	// Lines, each with a summary always shown and its lines folded.
	Groups []PlanGroup
}

// PlanGroup is a part of a section, a season of a show: its summary, the
// files by folder (the folder once, then the names) and the other lines.
type PlanGroup struct {
	Summary string
	Dirs    []PlanDir
	Lines   []string
}

// PlanDir is the files of a group in one folder: Head says the folder
// ("" when the summary does), Names are the names of the files in it, each
// with what is said of it after ": " when there is something. The path of
// a file is Dir + "/" + its name.
type PlanDir struct {
	Head  string
	Dir   string
	Names []string
}

// seasonGroups gathers the lines of a plan of a show by season.
type seasonGroups struct {
	by    map[int]*seasonGroup
	order []int
	// show: the plan is of a show, where season 0 is its specials (a movie
	// has no season, and its group is the one «without season»).
	show bool
}

type seasonGroup struct {
	files           int
	tors, torsFiles int
	dirs            []PlanDir
	lines           []string
}

func (g *seasonGroups) at(n int) *seasonGroup {
	if g.by == nil {
		g.by = map[int]*seasonGroup{}
	}
	if g.by[n] == nil {
		g.by[n] = &seasonGroup{}
		g.order = append(g.order, n)
	}
	return g.by[n]
}

// file adds a file of the library, under its folder; note, if any, is said
// after its name.
func (sg *seasonGroup) file(p, note string) {
	sg.files++
	dir, name := path.Dir(p), path.Base(p)
	if note != "" {
		name += ": " + note
	}
	for i := range sg.dirs {
		if sg.dirs[i].Dir == dir {
			sg.dirs[i].Names = append(sg.dirs[i].Names, name)
			return
		}
	}
	sg.dirs = append(sg.dirs, PlanDir{Dir: dir, Names: []string{name}})
}

// groups are the groups in the order of the seasons (those without one
// last), head saying the folder of the files and summary the season.
func (g *seasonGroups) groups(head func(dir string) string, summary func(sg *seasonGroup) string) []PlanGroup {
	order := slices.Clone(g.order)
	slices.SortFunc(order, func(a, b int) int {
		switch {
		case a == b:
			return 0
		case a == 0:
			return 1
		case b == 0:
			return -1
		}
		return a - b
	})
	var out []PlanGroup
	for _, n := range order {
		sg := g.by[n]
		name := fmt.Sprintf("Stagione %d", n)
		switch {
		case n == 0 && g.show:
			name = "Speciali (stagione 0)"
		case n == 0:
			name = "Senza stagione"
		}
		pg := PlanGroup{Summary: name + ": " + summary(sg), Lines: sg.lines}
		for _, d := range sg.dirs {
			if head != nil {
				d.Head = head(d.Dir)
			}
			pg.Dirs = append(pg.Dirs, d)
		}
		out = append(out, pg)
	}
	return out
}

// count is n and its word ("1 file", "18 file", "2 torrent").
func count(n int, one, many string) string { return fmt.Sprintf("%d %s", n, Plural(n, one, many)) }

// PlanText is a plan in Italian, the same for the command line and the
// web interface: the request it is about and its sections.
type PlanText struct {
	Heading  string
	Sections []Section
}

// DeletePlanText describes what deleting a request, or one season of it,
// will remove and what stays.
func DeletePlanText(plan requests.DeletePlan) PlanText {
	pt := PlanText{Heading: fmt.Sprintf("Richiesta %d: %s", plan.Request.ID, RequestTitle(plan.Request))}
	rm := Section{Title: "Verrà rimosso:", Bullets: true}
	if plan.Special > 0 {
		code := requests.SpecialCode(plan.Special)
		pt.Heading = fmt.Sprintf("Speciale %s di %s (richiesta %d)", code, RequestTitle(plan.Request), plan.Request.ID)
		rm.Lines = append(rm.Lines, fmt.Sprintf("lo speciale %s dal database (stato, release trovate, invii); la lista degli speciali e il resto della richiesta restano come sono", code))
	} else if plan.Season > 0 {
		pt.Heading = fmt.Sprintf("Stagione %d di %s (richiesta %d)", plan.Season, RequestTitle(plan.Request), plan.Request.ID)
		rm.Lines = append(rm.Lines, fmt.Sprintf("la stagione %d dal database (stato, puntate, release trovate, invii); il resto della richiesta resta com'è", plan.Season))
	} else {
		rm.Lines = append(rm.Lines, "la richiesta dal database (stati, release trovate e scartate, invii, eventi)")
	}
	// A show: what goes by season, folded, the folder of the files once
	// (R21d); the database, the litter and every warning stay plain.
	show := plan.Request.Kind == "tv"
	removed := seasonGroups{show: show}
	for _, lp := range plan.Library {
		switch {
		case !lp.Remove:
		case show:
			removed.at(lp.Season).file(lp.Path, "")
		default:
			rm.Lines = append(rm.Lines, "dalla libreria: "+lp.Path)
		}
	}
	for _, p := range plan.Junk {
		rm.Lines = append(rm.Lines, "verranno rimossi anche: "+p)
	}
	for _, tp := range plan.Torrents {
		by := ""
		if tp.Adopted {
			by = ", adottato a mano"
		}
		var line string
		switch {
		case tp.Retire:
			// In its own section, below.
			continue
		case tp.Remove && tp.DeleteFiles:
			line = fmt.Sprintf("il torrent %q%s, con i file in %s", tp.Name, by, tp.ContentPath)
		case tp.Remove:
			line = fmt.Sprintf("il torrent %q%s (%s)", tp.Name, by, tp.Note)
		default:
			continue
		}
		if !show {
			rm.Lines = append(rm.Lines, line)
			continue
		}
		sg := removed.at(tp.Season)
		sg.tors++
		if tp.DeleteFiles {
			sg.torsFiles++
		}
		sg.lines = append(sg.lines, line)
	}
	rm.Groups = removed.groups(func(dir string) string { return "dalla libreria, in " + dir + ":" }, func(sg *seasonGroup) string {
		var parts []string
		if sg.files > 0 {
			parts = append(parts, count(sg.files, "file", "file")+" dalla libreria")
		}
		if sg.torsFiles > 0 {
			parts = append(parts, count(sg.torsFiles, "torrent", "torrent")+" con i file")
		}
		if n := sg.tors - sg.torsFiles; n > 0 {
			parts = append(parts, count(n, "torrent", "torrent")+" senza i file")
		}
		return strings.Join(parts, ", ")
	})
	pt.Sections = append(pt.Sections, rm)
	if plan.AskFollow && plan.After != requests.AfterNotChosen {
		// The choice is part of the plan: a confirmation stands for it.
		// With no choice yet there is no section: the question is at the
		// top of the page, and nothing can be confirmed until it is
		// answered.
		follow := Section{Title: "Seguire la serie:", Bullets: true}
		switch plan.After {
		case requests.AfterContinue:
			follow.Lines = append(follow.Lines, fmt.Sprintf("continua a seguirla: le stagioni che usciranno dopo la %d si aggiungono da sole, questa non torna", plan.Request.SeenSeason))
		case requests.AfterStop:
			// What a show not followed is searched for (scheduler, wants):
			// in the seasons left, the episodes missing that aired before
			// the request was made; nothing that aired after it, and no
			// new season.
			follow.Lines = append(follow.Lines, fmt.Sprintf("smette di seguirla: niente più stagioni nuove né puntate uscite dopo la richiesta; nelle stagioni rimaste si cercano ancora le puntate che mancano uscite prima della richiesta"))
		}
		pt.Sections = append(pt.Sections, follow)
	}
	if sec, ok := seedingSection(plan); ok {
		pt.Sections = append(pt.Sections, sec)
	}

	kept := Section{Title: "Resta:", Bullets: true}
	stays := seasonGroups{show: show}
	for _, lp := range plan.Library {
		switch {
		case lp.Remove:
		case show:
			stays.at(lp.Season).file(lp.Path, lp.Note)
		default:
			kept.Lines = append(kept.Lines, lp.Path+": "+lp.Note)
		}
	}
	for _, l := range plan.Leftovers {
		kept.Lines = append(kept.Lines, fmt.Sprintf("la cartella %s non verrà toccata, restano in cartella: %s", l.Dir, strings.Join(l.Names, ", ")))
	}
	for _, tp := range plan.Torrents {
		if !tp.Remove && !tp.Gone && !tp.Retire {
			if show {
				sg := stays.at(tp.Season)
				sg.tors++
				sg.lines = append(sg.lines, tp.Title+": "+tp.Note)
				continue
			}
			kept.Lines = append(kept.Lines, tp.Title+": "+tp.Note)
		}
	}
	kept.Groups = stays.groups(func(dir string) string { return "in libreria, in " + dir + ":" }, func(sg *seasonGroup) string {
		var parts []string
		if sg.files > 0 {
			parts = append(parts, count(sg.files, "file", "file")+" in libreria")
		}
		if sg.tors > 0 {
			parts = append(parts, count(sg.tors, "torrent", "torrent"))
		}
		return strings.Join(parts, ", ")
	})
	if len(kept.Lines) > 0 || len(kept.Groups) > 0 {
		pt.Sections = append(pt.Sections, kept)
	}
	// Torrents that are not in qBittorrent any more: nothing stays anywhere.
	gone := Section{Title: "Già rimosso in precedenza:", Bullets: true}
	for _, tp := range plan.Torrents {
		if tp.Gone {
			gone.Lines = append(gone.Lines, tp.Title+": "+tp.Note)
		}
	}
	if len(gone.Lines) > 0 {
		pt.Sections = append(pt.Sections, gone)
	}
	return pt
}

// seedingSection tells, with a downloader that seeds to a minimum ratio,
// what the delete does with each torrent about the minimum, and the ratio of
// each one now (Live: it changes all the time, the decision does not).
func seedingSection(plan requests.DeletePlan) (Section, bool) {
	var sec Section
	for _, tp := range plan.Torrents {
		if !tp.Seeding || (!tp.Remove && !tp.Retire) {
			continue
		}
		if sec.Title == "" {
			sec = Section{Title: fmt.Sprintf("Condivisione (rapporto minimo %s):", RatioText(tp.MinRatio)), Bullets: true}
		}
		name := cmp.Or(tp.Name, tp.Title)
		switch {
		case tp.Retire:
			files := "poi il motore lo toglie"
			if tp.DeleteFiles {
				files = "poi il motore lo toglie con i file in " + tp.ContentPath
			} else if tp.Note != "" {
				files += " (" + tp.Note + ")"
			}
			sec.Lines = append(sec.Lines,
				fmt.Sprintf("%q è sotto il minimo: resta e continua a condividere finché il rapporto non arriva al minimo, %s", name, files),
				"fino ad allora il file nella cartella dei download resta e, tolta la libreria, è l'unica copia: occupa spazio vero sul disco (con l'hardlink, dalla libreria si toglie solo il collegamento)",
				"se nessuno lo scarica, può restare a lungo")
		case !tp.Complete:
			sec.Lines = append(sec.Lines, fmt.Sprintf("%q non è completo: si toglie subito, senza aspettare il minimo", name))
		case tp.Ratio >= tp.MinRatio:
			sec.Lines = append(sec.Lines, fmt.Sprintf("%q ha raggiunto il minimo: si toglie subito", name))
		case plan.Mode == requests.KeepFiles:
			sec.Lines = append(sec.Lines, fmt.Sprintf("%q è sotto il minimo: con «Tieni i file» il torrent si toglie subito e smette di condividere (i file restano)", name))
		default:
			sec.Lines = append(sec.Lines, fmt.Sprintf("%q è sotto il minimo: rimozione forzata subito, senza aspettare il minimo", name))
		}
		sec.Live = append(sec.Live, fmt.Sprintf("%q: rapporto attuale %s, minimo %s", name, RatioText(tp.Ratio), RatioText(tp.MinRatio)))
	}
	return sec, sec.Title != ""
}

// RatioText is a sharing ratio in Italian: two decimals at most, with the
// comma (1, 1,5, 0,35).
func RatioText(r float64) string {
	s := strconv.FormatFloat(math.Floor(r*100)/100, 'f', -1, 64)
	return strings.Replace(s, ".", ",", 1)
}

// foldOver is how many lines of «Sostituisce» or of the files to import a
// plan of «Usa questa» shows plain; more are folded (R21d).
const foldOver = 6

// AdoptErrorText is the message of an error of planning or adopting, for the
// web. ErrAdoptImported now only says no to what the swap of D36 cannot do
// (a replacement that would take library files away without putting
// anything in their place, or an imported file outside the library), so it
// says which and what to do instead; any other error keeps its own text.
func AdoptErrorText(err error) string {
	// The release that replaced it is still active: the way out is to cancel
	// its choice (D55), which the text names.
	if errors.Is(err, requests.ErrReviveReplacerActive) {
		if who, ok := strings.CutPrefix(err.Error(), requests.ErrReviveReplacerActive.Error()+": "); ok && who != "" {
			return fmt.Sprintf("Annulla prima la scelta di %s, che ha sostituito questa release, poi riprova.", who)
		}
	}
	// The refusals of «Usa questa» on a replaced release (D40) say what to do.
	for _, e := range []error{requests.ErrReviveMixed, requests.ErrRevivePack, requests.ErrReviveWaiting, requests.ErrReviveRetiring, requests.ErrReviveReplacerActive, requests.ErrReviveSwap} {
		if errors.Is(err, e) {
			return upperFirst(requests.CoveredMessage(err)) + "."
		}
	}
	if !errors.Is(err, requests.ErrAdoptImported) {
		return requests.CoveredMessage(err)
	}
	if errors.Is(err, requests.ErrAdoptNoLibrary) {
		rest, _ := strings.CutPrefix(err.Error(), requests.ErrAdoptImported.Error()+": ")
		title, _, _ := strings.Cut(rest, ": "+requests.ErrAdoptNoLibrary.Error())
		return fmt.Sprintf("Non si può sostituire «%s»: non c'è una libreria impostata (MOVIES_DIR e TV_DIR), quindi nessuno importerebbe il download nuovo e quello di prima resterebbe in attesa per sempre. Imposta la libreria e riavvia, poi riprova.", title)
	}
	rest, _ := strings.CutPrefix(err.Error(), requests.ErrAdoptImported.Error())
	rest = strings.TrimPrefix(rest, ": ")
	title, detail, _ := strings.Cut(rest, ": un file importato è fuori dalla libreria")
	if title == "" {
		title = "il download"
	}
	if detail != "" {
		return fmt.Sprintf("Non si può sostituire «%s»: un file importato è fuori dalla libreria%s, e lo scambio non saprebbe toglierlo. Rimettilo nelle cartelle della libreria, o toglilo a mano, poi riprova.", title, detail)
	}
	return fmt.Sprintf("Non si può sostituire «%s»: è già in libreria e la release scelta non copre tutti i suoi file, quindi sostituirlo toglierebbe dalla libreria file che la nuova non ha (per esempio una puntata singola al posto di un pacchetto di stagione). Per sostituire una stagione scegli un pacchetto della stagione intera; altrimenti elimina prima dalla libreria la stagione o le puntate, poi scegli la release.", title)
}

// fileSection lists paths one per line, or by folder when there are many
// (R21d).
func fileSection(title string, paths []string) Section {
	sec := Section{Title: title}
	if len(paths) <= foldOver {
		sec.Lines = paths
		return sec
	}
	// A pack: the files by folder, the folder once.
	var sg seasonGroup
	for _, p := range paths {
		sg.file(p, "")
	}
	for _, d := range sg.dirs {
		sec.Groups = append(sec.Groups, PlanGroup{Summary: fmt.Sprintf("%s in %s", count(len(d.Names), "file", "file"), d.Dir), Dirs: []PlanDir{d}})
	}
	return sec
}

// libraryLeavesSections is what the replacement of imported items (D36) adds
// to a plan: the library files that go away, as an upper bound (a file the
// new release writes at the same name is replaced by it, not lost), and what
// happens to the old torrent. Nothing for a plan that replaces nothing
// imported. The files are sorted and without repeats, so the text is the
// same for the same plan.
func libraryLeavesSections(rps []requests.ReplacePlan) []Section {
	var files []string
	imported := false
	for _, rp := range rps {
		if rp.Imported {
			imported = true
			files = append(files, rp.LibraryFiles...)
		}
	}
	if !imported {
		return nil
	}
	slices.Sort(files)
	files = slices.Compact(files)
	var secs []Section
	if len(files) > 0 {
		secs = append(secs, fileSection("Dalla libreria andranno via:", files),
			Section{Title: "Questo elenco è il massimo che può andare via: i file con lo stesso nome del nuovo vengono sostituiti dal nuovo, non persi."})
	}
	return append(secs,
		Section{Title: "La libreria cambia solo a import riuscito, tutto o niente: se l'import non riesce, resta quello di prima."},
		Section{Title: "Il torrent vecchio non viene toccato ora: resta a seminare finché il nuovo non è importato; solo allora si decide cosa farne, come di consueto."})
}

// replacesSection lists the downloads a plan replaces and what happens to
// each torrent: by season when they are many or of more than one season
// (R21d). ok is false when it replaces nothing.
func replacesSection(req store.Request, rps []requests.ReplacePlan) (Section, bool) {
	if len(rps) == 0 {
		return Section{}, false
	}
	rep := Section{Title: "Sostituisce:", Bullets: true}
	seasons := map[int]bool{}
	for _, rp := range rps {
		seasons[rp.Grab.Season] = true
	}
	group := len(rps) > foldOver || len(seasons) > 1
	by := seasonGroups{show: req.Kind == "tv"}
	for _, rp := range rps {
		line := fmt.Sprintf("%s (%s): %s", rp.Grab.Title, GrabStateLabel(rp.Grab.State), rp.Note)
		if !group {
			rep.Lines = append(rep.Lines, line)
			continue
		}
		sg := by.at(rp.Grab.Season)
		sg.tors++
		sg.lines = append(sg.lines, line)
	}
	rep.Groups = by.groups(nil, func(sg *seasonGroup) string { return count(sg.tors, "download", "download") })
	return rep, true
}

// insideSection says which episodes a release has, and which of them are missing
// (message 558, 2): short, it is read on a phone.
func insideSection(in requests.PlanInside) Section {
	switch {
	case !in.Known:
		return Section{Title: "Che puntate ha: non si sa ancora"}
	case len(in.Episodes) == 0:
		return Section{Title: "Che puntate ha: nessuna di questa stagione"}
	}
	sec := Section{Title: "Nei file: " + requests.EpisodesText(in.Episodes)}
	switch n := in.Unread; {
	case n == 1:
		sec.Lines = append(sec.Lines, "un altro video non dice che puntata è")
	case n > 1:
		sec.Lines = append(sec.Lines, fmt.Sprintf("altri %d video non dicono che puntata sono", n))
	}
	if len(in.Takes) > 0 {
		sec.Lines = append(sec.Lines, "si "+plural(in.Takes, "prende", "prendono")+" solo "+requests.EpisodesText(in.Takes))
	}
	not := func(eps []int, one, more string) {
		if len(eps) > 0 {
			sec.Lines = append(sec.Lines, "non hai "+requests.EpisodesText(eps)+plural(eps, one, more))
		}
	}
	apart := len(in.NotOut) + len(in.NoDate) + len(in.NotAsked)
	none := func() {
		not(in.NotOut, ": per TMDB non è ancora uscita", ": per TMDB non sono ancora uscite")
		not(in.NoDate, ": TMDB non ha la data di uscita", ": TMDB non ha la data di uscita")
		if in.Asked {
			not(in.NotAsked, ", che non è fra quelle richieste", ", che non sono fra quelle richieste")
		}
	}
	if !in.Asked {
		none()
		return sec
	}
	switch {
	case len(in.Gives) == 0 && apart > 0:
		none()
		if apart < len(in.Episodes) {
			sec.Lines = append(sec.Lines, "le altre le hai già, o sono in arrivo")
		}
	case len(in.Gives) == 0:
		sec.Lines = append(sec.Lines, "le hai già, o sono in arrivo")
	case len(in.Gives) < len(in.Episodes):
		sec.Lines = append(sec.Lines, "di queste ti "+plural(in.Gives, "manca ", "mancano ")+requests.EpisodesText(in.Gives))
	default:
		sec.Lines = append(sec.Lines, plural(in.Gives, "ti manca", "ti mancano tutte"))
	}
	if len(in.Gives) > 0 {
		none()
	}
	if len(in.Lacks) > 0 {
		sec.Lines = append(sec.Lines, "non ha "+requests.EpisodesText(in.Lacks)+", che ti "+plural(in.Lacks, "manca", "mancano"))
	}
	return sec
}

// AdoptPlanText describes what adopting a torrent will do.
func AdoptPlanText(plan requests.AdoptPlan) PlanText {
	pt := PlanText{Heading: fmt.Sprintf("Richiesta %d: %s", plan.Request.ID, RequestTitle(plan.Request))}
	if plan.ForTitle != nil {
		pt.Heading = "Nuova richiesta: " + RequestTitle(plan.Request) // not made yet
	}
	name := plan.Name
	if name == "" {
		name = "(nome non ancora noto)"
	}
	tor := Section{Title: "Torrent: " + name, Lines: []string{"hash " + plan.InfoHash}}
	switch {
	case plan.Revive != nil && plan.Revive.How == requests.ReviveInClient && plan.Revive.Grab.State == store.GrabImportFailed:
		tor.Lines = append(tor.Lines, "release già inviata, con l'import non riuscito: il suo torrent è fra i download; si riprova l'import, senza riscaricare")
	case plan.Revive != nil && plan.Revive.How == requests.ReviveInClient:
		state := fmt.Sprintf("non ancora scaricato (%s)", requests.SizeText(plan.Size))
		if plan.Complete {
			state = fmt.Sprintf("scaricato (%s)", requests.SizeText(plan.Size))
		}
		tor.Lines = append(tor.Lines, "release già inviata e poi sostituita: il suo torrent è ancora fra i download, "+state+"; si riprende quello, senza riscaricare")
		if plan.Revive.Paused {
			tor.Lines = append(tor.Lines, "è fermo: riparte")
		}
	case plan.Revive != nil && plan.Revive.How == requests.ReviveImported:
		tor.Lines = append(tor.Lines, "release già inviata e poi sostituita: il suo torrent non è più fra i download, ma è ancora in libreria; torna «importata», senza rimandarla")
	case !plan.InQBT:
		kind := "magnet"
		if len(plan.Payload.Torrent) > 0 {
			kind = "file .torrent"
		}
		tor.Lines = append(tor.Lines, fmt.Sprintf("non è fra i download: verrà aggiunto (%s)", kind))
		if plan.Revive != nil {
			tor.Lines = append(tor.Lines, "release già inviata e poi sostituita, con il torrent non più fra i download: si rimanda sulla stessa riga")
		}
		if plan.Size > 0 {
			tor.Lines = append(tor.Lines, "dimensione "+requests.SizeText(plan.Size))
		}
	case plan.Manual:
		state := "non ancora scaricato"
		if plan.Complete {
			state = "già scaricato"
		}
		tor.Lines = append(tor.Lines, fmt.Sprintf("aggiunto a mano nel motore, %s (%s): diventa un torrent della richiesta, e da qui lo segue il monitor, che lo importa a download finito", state, requests.SizeText(plan.Size)))
	case plan.Pack:
		state := "non ancora scaricato"
		if plan.Complete {
			state = "già scaricato"
		}
		tor.Lines = append(tor.Lines, fmt.Sprintf("è il pacchetto che la richiesta ha per un'altra stagione, %s (%s): si usa quello, non si scarica niente di nuovo", state, requests.SizeText(plan.Size)))
	case plan.Complete:
		tor.Lines = append(tor.Lines, fmt.Sprintf("già fra i download, scaricato (%s)", requests.SizeText(plan.Size)))
	default:
		tor.Lines = append(tor.Lines, fmt.Sprintf("già fra i download, non ancora scaricato (%s)", requests.SizeText(plan.Size)))
	}
	pt.Sections = append(pt.Sections, tor,
		Section{Title: fmt.Sprintf("Assegnato a: %s", plan.Target)})
	if plan.Inside != nil {
		pt.Sections = append(pt.Sections, insideSection(*plan.Inside))
	}
	pt.Sections = append(pt.Sections,
		Section{Title: fmt.Sprintf("Titolo del download: %s (%s)", plan.Title, plan.Quality)})
	if rep, ok := replacesSection(plan.Request, plan.Replaces); ok {
		pt.Sections = append(pt.Sections, rep)
	}
	pt.Sections = append(pt.Sections, libraryLeavesSections(plan.Replaces)...)
	if len(plan.Imports) > 0 {
		title := "A download finito verrà importato in:"
		if plan.Complete {
			title = "Verrà importato subito in:"
		}
		pt.Sections = append(pt.Sections, fileSection(title, plan.Imports))
	}
	for _, w := range plan.Warnings {
		pt.Sections = append(pt.Sections, Section{Title: "ATTENZIONE: " + w})
	}
	if plan.AddSeason != 0 {
		// First of all: the season enters the request only when this is confirmed.
		pt.Sections = append([]Section{{Title: fmt.Sprintf("Verrà aggiunta la stagione %d a «%s»", plan.AddSeason, NameYear(plan.Request)), Lines: []string{"La stagione entra nella richiesta solo se confermi, insieme al collegamento del torrent; se annulli la richiesta resta com'è."}}}, pt.Sections...)
	}
	if plan.ForTitle != nil {
		// First of all: the request is made only when this is confirmed.
		pt.Sections = append([]Section{{Title: fmt.Sprintf("Verrà creata la richiesta per «%s»", NameYear(plan.Request)), Lines: []string{"La richiesta nasce solo se confermi, insieme al collegamento del torrent; se annulli non resta nulla."}}}, pt.Sections...)
	}
	return pt
}

// DeleteOutcomeText says what a deletion did, one line per thing.
func DeleteOutcomeText(out requests.DeleteOutcome) []string {
	var lines []string
	for _, o := range out.Library {
		switch {
		case o.Err != nil:
			lines = append(lines, fmt.Sprintf("errore con %s: %v", o.Path, o.Err))
		case o.Removed:
			lines = append(lines, "rimosso dalla libreria: "+o.Path)
		}
	}
	for _, p := range out.Junk {
		lines = append(lines, "rimosso anche: "+p)
	}
	for _, l := range out.Leftovers {
		lines = append(lines, fmt.Sprintf("cartella %s non rimossa, restano in cartella: %s", l.Dir, strings.Join(l.Names, ", ")))
	}
	for _, o := range out.Torrents {
		switch {
		case o.Retired:
			lines = append(lines, fmt.Sprintf("%q resta in condivisione fino al rapporto minimo (%s), poi il motore lo toglie", o.Name, RatioText(o.MinRatio)))
		case o.Err != nil:
			lines = append(lines, fmt.Sprintf("errore con il torrent %q: %v", o.Name, o.Err))
		case o.Removed && o.FilesDeleted:
			lines = append(lines, fmt.Sprintf("rimosso %q con i file", o.Name))
		case o.Removed:
			lines = append(lines, fmt.Sprintf("rimosso %q: %s", o.Name, o.Note))
		case o.Remove:
			lines = append(lines, fmt.Sprintf("non rimosso %q: %s", o.Name, o.Note))
		}
	}
	return lines
}

// ReplacedOutcomeLines say what happened to the torrents of the downloads a
// confirmation replaced (an adoption, «Prendi la serie completa»).
func ReplacedOutcomeLines(res requests.AdoptResult) []string {
	var lines []string
	for _, h := range res.Removed {
		lines = append(lines, fmt.Sprintf("Tolto il torrent sostituito %s.", h))
	}
	for _, h := range res.Retired {
		lines = append(lines, fmt.Sprintf("Il torrent sostituito %s resta a seminare fino al minimo di rapporto, poi il motore lo toglie da solo con i file.", h))
	}
	for _, h := range res.Waiting {
		lines = append(lines, fmt.Sprintf("Il torrent sostituito %s resta fermo finché il torrent nuovo riceve i metadati: poi lo toglie il monitor, con i file solo se non sono del nuovo.", h))
	}
	for _, h := range res.WaitingImport {
		lines = append(lines, fmt.Sprintf("Il torrent sostituito %s resta a seminare, e la libreria non è cambiata: cambia solo dopo l'import del torrent nuovo, tutto o niente (se l'import non riesce resta quello di prima).", h))
	}
	for _, h := range res.LeftToMonitor {
		lines = append(lines, fmt.Sprintf("Il torrent sostituito %s lo toglie il monitor al prossimo giro, con i file se non servono ad altri.", h))
	}
	for _, h := range res.Checking {
		lines = append(lines, fmt.Sprintf("Il torrent sostituito %s è in controllo: non si sa ancora se è completo, quindi lo toglie il monitor a controllo finito.", h))
	}
	for _, h := range res.NotRemoved {
		lines = append(lines, fmt.Sprintf("ATTENZIONE: il torrent sostituito %s NON è stato tolto (resta fra gli orfani della pagina Download): toglilo a mano.", h))
	}
	for _, k := range res.FilesKept {
		lines = append(lines, fmt.Sprintf("ATTENZIONE: il torrent sostituito %s è stato tolto, ma i suoi file sono conservati in %s perché %s: toglili a mano se non servono.", k.Hash, k.Path, k.Reason()))
	}
	return lines
}

// AdoptOutcomeText says what an adoption (or the choice of a release) did,
// one line per thing.
func AdoptOutcomeText(plan requests.AdoptPlan, res requests.AdoptResult) []string {
	what := "Torrent adottato"
	if plan.Chosen != nil {
		what = "Release scelta"
		if plan.Revive != nil {
			what = "Release ripresa"
		}
	}
	lines := []string{fmt.Sprintf("%s: %s (%s).", what, plan.Title, plan.Target)}
	lines = append(lines, ReplacedOutcomeLines(res)...)
	if res.Check != nil && res.Check.Action != "" {
		lines = append(lines, fmt.Sprintf("Stato: %s.", res.Check.Action))
	} else {
		lines = append(lines, "Il monitor lo seguirà dal prossimo giro.")
	}
	if res.Grab.Note != "" && res.Imported {
		lines = append(lines, "Import: "+res.Grab.Note)
	}
	return lines
}
