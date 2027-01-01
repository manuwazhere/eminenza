package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// orphanTTL is how long the list of orphans, with the suggestions, is kept.
// The suggestions ask TMDB, so they are made when the page is opened and not
// before, and a page opened again at once does not ask again.
const orphanTTL = 30 * time.Second

type orphanCache struct {
	mu   sync.Mutex
	at   time.Time
	data []requests.Orphan
	gen  int // bumped by forgetOrphans: a list read before it is not kept
}

// orphanCountTTL is how long the number of orphans, which marks the gear of
// the header on every page, is kept. It asks qBittorrent only (no TMDB).
const orphanCountTTL = time.Minute

type orphanCount struct {
	mu sync.Mutex
	at time.Time
	n  int
}

// orphanLister is what the header needs to know whether there are orphans.
// An Adopter that cannot tell leaves the gear without the dot.
type orphanLister interface {
	OrphanTorrents(ctx context.Context) ([]download.Torrent, error)
}

// The service of the server is found by a type assertion: a change of its
// method would silently take the dot away.
var _ orphanLister = (*requests.Service)(nil)

// orphanSuggester is what the page needs to suggest a title for the
// torrents of the engine that belong to no request (*requests.Service does
// it). An Adopter that cannot leaves them without suggestion.
type orphanSuggester interface {
	Suggest(ctx context.Context, ts requests.TitleSearcher, orphans []download.Torrent) ([]requests.Orphan, error)
}

var _ orphanSuggester = (*requests.Service)(nil)

type orphanCand struct {
	Label string
	Href  string
}

type orphanRow struct {
	Name    string
	Hash    string
	Size    string
	Percent int
	Note    string

	// Manual: added by hand (embedded engine); it has no suggestion, only
	// the way to a title. Blocked: invalid or in conflict, it can only be
	// removed. RemoveHref is where «Rimuovi» goes: for a torrent added by
	// hand the plan of the Download section (RemoveAs, with the role).
	Manual, Blocked bool
	RemoveHref      string
	LinkHref        string

	// A suggestion: a title that fits, with its request if there is one.
	Match     bool
	Title     string
	IsShow    bool
	Kind      string
	TMDBID    int
	RequestID int64
	Target    string // what the name says it holds, in Italian
	Direct    bool   // the target is known: one button gives the plan
	Tipo      string
	Season    int
	Episodes  string
	Cands     []orphanCand
}

type orphansPage struct {
	base
	Rows   []orphanRow
	Failed string
	At     string
	// CanRemove: each orphan of the requests has «Rimuovi». Engine: the
	// list is that of the engine, with the torrents added by hand, each
	// with «Collega a un titolo».
	CanRemove, Engine bool
}

// orphans lists the torrents that no request has: with qBittorrent the ones
// of our category; with the embedded engine all of its torrents but the ones
// that are going away, the ones added by hand included. The suggestions
// come from TMDB, and only from here: nothing is searched or linked by
// itself.
func (s *Server) orphans(w http.ResponseWriter, r *http.Request) {
	pg := orphansPage{base: base{Title: "Torrent orfani", Root: root(r), Nav: "orfani"}}
	ad, ok := s.adopter(w, r)
	if !ok {
		return
	}
	data, err := s.orphanList(r.Context(), ad)
	if err != nil {
		msg, _ := userMessage(err)
		s.log.Warn("orphans not read", "err", err)
		pg.Failed = "Non riesco a leggere i torrent " + download.From(s.opt.Torrents) + ": " + msg
		s.render(w, http.StatusOK, "orphans", "", pg)
		return
	}
	pg.At = view.ClockText(s.orph.at, s.opt.Now())
	_, pg.CanRemove = s.opt.Adopter.(orphanActor)
	pg.Engine = s.opt.Downloads != nil
	for _, o := range data {
		row := orphanRowOf(o)
		if pg.Engine {
			s.engineRow(&row, o.Torrent)
		}
		pg.Rows = append(pg.Rows, row)
	}
	s.render(w, http.StatusOK, "orphans", "", pg)
}

