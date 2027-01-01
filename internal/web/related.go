package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The rows of the page of a title, under the cast: what TMDB recommends to who
// liked it, and for a movie that is in a saga, the rest of the saga. Their
// keys name them, and they have a full page like the rows of the home:
//
//	consigliati-movie-192   the recommendations for a movie (or consigliati-tv-ID)
//	saga-10-192             the saga 10 without the movie 192
const (
	recommendedPrefix = "consigliati-"
	sagaPrefix        = "saga-"
)

func recommendedKey(kind tmdb.Kind, id int) string {
	return fmt.Sprintf("%s%s-%d", recommendedPrefix, kind, id)
}
func sagaKey(collection, movie int) string {
	return fmt.Sprintf("%s%d-%d", sagaPrefix, collection, movie)
}

// relatedSpec makes the row of a key of those above.
func (s *Server) relatedSpec(ctx context.Context, key string) (rowSpec, bool) {
	t := s.opt.TMDB
	if rest, ok := strings.CutPrefix(key, recommendedPrefix); ok {
		kind, idText, ok := strings.Cut(rest, "-")
		k := tmdb.Kind(kind)
		id, err := strconv.Atoi(idText)
		if !ok || !k.Valid() || err != nil || id <= 0 {
			return rowSpec{}, false
		}
		name := "Potrebbe piacerti"
		if title := s.titleName(ctx, k, id); title != "" {
			name += ": " + title
		}
		return rowSpec{Key: key, Title: "Potrebbe piacerti", Name: name, Sorts: []string{sortTMDB, sortVote, sortNewest, sortTitle},
			Page: func(ctx context.Context, page int, _ string) (tmdb.Page, error) {
				return t.RecommendationsPage(ctx, k, id, page)
			}}, true
	}
	rest, ok := strings.CutPrefix(key, sagaPrefix)
	if !ok {
		return rowSpec{}, false
	}
	colText, movieText, ok := strings.Cut(rest, "-")
	col, err1 := strconv.Atoi(colText)
	movie, err2 := strconv.Atoi(movieText)
	if !ok || err1 != nil || err2 != nil || col <= 0 || movie <= 0 {
		return rowSpec{}, false
	}
	name := "Dalla stessa saga"
	if c, err := t.Collection(ctx, col); err == nil && c.Name != "" {
		name += ": " + c.Name
	}
	return rowSpec{Key: key, Title: "Dalla stessa saga", Name: name, Sorts: []string{sortOldest, sortNewest, sortVote, sortTitle},
		Page: func(ctx context.Context, page int, _ string) (tmdb.Page, error) {
			if page > 1 { // a saga is all in one page
				return tmdb.Page{Page: page, TotalPages: 1}, nil
			}
			c, err := t.Collection(ctx, col)
			if err != nil {
				return tmdb.Page{}, err
			}
			var parts []tmdb.SearchResult
			for _, p := range c.Parts {
				if p.ID != movie { // the movie of the page is not "from the same saga"
					parts = append(parts, p)
				}
			}
			return tmdb.Page{Results: parts, Page: 1, TotalPages: 1}, nil
		}}, true
}

// titleName reads the name of a title for the heading of a page; "" when TMDB does not say.
func (s *Server) titleName(ctx context.Context, kind tmdb.Kind, id int) string {
	if kind == tmdb.KindMovie {
		if m, err := s.opt.TMDB.Movie(ctx, id); err == nil {
			return m.Title
		}
		return ""
	}
	if sh, err := s.opt.TMDB.Show(ctx, id); err == nil {
		return sh.Title
	}
	return ""
}

// relatedSlots are the places of the rows of a page of a title: they load by
// themselves when they come into view, so that the page does not wait for them.
func relatedSlots(kind tmdb.Kind, id int, collection tmdb.CollectionRef) []rowData {
	slots := []rowData{{Key: recommendedKey(kind, id), Title: "Potrebbe piacerti"}}
	if kind == tmdb.KindMovie && collection.ID > 0 {
		slots = append([]rowData{{Key: sagaKey(collection.ID, id), Title: "Dalla stessa saga"}}, slots...)
	}
	for i := range slots {
		slots[i].Src = fmt.Sprintf("titolo/%s/%d/riga/%s", kind, id, slots[i].Key)
	}
	return slots
}

// sagaKeys are the title keys of the saga of a movie (all its parts); none for a
// show, a movie in no saga, or when TMDB does not answer (the row then keeps them).
func (s *Server) sagaKeys(ctx context.Context, kind tmdb.Kind, id int) []string {
	if kind != tmdb.KindMovie {
		return nil
	}
	m, err := s.opt.TMDB.Movie(ctx, id)
	if err != nil || m.Collection.ID <= 0 {
		return nil
	}
	c, err := s.opt.TMDB.Collection(ctx, m.Collection.ID)
	if err != nil {
		return nil
	}
	keys := make([]string, 0, len(c.Parts))
	for _, p := range c.Parts {
		keys = append(keys, titleKey(p.Kind, p.ID))
	}
	return keys
}

// relatedRow answers with a row of the page of a title. The title itself is
// never in it; the others are, whether requested or not (they show their state).
func (s *Server) relatedRow(w http.ResponseWriter, r *http.Request) {
	kind, id, ok := s.titleParams(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	key := r.PathValue("key")
	if !strings.HasPrefix(key, recommendedPrefix) && !strings.HasPrefix(key, sagaPrefix) {
		s.failWith(w, r, http.StatusNotFound, "Riga non trovata.")
		return
	}
	spec, ok := s.relatedSpec(ctx, key)
	if !ok {
		s.failWith(w, r, http.StatusNotFound, "Riga non trovata.")
		return
	}
	d := rowData{Key: spec.Key, Title: spec.Title, Src: fmt.Sprintf("titolo/%s/%d/riga/%s", kind, id, spec.Key)}
	cc := s.cardCtx(ctx)
	taken := map[string]bool{titleKey(kind, id): true}
	if strings.HasPrefix(key, recommendedPrefix) {
		// the titles of «Dalla stessa saga» are on the page already: not here too
		for _, k := range s.sagaKeys(ctx, kind, id) {
			taken[k] = true
		}
	}
	results, err := s.takeTitles(ctx, spec, taken)
	if err != nil {
		msg, _ := userMessage(err)
		s.log.Warn("related row failed", "row", spec.Key, "err", err)
		d.Failed = msg
	}
	for _, res := range results {
		d.Cards = append(d.Cards, cardOf(res, cc))
	}
	if err == nil && len(d.Cards) == 0 {
		w.WriteHeader(http.StatusOK) // nothing to recommend: the place of the row goes away
		return
	}
	s.render(w, http.StatusOK, "rows", "showrow", d)
}
