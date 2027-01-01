package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// listOnlyField goes with «Rifai la ricerca» when the page says that it sends
// nothing: the page may be of before the choice went back to the program.
const listOnlyField = "soloelenco"

// researchRelease is «Rifai la ricerca» of the page «Release trovate» (D51):
// it starts, in the background and with the job and the lock of the request
// as «Cerca ora» does, the search again of the open entry of the page. An
// entry with a release taken only gets its list updated; one never sent has
// its best release sent. The answer is the page, which waits for the end of
// the search by itself (releaseTabsFragment).
func (s *Server) researchRelease(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	season, serr := strconv.Atoi(r.PostForm.Get("stagione"))
	episode, eerr := strconv.Atoi(r.PostForm.Get("episodio"))
	if serr != nil || eerr != nil || season < 0 || episode < 0 {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	req, err := s.opt.Store.Request(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.canSearch() {
		s.failWith(w, r, http.StatusServiceUnavailable, "Prowlarr non è configurato: non si può cercare.")
		return
	}
	name := "Film"
	if req.Kind == string(tmdb.KindShow) {
		name = view.ScheduleItemName(req, season, episode)
	}
	key := itemKey{season, episode}
	if req.Kind == string(tmdb.KindShow) && season == 0 && episode > 0 {
		// A special is searched in «Cerca torrent», never from here.
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	s.startResearch(id, key, name, req.ByHand, r.PostForm.Get(listOnlyField) != "")
	to := fmt.Sprintf("richieste/%d/release?stagione=%d&episodio=%d", id, season, episode) + relSortQuery(releaseSortOf(r))
	redirect(w, r, to)
}

// startResearch searches again, in the background, for one entry of a request
// (Searcher.Research): «Rifai la ricerca», and «Cerca ora» of a movie already
// taken, which only gets its list updated (listOnly: whatever it is by now).
func (s *Server) startResearch(id int64, key itemKey, name string, byHand, listOnly bool) {
	how := summaryOf{auto: s.opt.Config.Scheduler, byHand: byHand}
	s.startSearchFor(id, &key, func(ctx context.Context) searchEnd {
		res, err := s.opt.Searcher.Research(ctx, id, key.s, key.e, listOnly)
		if errors.Is(err, requests.ErrSearchStopped) {
			s.log.Info("search again of an entry stopped by a delete of the request", "request", id, "season", key.s, "episode", key.e)
			return searchEnd{stopped: true, sent: sentOf(res.Result)}
		}
		if err != nil {
			msg, _ := userMessage(err)
			s.log.Warn("search again of an entry failed", "request", id, "season", key.s, "episode", key.e, "err", err)
			return searchEnd{summary: researchFailed(name, msg)}
		}
		return searchEnd{summary: researchSummary(name, res, how), ok: true}
	})
}

// researchFailed says that the search again could not be done and that the
// saved list is the one before.
func researchFailed(name, msg string) string {
	return fmt.Sprintf("%s: ricerca non riuscita. %s L'elenco resta quello dell'ultima ricerca.", name, strings.TrimSuffix(msg, ".")+".")
}

// researchSummary says in a sentence what the search again of an entry did.
func researchSummary(name string, res requests.ResearchResult, how summaryOf) string {
	switch {
	case res.ListOnly:
		return fmt.Sprintf("%s: elenco aggiornato, %d %s (%d %s). Non è stato inviato né sostituito nulla.", name,
			res.Found, plural(res.Found, "release trovata", "release trovate"), res.Accepted, plural(res.Accepted, "accettata", "accettate"))
	case res.Covered:
		return name + ": nel frattempo un download ha coperto la voce, non è stato inviato nulla."
	}
	return name + ": " + searchSummary(res.Result, how)
}

// researchState is what the page of the releases says of the search again of
// its open entry: the last search of the request, if it was one for this
// entry.
func (s *Server) researchState(id int64, cur itemKey) *jobView {
	jb, ok := s.jobs.get(id)
	if !ok || jb.item == nil || *jb.item != cur {
		return nil
	}
	v := &jobView{Running: jb.State == jobRunning, Failed: jb.State == jobFailed, Summary: jb.Summary}
	if !jb.Finished.IsZero() {
		v.At = view.SearchHeading(jb.Finished, s.opt.Now())
	}
	return v
}

// entryTaken reports whether a release was already taken for the entry cur
// of the request (requests.EntryTaken), from the store.
func (s *Server) entryTaken(ctx context.Context, items []store.Item, grabs []store.Grab, id int64, cur itemKey) (bool, error) {
	imports, err := s.opt.Store.Imports(ctx, id)
	if err != nil {
		return false, err
	}
	return requests.EntryTaken(items, grabs, imports, cur.s, cur.e), nil
}