func (s *Server) orphanList(ctx context.Context, ad Adopter) ([]requests.Orphan, error) {
	s.orph.mu.Lock()
	if s.orph.data != nil && s.opt.Now().Sub(s.orph.at) < orphanTTL {
		data := s.orph.data
		s.orph.mu.Unlock()
		return data, nil
	}
	gen := s.orph.gen
	s.orph.mu.Unlock()
	// The reads (the engine, TMDB, qBittorrent) are made without the mutex of
	// the cache: it is held only to look at it and to fill it.
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	var data []requests.Orphan
	var err error
	if s.opt.Downloads != nil {
		data, err = s.engineOrphans(ctx, ad)
	} else {
		data, err = ad.Orphans(ctx, s.opt.TMDB)
	}
	if err != nil {
		return nil, err
	}
	if data == nil {
		data = []requests.Orphan{}
	}
	s.orph.mu.Lock()
	defer s.orph.mu.Unlock()
	if s.orph.gen == gen {
		s.orph.data, s.orph.at = data, s.opt.Now()
	}
	return data, nil
}

// engineOrphans lists the torrents of the engine that no request has: the
// ones added by hand and the ones of the requests left without request, not
// the ones going away (retiring). Only the second kind, and only when they
// can be linked, gets a suggestion from TMDB: the page does not search for
// each torrent added by hand.
func (s *Server) engineOrphans(ctx context.Context, ad Adopter) ([]requests.Orphan, error) {
	items, err := s.dlSnap.get(ctx, s.opt.Downloads.Items, true)
	if err != nil {
		return nil, err
	}
	var out []requests.Orphan
	var managed []download.Torrent
	for _, it := range items {
		t := it.T
		if it.RequestID != 0 || t.Role == download.RoleRetiring || !download.ValidHash(t.Hash) {
			continue
		}
		out = append(out, requests.Orphan{Torrent: t})
		if t.Role == download.RoleManaged && !t.Invalid && !t.Conflict {
			managed = append(managed, t)
		}
	}
	if su, ok := ad.(orphanSuggester); ok && len(managed) > 0 {
		sug, err := su.Suggest(ctx, s.opt.TMDB, managed)
		if err != nil {
			return nil, err
		}
		for _, o := range sug {
			if i := slices.IndexFunc(out, func(x requests.Orphan) bool { return x.Torrent.Hash == o.Torrent.Hash }); i >= 0 {
				out[i].Suggestion = o.Suggestion
			}
		}
	}
	slices.SortStableFunc(out, func(a, b requests.Orphan) int {
		return strings.Compare(strings.ToLower(a.Torrent.Name), strings.ToLower(b.Torrent.Name))
	})
	return out, nil
}

// engineRow adds to the row of a torrent of the engine what the page says
// of it and where its buttons go.
func (s *Server) engineRow(row *orphanRow, t download.Torrent) {
	row.Manual = t.Role == download.RoleManual
	row.Blocked = t.Invalid || t.Conflict
	var notes []string
	switch {
	case t.Invalid:
		notes = append(notes, "i suoi file finirebbero fuori dalla cartella dei download: non si può collegare, solo rimuovere")
	case t.Conflict:
		notes = append(notes, "i suoi file finirebbero su quelli di un altro torrent: non si può collegare, solo rimuovere")
	case t.Checking:
		notes = append(notes, "in controllo")
	}
	if row.Note != "" {
		notes = append(notes, row.Note)
	}
	row.Note = strings.Join(notes, " · ")
	if row.Blocked {
		// Nothing to link: no suggestion either.
		row.Match, row.Direct, row.Cands = false, false, nil
	} else {
		row.LinkHref = "orfani/" + t.Hash + "/collega"
	}
	if row.Manual {
		row.RemoveHref = "download/elimina?" + url.Values{"h": {t.Hash}}.Encode()
	} else {
		row.RemoveHref = "orfani/" + t.Hash + "/rimuovi"
	}
}

