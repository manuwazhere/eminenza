package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// formQuality is the menu «Qualità» of a form that makes a request; auto when
// the form does not have it. ok is false when the answer is already written.
func (s *Server) formQuality(w http.ResponseWriter, r *http.Request) (quality int, ok bool) {
	q, err := scoring.ParseQuality(r.PostFormValue("qualita"))
	if err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Qualità non valida.")
		return 0, false
	}
	return q, true
}

// titleQuality saves the quality of a title that has its request (message
// 654): nothing is searched, replaced or stopped for it. Before the request the
// menu goes with «Richiedi» and «Segui», and this makes none.
func (s *Server) titleQuality(w http.ResponseWriter, r *http.Request) {
	kind := tmdb.Kind(r.PathValue("kind"))
	id, err := strconv.Atoi(r.PathValue("id"))
	if !kind.Valid() || err != nil || id <= 0 {
		s.failWith(w, r, http.StatusNotFound, "Titolo non trovato.")
		return
	}
	q, ok := s.formQuality(w, r)
	if !ok {
		return
	}
	req, err := s.opt.Store.RequestByTMDB(r.Context(), string(kind), id)
	if errors.Is(err, store.ErrNotFound) {
		s.failWith(w, r, http.StatusNotFound, "Il titolo non ha più la sua richiesta: ricarica la pagina.")
		return
	}
	if err == nil {
		err = s.opt.Store.SetQuality(r.Context(), req.ID, q)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if isHTMX(r) {
		s.renderTitle(w, r, kind, id, savedQuality)
		return
	}
	redirect(w, r, fmt.Sprintf("titolo/%s/%d", kind, id))
}
