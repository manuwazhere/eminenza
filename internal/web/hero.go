package web

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// heroTimeout is how long the home waits for TMDB to pick the title of the
// hero before it shows the gradient instead.
const heroTimeout = 4 * time.Second

// heroData is a title of the hero. The names of the fields that the trailer
// window uses (Name, Backdrop, Trailer, TrailerKey) are those of the page of
// a title, so that it is the same window.
type heroData struct {
	Fallback   bool // TMDB did not answer, or had nothing: a gradient
	Kind       tmdb.Kind
	ID         int
	Name       string
	Year       int
	Overview   string
	Backdrop   string // the wide picture: one with no writing on it when TMDB has one
	Poster     string // for a phone, which has no room for a wide picture
	Trailer    string
	TrailerKey string
	Requested  *view.Badge
	AskButton  view.AskButton // the button that requests it
	Number     int            // 1 for the first title, as people count
	Total      int            // how many titles the hero turns through
}

// heroPage is what the hero is made of: the first title is in the page, the
// others are sent with it and shown by the script when it is their turn.
type heroPage struct {
	Fallback bool
	Slides   []heroData
}

// homeHero answers with the hero: some of the trending titles, which one
// comes first depends on the seed of the load of the home (a different one
// each time). It is asked for by the home when it loads, so that the page
// does not wait for TMDB.
func (s *Server) homeHero(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), heroTimeout)
	defer cancel()
	cc := s.cardCtx(ctx)
	cands, err := s.heroCandidates(ctx, cc)
	picked := heroOf(cands, seedOf(r))
	if err != nil || len(picked) == 0 {
		if err != nil {
			s.log.Warn("hero not read", "err", err)
		}
		s.render(w, http.StatusOK, "rows", "hero", heroPage{Fallback: true})
		return
	}
	ask := s.askButton(ctx)
	pg := heroPage{Slides: make([]heroData, len(picked))}
	var wg sync.WaitGroup
	for i, res := range picked {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pg.Slides[i] = s.heroSlide(ctx, cc, res, i+1, len(picked))
			pg.Slides[i].AskButton = ask
		}()
	}
	wg.Wait()
	s.render(w, http.StatusOK, "rows", "hero", pg)
}

// heroSlide reads what a title of the hero needs besides the trending list:
// the trailer and a picture with no writing on it, asked for together.
func (s *Server) heroSlide(ctx context.Context, cc cardCtx, res tmdb.SearchResult, number, total int) heroData {
	h := heroData{Kind: res.Kind, ID: res.ID, Name: res.Title, Year: res.Year, Overview: res.Overview, Backdrop: res.BackdropPath, Poster: res.PosterPath, Number: number, Total: total}
	if b, ok := cc.Badges[badgeKey(string(res.Kind), res.ID)]; ok {
		h.Requested = &b
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if videos, err := s.opt.TMDB.Videos(ctx, res.Kind, res.ID); err == nil {
			if v, ok := tmdb.Trailer(videos, s.opt.TMDB.Language()); ok {
				h.Trailer = v.URL()
				if youtubeKey.MatchString(v.Key) {
					h.TrailerKey = v.Key
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		// A picture with no writing on it, the most voted; the main one has the title written on it often.
		if images, err := s.opt.TMDB.Backdrops(ctx, res.Kind, res.ID); err == nil {
			if best, ok := tmdb.BestBackdrop(images); ok {
				h.Backdrop = best.FilePath
			}
		}
	}()
	wg.Wait()
	return h
}
