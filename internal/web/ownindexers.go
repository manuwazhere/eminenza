package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/view"
)

// ownUpload is «Carica un file .yml» of «Definizioni tue»: a file that
// reads is saved; one with the id of an own definition already there opens
// its differences, to confirm.
func (s *Server) ownUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, integrated.MaxLocalSize+64<<10)
	key := "tue:carica"
	f, _, err := r.FormFile("file")
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.ixNote(key, false, "File non caricato: "+integrated.ErrTooLarge.Error()+".")
		} else {
			s.ixNote(key, false, "Nessun file da caricare: scegli un file .yml.")
		}
		redirect(w, r, "indexers")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, integrated.MaxLocalSize+1))
	if err != nil {
		s.ixNote(key, false, "File non caricato: "+err.Error())
		redirect(w, r, "indexers")
		return
	}
	res, err := s.opt.Indexers.Upload(r.Context(), data)
	switch {
	case err != nil:
		s.ixNote(key, false, "File non salvato: "+err.Error())
	case res.Pending != nil:
		s.ixForget(key) // the outcome of a file before this one
		redirect(w, r, "indexers/tue/"+res.ID+"/aggiornamento")
		return
	case res.Same:
		s.ixNote(key, true, fmt.Sprintf("«%s»: il file è uguale a quello che c'è già.", res.ID))
	default:
		s.ixNote(key, true, fmt.Sprintf("«%s» salvata fra le definizioni tue.", res.ID))
	}
	redirect(w, r, "indexers")
}

// ownID is the own definition of the path, or a page that says it is not there.
func (s *Server) ownID(w http.ResponseWriter, r *http.Request) (view.OwnRow, bool) {
	id := r.PathValue("def")
	files, err := s.opt.Indexers.LocalFiles(r.Context())
	if err == nil {
		for _, row := range view.OwnRows(files) {
			if row.ID == id {
				return row, true
			}
		}
	}
	s.indexerError(w, r, http.StatusNotFound, "Definizione tua non trovata.")
	return view.OwnRow{}, false
}

func (s *Server) ownDownload(w http.ResponseWriter, r *http.Request) {
	row, ok := s.ownID(w, r)
	if !ok {
		return
	}
	data, err := s.opt.Indexers.LocalDefinition(row.ID)
	if err != nil {
		s.indexerError(w, r, http.StatusNotFound, "Definizione tua non trovata.")
		return
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", row.ID+".yml"))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(data)
}

func (s *Server) ownDeletePage(w http.ResponseWriter, r *http.Request) {
	row, ok := s.ownID(w, r)
	if !ok {
		return
	}
	d := s.indexerBase(r)
	d.OwnDelete = &row
	s.render(w, http.StatusOK, "indexers", "", d)
}

func (s *Server) ownDelete(w http.ResponseWriter, r *http.Request) {
	row, ok := s.ownID(w, r)
	if !ok {
		return
	}
	key := "tue:elimina:" + row.ID
	if err := s.opt.Indexers.DeleteLocal(r.Context(), row.ID); err != nil {
		s.ixNote(key, false, fmt.Sprintf("«%s» non eliminata: %s", row.ID, err))
	} else {
		s.ixNote(key, true, fmt.Sprintf("«%s» eliminata dalle definizioni tue.", row.ID))
	}
	redirect(w, r, "indexers")
}

// ownUpdatePage shows the differences of an upload of an own definition
// already there, with «Applica».
func (s *Server) ownUpdatePage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("def")
	u, err := s.opt.Indexers.PendingUpload(r.Context(), id)
	if err != nil {
		s.indexerError(w, r, http.StatusNotFound, fmt.Sprintf("«%s»: nessun caricamento da confermare.", id))
		return
	}
	d := s.indexerBase(r)
	p := view.IndexerUpdatePage(u)
	p.Action = "indexers/tue/" + id + "/aggiornamento"
	if p.Name == "" {
		p.Name = u.NewName
	}
	if p.Name == "" {
		p.Name = id
	}
	d.Update = &p
	s.render(w, http.StatusOK, "indexers", "", d)
}

func (s *Server) ownUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("def")
	key := "tue:aggiorna:" + id
	to := r.PostFormValue("a")
	err := s.opt.Indexers.ConfirmUpload(r.Context(), id, r.PostFormValue("da"), to)
	now, lerr := s.opt.Indexers.LocalDefinition(id)
	switch {
	case errors.Is(err, integrated.ErrUpdateChanged) && lerr == nil && catalog.BlobSHA(now) == to:
		// Pressed twice: the first did it, and said so.
	case errors.Is(err, integrated.ErrUpdateChanged):
		s.ixNote(key, false, fmt.Sprintf("«%s»: %s.", id, err))
		if _, uerr := s.opt.Indexers.PendingUpload(r.Context(), id); uerr == nil {
			redirect(w, r, "indexers/tue/"+id+"/aggiornamento")
			return
		}
	case err != nil:
		s.ixNote(key, false, fmt.Sprintf("«%s»: %s", id, err))
	default:
		s.ixNote(key, true, fmt.Sprintf("«%s»: definizione tua aggiornata.", id))
	}
	redirect(w, r, "indexers")
}

// ownAddForm is the form of «Aggiungi…» of an own definition.
func (s *Server) ownAddForm(w http.ResponseWriter, r *http.Request, id string) {
	data, err := s.opt.Indexers.LocalDefinition(id)
	if err != nil {
		s.indexerError(w, r, http.StatusNotFound, "Definizione tua non trovata.")
		return
	}
	v := catalog.Classify(data)
	def, perr := cardigann.Parse(data)
	if !v.Supported() || perr != nil {
		s.indexerError(w, r, http.StatusConflict, "Questa definizione non si può aggiungere: "+view.CatalogAccess(catalog.Item{Verdict: v})+".")
		return
	}
	d := s.indexerBase(r)
	add := &indexerAddData{Own: true, ID: def.ID, Name: def.Name, Type: view.CatalogTypeText(def.Type), Language: def.Language, Solver: v.Solver, Links: def.Links, SHA: catalog.BlobSHA(data)}
	add.Settings, add.Login = view.IndexerSettings(def, nil), def.Login != nil
	add.Hosts = view.CredentialHosts(def, "", nil)
	if _, _, err := catalog.Definition(s.opt.Config.DataDir, id); err == nil {
		add.Also = true
	}
	d.Add = add
	s.render(w, http.StatusOK, "indexers", "", d)
}