func orphanRowOf(o requests.Orphan) orphanRow {
	t, sg := o.Torrent, o.Suggestion
	row := orphanRow{Name: t.Name, Hash: t.Hash, Size: requests.SizeText(t.Size), Percent: view.Percent(t.Progress), Note: sg.Note}
	for _, c := range sg.Candidates {
		row.Cands = append(row.Cands, orphanCand{Label: c.String(), Href: fmt.Sprintf("titolo/%s/%d", c.Kind, c.TMDBID)})
	}
	if sg.Match == nil {
		return row
	}
	m := sg.Match
	row.Match, row.Title, row.IsShow, row.Kind, row.TMDBID = true, m.Title, m.Kind == tmdb.KindShow, string(m.Kind), m.TMDBID
	if m.Year > 0 {
		row.Title += fmt.Sprintf(" (%d)", m.Year)
	}
	if sg.Request != nil {
		row.RequestID = sg.Request.ID
	}
	switch {
	case !row.IsShow:
		row.Direct, row.Tipo = true, "nome"
	case sg.Target != nil:
		row.Direct, row.Target, row.Season = true, sg.Target.String(), sg.Target.Season
		if sg.Target.Pack() {
			row.Tipo = "stagione"
		} else {
			row.Tipo = "episodi"
			if sg.Target.IsSpecial() {
				row.Tipo = "speciali"
			}
			var eps []string
			for _, e := range sg.Target.Episodes {
				eps = append(eps, fmt.Sprint(e))
			}
			row.Episodes = strings.Join(eps, ",")
		}
	}
	return row
}

// orphanDot answers the small piece that the header loads after the page:
// the dot on «Orfani» in the menu of the gear when there are orphan
// torrents. With nothing to show (no orphans, no qBittorrent, or an error)
// it answers 204 and the header stays as it is.
func (s *Server) orphanDot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.orphansWaiting(r.Context()) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<span class="navdot" aria-hidden="true"></span><span class="sr">Ci sono torrent orfani</span>`)
}

// gearDot is the one dot on the gear: there are orphan torrents, updates of
// the catalog waiting, or both (message 480: «Indexers» is in the menu of
// the gear, and each entry of the menu has its own dot). With nothing to
// show it answers 204 and the header stays as it is.
func (s *Server) gearDot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var what []string
	if s.orphansWaiting(r.Context()) {
		what = append(what, "Ci sono torrent orfani")
	}
	if n := s.indexerUpdatesWaiting(r.Context()); n > 0 {
		what = append(what, fmt.Sprintf("%d %s del catalogo in attesa", n, view.Plural(n, "aggiornamento", "aggiornamenti")))
	}
	if len(what) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<span class="geardot" aria-hidden="true"></span><span class="sr">%s</span>`, html.EscapeString(strings.Join(what, "; ")))
}

// orphansWaiting tells whether there are orphan torrents; an error (logged)
// counts as none.
func (s *Server) orphansWaiting(ctx context.Context) bool {
	n, err := s.orphanTotal(ctx)
	if err != nil {
		s.log.Debug("orphans not counted", "err", err)
		return false
	}
	return n > 0
}

func (s *Server) orphanTotal(ctx context.Context) (int, error) {
	l, ok := s.opt.Adopter.(orphanLister)
	if !ok {
		return 0, nil
	}
	s.orphN.mu.Lock()
	defer s.orphN.mu.Unlock()
	if !s.orphN.at.IsZero() && s.opt.Now().Sub(s.orphN.at) < orphanCountTTL {
		return s.orphN.n, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := l.OrphanTorrents(ctx)
	if err != nil {
		return 0, err
	}
	s.orphN.n, s.orphN.at = len(list), s.opt.Now()
	return len(list), nil
}
