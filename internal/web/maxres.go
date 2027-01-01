package web

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// overMax is a saved list with the maximum resolution of now (message 593):
// what a search made before it changed accepted is yellow, as from a new one.
func (s *Server) overMax(ctx context.Context, found []store.FoundRelease, req store.Request) ([]store.FoundRelease, error) {
	most, err := s.maxResolution(ctx, req.Kind == string(tmdb.KindShow))
	if req.Quality > 0 {
		most = req.Quality // the one of the title (requests.maxFor)
	}
	return requests.ByTier(requests.OverMax(found, most, req), req.Quality), err
}

// maxResolution is the most taken by itself for a movie or a show; 0 without
// the settings.
func (s *Server) maxResolution(ctx context.Context, show bool) (int, error) {
	if s.opt.Settings == nil {
		return 0, nil
	}
	db, err := s.opt.Settings.Settings(ctx)
	if err != nil {
		return 0, err
	}
	return s.opt.Settings.Environment().MaxResolution(db, show), nil
}

// aboveMax is a download that stays above a maximum just saved.
type aboveMax struct{ Name, Href, What string }

// keptAbove are the downloads under way above the maximum of a kind just saved
// (its name in the address after a save): they stay as they are, and the page
// says so. Only told: nothing is removed nor searched.
func (s *Server) keptAbove(ctx context.Context, q url.Values) ([]aboveMax, error) {
	saved := strings.Split(q.Get("salvato"), ",")
	most := map[string]int{}
	for kind, key := range map[tmdb.Kind]string{tmdb.KindMovie: "MAX_RESOLUTION_MOVIES", tmdb.KindShow: "MAX_RESOLUTION_TV"} {
		if !slices.Contains(saved, key) {
			continue
		}
		n, err := s.maxResolution(ctx, kind == tmdb.KindShow)
		if err != nil {
			return nil, err
		}
		most[string(kind)] = n
	}
	if len(most) == 0 {
		return nil, nil
	}
	reqs, err := s.opt.Store.Requests(ctx)
	if err != nil {
		return nil, err
	}
	live := s.live.Get(ctx).Torrents
	var out []aboveMax
	for _, req := range reqs {
		n := most[req.Kind]
		if n == 0 {
			continue
		}
		grabs, err := s.opt.Store.Grabs(ctx, req.ID)
		if err != nil {
			return nil, err
		}
		for _, g := range grabs {
			res := release.Parse(g.Title).Quality.Resolution
			if !slices.Contains([]store.GrabState{store.GrabDownloading, store.GrabStalled, store.GrabCompleted, store.GrabHeld}, g.State) || res <= n {
				continue
			}
			state := view.GrabStateLabel(g.State)
			if slices.ContainsFunc(live, func(t download.Torrent) bool {
				return t.State == download.StatePaused && slices.ContainsFunc(t.IDs(), func(id string) bool { return slices.Contains(g.IDs(), strings.ToLower(id)) })
			}) {
				state = "in pausa"
			}
			a := aboveMax{Name: req.Title, Href: backOf(req), What: fmt.Sprintf("(%dp, %s)", res, state)}
			if req.Kind == string(tmdb.KindShow) {
				a.Name += fmt.Sprintf(", stagione %d", g.Season)
				if g.Episode != 0 {
					a.Name += fmt.Sprintf(", puntata %d", g.Episode)
				}
			}
			out = append(out, a)
		}
	}
	return out, nil
}
