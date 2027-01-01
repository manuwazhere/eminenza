package view

import (
	"fmt"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// RefillPart is a line of the plan of «Riscarica quello che manca», and the
// titles it is about.
type RefillPart struct {
	Text  string
	Names []string
}

// Open reports whether the titles are few enough to be shown at once.
func (p RefillPart) Open() bool { return shortList(len(p.Names)) }

func shortList(n int) bool { return n <= 5 }

// RefillLine is a title and what is said of it.
type RefillLine struct{ Title, Text string }

// RefillRoom is what comes, against the room there is.
type RefillRoom struct{ Name, Value string }

// Refill is that plan in words (message 691, B).
type Refill struct {
	Head     string
	Whole    bool // nothing is missing
	Parts    []RefillPart
	Room     []RefillRoom
	Notes    []string
	Left     []RefillLine // left alone, and why
	LeftHead string
	Going    []RefillLine // confirmed before and not done yet
	Blocked  string       // why it cannot start
	Ask      string       // what the person has to say yes to besides
	Token    string
	Do       bool // there is something to confirm
	Download bool // something is downloaded or searched, not only linked
}

// LeftOpen reports whether those left alone are shown at once.
func (r Refill) LeftOpen() bool { return shortList(len(r.Left)) }

// GoingOpen is the same of those confirmed before.
func (r Refill) GoingOpen() bool { return shortList(len(r.Going)) }

// RefillOf puts p in words.
func RefillOf(p requests.RefillPlan) Refill {
	r := Refill{Blocked: p.Blocked, Token: p.Token, Do: !p.Nothing(), Download: p.Fetch+p.Search > 0}
	if r.Blocked == "" {
		r.Ask = p.Ask
	}
	files, missing := 0, 0 // of the library
	for _, f := range p.Folders {
		if f.Key != requests.FolderDownloads {
			files, missing = files+f.Files, missing+f.Missing
		}
	}
	titles := map[int64]bool{}
	waits, goes := 0, 0 // of the torrents downloaded again, without sources
	names := map[requests.RefillKind][]string{}
	for _, t := range p.Titles {
		titles[t.RequestID] = true
		name := t.Title
		switch {
		case t.Kind == requests.RefillFetch && t.Bytes > 0:
			name += " (" + KeepUnits(sizeOf(t.Bytes)) + ")"
		case t.Chosen && t.ByHand:
			name += " (la release l'avevi scelta tu; da cercare a mano)"
		case t.Chosen:
			name += " (la release l'avevi scelta tu: se ne cerca un'altra)"
		case t.ByHand:
			name += " (da cercare a mano)"
		case t.Choose && p.Choose < p.Search:
			name += " (da scegliere)"
		}
		if t.Kind == requests.RefillFetch {
			if t.Waits {
				name += " (resta ad aspettare)"
				waits++
			} else {
				goes++
			}
		}
		names[t.Kind] = append(names[t.Kind], name)
	}
	switch {
	case r.Do && missing > p.Files:
		r.Head = fmt.Sprintf("Mancano %d file. Per %d, di %s, si può fare qualcosa.", missing, p.Files, count(len(titles), "titolo", "titoli"))
	case r.Do:
		r.Head = fmt.Sprintf("%s %d file di %s.", Plural(p.Files, "Manca", "Mancano"), p.Files, count(len(titles), "titolo", "titoli"))
	case missing == 0 && files == 0:
		r.Head, r.Whole = "In libreria non c'è ancora nessun file.", true
	case missing == 0 && files == 1:
		r.Head, r.Whole = "✓ L'unico file della libreria c'è.", true
	case missing == 0:
		r.Head, r.Whole = fmt.Sprintf("✓ I %d file della libreria ci sono tutti.", files), true
	case len(p.Going) > 0:
		r.Head = fmt.Sprintf("%s %d file. Non c'è altro da confermare.", Plural(missing, "Manca", "Mancano"), missing)
	default:
		r.Head = fmt.Sprintf("%s %d file, ma da qui non si può fare niente.", Plural(missing, "Manca", "Mancano"), missing)
	}
	part := func(n int, kind requests.RefillKind, text string) {
		if n > 0 {
			r.Parts = append(r.Parts, RefillPart{count(n, "titolo", "titoli") + ": " + text, names[kind]})
		}
	}
	part(p.Link, requests.RefillLink, "il file c'è ancora fra i download. Torna in libreria senza scaricare niente.")
	part(p.Fetch, requests.RefillFetch, "si riscarica lo stesso torrent, poi il file torna in libreria.")
	search := "il torrent non c'è più. Si cerca una release nuova, pochi titoli per volta."
	switch {
	case p.Choose > 0 && p.Choose == p.Search:
		search = "il torrent non c'è più. " + Plural(p.Choose, "Va", "Vanno") + " in «Da scegliere»: la release la scegli tu."
	case p.Choose > 0:
		search += fmt.Sprintf(" %d %s in «Da scegliere»: la release la scegli tu.", p.Choose, Plural(p.Choose, "va", "vanno"))
	}
	part(p.Search, requests.RefillSearch, search)
	if p.Fetch > 0 {
		r.Room = append(r.Room, RefillRoom{"Da riscaricare", sizeOf(p.Bytes)})
	}
	if p.Search > 0 {
		r.Room = append(r.Room, RefillRoom{"Da cercare di nuovo", "circa " + sizeOf(p.SearchBytes)})
	}
	if len(r.Room) > 0 {
		free := "non si sa"
		if !p.FreeUnknown {
			free = sizeOf(p.Free)
		}
		r.Room = append(r.Room, RefillRoom{"Spazio libero", free})
	}
	switch {
	case goes > 0 && waits > 0:
		r.Notes = append(r.Notes, "Se per "+DurationText(p.StallAfter)+" nessuno ha più il torrent, si cerca un'altra release. Dove c'è scritto «resta ad aspettare» no.")
	case goes > 0:
		r.Notes = append(r.Notes, "Se per "+DurationText(p.StallAfter)+" nessuno ha più il torrent, si cerca un'altra release.")
	case waits > 0:
		r.Notes = append(r.Notes, "Se nessuno ha più il torrent, non si cerca un'altra release: si resta ad aspettare.")
	}
	r.Notes = append(r.Notes, p.Warnings...)
	if p.OnlyDownloads > 0 {
		r.Notes = append(r.Notes, count(p.OnlyDownloads, "titolo è in libreria e manca", "titoli sono in libreria e mancano")+" solo fra i download: si "+
			Plural(p.OnlyDownloads, "vede", "vedono")+" lo stesso, quindi non si riscarica niente.")
	}
	for _, l := range p.Left {
		r.Left = append(r.Left, RefillLine{l.Title, l.Why})
	}
	r.LeftHead = count(len(r.Left), "resta com'è", "restano come sono")
	for _, g := range p.Going {
		text := g.Note
		if text == "" {
			text = map[requests.RefillKind]string{requests.RefillLink: "torna in libreria", requests.RefillFetch: "si riscarica", requests.RefillSearch: "si cerca di nuovo"}[g.Kind]
		}
		r.Going = append(r.Going, RefillLine{g.Title, text})
	}
	return r
}

func sizeOf(n int64) string {
	if n > 0 && n < 1<<20 {
		return "meno di 1 MiB"
	}
	return requests.SizeText(n)
}
