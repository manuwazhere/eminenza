package web

import (
	"context"
	"fmt"
	"net/http"
	"regexp"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// listLength is how many titles the row «La tua lista» of the home has.
const listLength = 20

// listedSet says which titles are on the list, by badgeKey. A list that
// cannot be read is empty.
func (s *Server) listedSet(ctx context.Context) map[string]bool {
	items, err := s.opt.Store.Watchlist(ctx)
	if err != nil {
		s.log.Warn("watchlist not read", "err", err)
		return nil
	}
	out := make(map[string]bool, len(items))
	for _, it := range items {
		out[badgeKey(it.Kind, it.TMDBID)] = true
	}
	return out
}

// listCards is the list as cards, with the badge of the titles that are
// requested: a title on the list that is requested stays on it.
func (s *Server) listCards(ctx context.Context, limit int, skipRequested bool) ([]listCard, int, error) {
	items, err := s.opt.Store.Watchlist(ctx)
	if err != nil {
		return nil, 0, err
	}
	var badges map[string]view.Badge
	if l, lerr := s.list(ctx); lerr == nil {
		badges = badgeMap(l)
	}
	var out []listCard
	ask := s.askButton(ctx)
	for _, it := range items {
		if limit > 0 && len(out) >= limit {
			break
		}
		if _, requested := badges[badgeKey(it.Kind, it.TMDBID)]; requested && skipRequested {
			continue // on the rows of the requests already: a title is on the home once
		}
		c := card{Kind: tmdb.Kind(it.Kind), ID: it.TMDBID, Title: it.Title, Year: it.Year, Poster: it.PosterPath, Listed: true, Unlist: true}
		b, requested := badges[badgeKey(it.Kind, it.TMDBID)]
		if requested {
			c.Badge = &b
		}
		out = append(out, listCard{card: c, Ask: !requested, Movie: it.Kind == string(tmdb.KindMovie), AskButton: ask})
	}
	return out, len(items), nil
}

// listCard is a title of the list, with the way to request it when it is not
// requested yet: a movie by a button right there, a show on its page, where
// the seasons are chosen.
type listCard struct {
	card
	Ask       bool
	Movie     bool
	AskButton view.AskButton // the button
}

type listPage struct {
	base
	Cards []listCard
}

// watchList is the page of the list.
func (s *Server) watchList(w http.ResponseWriter, r *http.Request) {
	cards, _, err := s.listCards(r.Context(), 0, false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "list", "", listPage{base: base{Title: "La tua lista", Root: root(r), Nav: "lista"}, Cards: cards})
}

// backPath is the only places a form may send the person back to.
var backPath = regexp.MustCompile(`^(persone/[0-9]+|lista)$`)

// listChange puts a title on the list or takes it off. The star and the
// button of the title page ask by htmx and get back the new state; without
// scripts the form goes back to the page of the title.
func (s *Server) listChange(add bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		kind, id, ok := s.titleParams(w, r)
		if !ok {
			return
		}
		if err := r.ParseForm(); err != nil {
			s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
			return
		}
		ctx := r.Context()
		var title string
		if add {
			it, err := s.watchItem(ctx, kind, id)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			if err := s.opt.Store.WatchlistAdd(ctx, it); err != nil {
				s.fail(w, r, err)
				return
			}
			title = it.Title
		} else {
			if err := s.opt.Store.WatchlistRemove(ctx, string(kind), id); err != nil {
				s.fail(w, r, err)
				return
			}
		}
		if isHTMX(r) {
			s.listFragment(w, r, kind, id, add, title)
			return
		}
		to := fmt.Sprintf("titolo/%s/%d", kind, id)
		if back := r.PostForm.Get("torna"); backPath.MatchString(back) {
			to = back
		}
		redirect(w, r, to)
	}
}

// watchItem reads what the list keeps of a title from TMDB.
func (s *Server) watchItem(ctx context.Context, kind tmdb.Kind, id int) (store.WatchItem, error) {
	it := store.WatchItem{Kind: string(kind), TMDBID: id}
	if kind == tmdb.KindMovie {
		m, err := s.opt.TMDB.Movie(ctx, id)
		if err != nil {
			return it, err
		}
		it.Title, it.Year, it.PosterPath = m.Title, m.Year, m.PosterPath
		return it, nil
	}
	sh, err := s.opt.TMDB.Show(ctx, id)
	if err != nil {
		return it, err
	}
	it.Title, it.Year, it.PosterPath = sh.Title, sh.Year, sh.PosterPath
	return it, nil
}

// listFragment answers htmx with the control in its new state: the star of a
// card, or the button of the title page. On the page of the list, taking a
// title off takes its card off the page.
func (s *Server) listFragment(w http.ResponseWriter, r *http.Request, kind tmdb.Kind, id int, listed bool, title string) {
	if title == "" {
		title = r.PostForm.Get("titolo")
	}
	switch {
	case r.PostForm.Get("forma") == "bottone":
		s.render(w, http.StatusOK, "star", "listform", card{Kind: kind, ID: id, Title: title, Listed: listed, OOB: true})
	case r.PostForm.Get("ritira") != "" && !listed:
		w.WriteHeader(http.StatusOK) // the card goes: the star is swapped for nothing
	default:
		s.render(w, http.StatusOK, "star", "star", card{Kind: kind, ID: id, Title: title, Listed: listed, Unlist: r.PostForm.Get("ritira") != ""})
	}
}
