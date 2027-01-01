package view

import (
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/integrated"
)

// UpdateNote is what the row of an indexer says of a newer definition.
type UpdateNote struct {
	Text string
	Tone string // "warn" (waiting), "bad" (unsupported, or an indexer stopped), "" (left as it is)
	Diff bool   // «Vedi differenze»
}

// IndexerUpdateNote says an update in the row of its indexer (message 463,
// decision 4).
func IndexerUpdateNote(u integrated.Update) UpdateNote {
	switch {
	case u.Kind == integrated.UpdateDisk && u.Unsupported != "":
		return UpdateNote{Text: "fermo: il file della definizione è cambiato sul disco e non si usa (" + unsupportedText(u) + ")", Tone: "bad", Diff: u.NewYAML != nil}
	case u.Kind == integrated.UpdateDisk:
		return UpdateNote{Text: "fermo: il file della definizione è cambiato sul disco, da confermare", Tone: "bad", Diff: true}
	case u.Unsupported != "":
		return UpdateNote{Text: "nuova definizione nel catalogo non supportata (" + unsupportedText(u) + "): resta questa", Tone: "bad", Diff: true}
	case u.Ignored:
		return UpdateNote{Text: "versione nuova lasciata com'è", Diff: true}
	}
	return UpdateNote{Text: "aggiornamento disponibile", Tone: "warn", Diff: true}
}

// unsupportedText is why an update cannot be used: what the engine says of the
// definition, or, when that is not the reason (the file is gone, or is of
// another id), the reason itself.
func unsupportedText(u integrated.Update) string {
	if u.Verdict.Tier == "" || u.Verdict.Supported() || u.NewYAML == nil {
		return u.Unsupported
	}
	return CatalogAccess(catalog.Item{Verdict: u.Verdict})
}

// UpdatePage is the page of the differences of an update.
type UpdatePage struct {
	ID       int64
	Name     string
	From, To string // the shas of the plan shown
	Kind     string
	// Domain is what happens to the domain searched, said; DomainChanged
	// puts it in red at the top.
	Domain        string
	DomainChanged bool
	Removed       []string // domains the new definition drops (in red)
	Added         []string
	// NewHosts are the hosts the new definition sends requests to and the one
	// of now does not (in red); Credentials that something of the user goes
	// with them.
	NewHosts    []string
	Credentials bool
	Login       bool
	NeedValues  []string
	Unsupported string // why it cannot be applied ("" when it can)
	Ignorable   bool   // «Lascia com'è» (only a version of the catalog)
	Lines       []DiffLine
	// Action is where the form goes ("" is the update of the indexer ID).
	Action string
}

// IndexerUpdatePage prepares the page of the differences of u.
func IndexerUpdatePage(u integrated.Update) UpdatePage {
	p := UpdatePage{ID: u.Indexer.ID, Name: u.Indexer.Name, From: u.From, To: u.NewSHA, Kind: u.Kind,
		DomainChanged: u.DomainChanged(), Removed: hosts(u.RemovedLinks()), Added: hosts(u.AddedLinks()), Login: u.Login,
		NeedValues: u.NeedValues, NewHosts: u.NewHosts, Credentials: u.Credentials, Ignorable: u.Kind == integrated.UpdateCatalog && u.Unsupported == "" && !u.Ignored,
		Lines: TextDiff(string(u.Indexer.DefYAML), string(u.NewYAML))}
	if u.Unsupported != "" {
		p.Unsupported = unsupportedText(u)
	}
	switch old, nw := host(u.OldBase), host(u.NewBase); {
	case u.Unsupported != "" && nw == "":
		p.Domain = "Dominio di ora: " + old + "."
	case !p.DomainChanged && len(p.NewHosts) > 0:
		p.Domain = "Si continua a cercare su " + old + ", ma la nuova definizione manda richieste anche a host nuovi."
	case !p.DomainChanged:
		p.Domain = "Il dominio resta " + old + "."
	case len(u.OldLinks) > 0 && !slices.Contains(u.NewLinks, u.OldBase):
		p.Domain = fmt.Sprintf("Il dominio di ora, %s, non è più nella definizione: si passa a %s.", old, nw)
	default:
		p.Domain = fmt.Sprintf("Il dominio cambia: da %s a %s (il primo della nuova definizione).", old, nw)
	}
	return p
}

func host(link string) string {
	if u, err := url.Parse(link); err == nil && u.Host != "" {
		return u.Host
	}
	return link
}

func hosts(links []string) []string {
	var out []string
	for _, l := range links {
		out = append(out, host(l))
	}
	return out
}

// CatalogCheckText is the line of the last check of the catalog, for the
// page and for Stato: «controllato alle …, N aggiornamenti in attesa», or
// that the last check failed.
func CatalogCheckText(st integrated.CatalogState, waiting int) (text string, failed bool) {
	if st.CheckedAt.IsZero() {
		text = "non ancora controllato"
	} else {
		text = "controllato " + When(st.CheckedAt)
	}
	if st.Error != "" {
		return CatalogFailedText(st), true
	}
	return fmt.Sprintf("%s, %d %s in attesa", text, waiting, Plural(waiting, "aggiornamento", "aggiornamenti")), false
}

// CatalogFacts is CatalogCheckText for Stato, a fact a line: «catalogo
// aggiornato» or how many updates wait, and when it was checked.
func CatalogFacts(st integrated.CatalogState, waiting int, now time.Time) (facts []string, failed bool) {
	if st.Error != "" {
		return []string{CatalogFailedText(st)}, true
	}
	switch {
	case waiting > 0:
		facts = append(facts, fmt.Sprintf("%d %s in attesa", waiting, Plural(waiting, "aggiornamento", "aggiornamenti")))
	case !st.CheckedAt.IsZero():
		facts = append(facts, "catalogo aggiornato")
	}
	if st.CheckedAt.IsZero() {
		return append(facts, "catalogo non ancora controllato"), false
	}
	return append(facts, "controllato "+MomentText(st.CheckedAt, now)), false
}

// CatalogFailedText is CatalogCheckText of a check that failed: why
// is in the log, since the error can carry the address, a user or a token.
func CatalogFailedText(st integrated.CatalogState) string {
	return "controllato " + When(st.CheckedAt) + ": non riuscito, vedi il log; riprova da solo al prossimo controllo"
}

// AppliedText are the updates applied on their own, the newest first.
func AppliedText(st integrated.CatalogState, since time.Duration, now time.Time) []string {
	var out []string
	for _, a := range st.Applied {
		if since > 0 && now.Sub(a.At) > since {
			continue
		}
		out = append(out, fmt.Sprintf("aggiornata la definizione di %s (%s)", a.Name, When(a.At)))
	}
	return out
}

// OwnRow is an own definition as «Definizioni tue» shows it.
type OwnRow struct {
	ID, Name string
	Access   string // as the catalog says it, or why the file does not read
	Usable   bool   // it can be added
	UsedBy   string // the indexer that uses it
}

// OwnRows prepares the list of «Definizioni tue».
func OwnRows(files []integrated.LocalFile) []OwnRow {
	out := make([]OwnRow, 0, len(files))
	for _, f := range files {
		r := OwnRow{ID: f.ID, Name: f.Name, UsedBy: f.UsedBy}
		if f.Err != "" {
			r.Access = "non si usa: " + f.Err
		} else {
			it := catalog.Item{Verdict: f.Verdict}
			r.Access, r.Usable = CatalogAccess(it), it.Usable()
		}
		if r.Name == "" {
			r.Name = f.ID
		}
		out = append(out, r)
	}
	return out
}
