package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/view"
)

// DownloadClient is what the Download section asks of a downloader that is
// a whole torrent client (the embedded engine): every torrent, whatever its
// role, and the actions on it.
type DownloadClient interface {
	// Items lists every torrent with what the app knows about it.
	Items(ctx context.Context) ([]view.DownloadItem, error)
	// Detail is what the panel of one torrent shows.
	Detail(ctx context.Context, hash string) (view.DownloadDetailInput, error)
	AddManual(ctx context.Context, opts download.AddOptions) error
	Pause(ctx context.Context, hash string) error
	Resume(ctx context.Context, hash string) error
	Recheck(ctx context.Context, hash string) error
	Redownload(ctx context.Context, hash string) error
	// RemoveAs removes a torrent that is not of a request, if its role is
	// still the one of the plan (ErrRoleChanged otherwise, nothing done);
	// the files go only when deleteFiles is true, and the caller has
	// decided it with download.FilesRemovable; ErrFilesKept when they
	// stayed for a torrent with files in the same place. incomplete: the
	// plan saw it not complete (ErrBecameComplete, nothing done, when it
	// is complete by now).
	RemoveAs(ctx context.Context, hash string, role download.Role, deleteFiles, incomplete bool) error
	SaveRoot() string
	MaxActive() int
	SeedRatios() (minimum, maximum float64)
	// Brake tells when the downloads were last slowed while the disk was
	// behind the network, and how many times in the last minute.
	Brake() view.Brake
	// Stats are the counters since the first start and the signals of the
	// network; nil when the client has none.
	Stats(ctx context.Context) (*view.EngineStats, error)
}

// The embedded engine, through the app, is the client of the Download
// section.
var _ DownloadClient = (*app.Downloads)(nil)

// downloadsTimeout bounds a reading of the client for a page.
const downloadsTimeout = 3 * time.Second

type downloadsData struct {
	base
	List        view.DownloadsPage
	Filters     []view.DownloadFilter
	Sorts       []sortHead
	Blank       view.DownloadRow // the row the script copies for a new torrent
	QBTURL      string           // with qBittorrent: its WebUI, where the torrents are
	QBTCategory string
	Notice      string
	Detail      *detailData
	// Request is the request the list is of, with the chip that takes the
	// filter off (R19); nil for every torrent.
	Request *requestFilter
}

// requestFilter is the request of a filtered list of the Download section.
type requestFilter struct {
	ID    int64
	Title string
}

// sortHead is the heading of a column, with the address of its sort.
type sortHead struct {
	Key, Label string
	Current    bool
	Desc       bool   // the current direction, or the one of the first click
	Href       string // the list sorted by this column
	AriaSort   string // ascending, descending or none
}

func (s *Server) downloadsInput(r *http.Request, items []view.DownloadItem) view.DownloadsInput {
	q := r.URL.Query()
	in := view.DownloadsInput{Items: items, Filter: q.Get("filtro"), Sort: q.Get("ordina"), Desc: q.Get("verso") != "su", Query: q.Get("q"), Now: s.opt.Now()}
	if id, err := strconv.ParseInt(q.Get("richiesta"), 10, 64); err == nil && id > 0 {
		in.Request = id // the torrents of one request (R19)
	}
	if in.Sort != "" && q.Get("verso") == "" {
		in.Desc = view.SortFirstDesc(in.Sort)
	}
	if c := s.opt.Downloads; c != nil {
		in.MaxActive = c.MaxActive()
		in.Brake = c.Brake()
		stats, err := s.dlStats.get(r.Context(), c.Stats, false)
		if err != nil {
			s.log.Warn("downloads: totals and signals", "err", err)
		}
		in.Stats = stats // nil when not read: no totals, no lamps
	}
	return in
}

func sortHeads(p view.DownloadsPage) []sortHead {
	var out []sortHead
	for _, c := range view.DownloadSorts {
		h := sortHead{Key: c.Key, Label: c.Label, Current: c.Key == p.Sort, Desc: c.Desc, AriaSort: "none"}
		verso := "giu"
		if h.Current {
			h.Desc = p.Desc
			h.AriaSort = map[bool]string{true: "descending", false: "ascending"}[p.Desc]
			if p.Desc {
				verso = "su"
			}
		} else if !c.Desc {
			verso = "su"
		}
		v := url.Values{"ordina": {c.Key}, "verso": {verso}}
		if p.Filter != "tutti" {
			v.Set("filtro", p.Filter)
		}
		if p.Query != "" {
			v.Set("q", p.Query)
		}
		if p.Request != 0 {
			v.Set("richiesta", strconv.FormatInt(p.Request, 10))
		}
		h.Href = "download?" + v.Encode()
		out = append(out, h)
	}
	return out
}

func (s *Server) downloads(w http.ResponseWriter, r *http.Request) {
	d := downloadsData{base: s.pageBase(r, "Download", "download"), Filters: view.DownloadFilters}
	c := s.opt.Downloads
	if c == nil {
		if s.opt.Config.Downloader != config.DownloaderEmbedded {
			d.QBTURL = view.SafeURL(s.opt.Config.QBTURL)
			d.QBTCategory = s.opt.Config.QBTCategory
		}
		s.render(w, http.StatusOK, "downloads", "", d)
		return
	}
	items, err := s.dlSnap.get(r.Context(), c.Items, false)
	if err != nil {
		s.log.Warn("downloads: list", "err", err)
		d.Notice = "Il motore non ha risposto: l'elenco si aggiorna da solo appena torna."
		if msg, ok := app.EngineDownMessage(err); ok {
			d.Notice = msg
		}
	}
	d.List = view.Downloads(s.downloadsInput(r, items))
	d.Sorts = sortHeads(d.List)
	if id := d.List.Request; id != 0 {
		d.Request = &requestFilter{ID: id, Title: s.filterTitle(r.Context(), items, id)}
	}
	s.render(w, http.StatusOK, "downloads", "", d)
}

// downloadsJSON is the refresh of the list.
func (s *Server) downloadsJSON(w http.ResponseWriter, r *http.Request) {
	c := s.opt.Downloads
	w.Header().Set("Cache-Control", "no-store")
	if c == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Nessun motore integrato."})
		return
	}
	items, err := s.dlSnap.get(r.Context(), c.Items, false)
	if err != nil {
		s.log.Warn("downloads: list", "err", err)
		msg := "Il motore non risponde."
		if m, ok := app.EngineDownMessage(err); ok {
			msg = m
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": msg})
		return
	}
	p := view.Downloads(s.downloadsInput(r, items))
	writeJSON(w, http.StatusOK, struct {
		view.DownloadsPage
		Sorts []sortHead `json:"sorts"`
	}{p, sortHeads(p)})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "json", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	w.Write(b)
}

// detailData is the panel of one torrent.
type detailData struct {
	view.DownloadDetail
	Tab  string
	Tabs []detailTab
}

type detailTab struct {
	Key, Label string
	Current    bool
}

var detailTabs = []detailTab{{"generale", "Generale", false}, {"file", "File", false}, {"peer", "Peer", false}, {"tracker", "Tracker", false}}

// downloadDetail is the panel of a torrent: a fragment for the panel under
// the table, a page on a phone or without the script.
func (s *Server) downloadDetail(w http.ResponseWriter, r *http.Request) {
	c := s.opt.Downloads
	if c == nil {
		s.notFound(w, r)
		return
	}
	hash := r.PathValue("hash")
	if !download.ValidHash(hash) {
		s.failWith(w, r, http.StatusBadRequest, "Hash non valido.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), downloadsTimeout)
	defer cancel()
	in, err := c.Detail(ctx, hash)
	if errors.Is(err, download.ErrNoTorrent) {
		s.failWith(w, r, http.StatusNotFound, "Questo torrent non c'è più.")
		return
	}
	if err != nil {
		s.log.Warn("downloads: detail", "hash", hash, "err", err)
		s.failWith(w, r, http.StatusServiceUnavailable, "Il motore non ha risposto.")
		return
	}
	in.Now = s.opt.Now()
	in.MinRatio, in.MaxRatio = c.SeedRatios()
	tab := r.URL.Query().Get("scheda")
	dd := detailData{DownloadDetail: view.BuildDownloadDetail(in), Tab: "generale"}
	for _, t := range detailTabs {
		if t.Key == tab {
			dd.Tab = tab
		}
	}
	for _, t := range detailTabs {
		t.Current = t.Key == dd.Tab
		dd.Tabs = append(dd.Tabs, t)
	}
	if isHTMX(r) {
		w.Header().Set("Cache-Control", "no-store")
		s.render(w, http.StatusOK, "downloads", "detail", dd)
		return
	}
	d := downloadsData{base: s.pageBase(r, dd.Row.Name, "download"), Detail: &dd}
	s.render(w, http.StatusOK, "dldetail", "", d)
}

// downloadAction runs an action on the torrents selected and answers with
// what went wrong, if anything.
func (s *Server) downloadAction(w http.ResponseWriter, r *http.Request) {
	c := s.opt.Downloads
	if c == nil {
		s.notFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"errors": []string{"Richiesta non valida."}})
		return
	}
	var do func(context.Context, string) error
	var verb string
	switch r.PostForm.Get("azione") {
	case "pausa":
		do, verb = c.Pause, "mettere in pausa"
	case "riprendi":
		do, verb = c.Resume, "riprendere"
	case "ricontrolla":
		do, verb = c.Recheck, "ricontrollare"
	case "riscarica":
		do, verb = c.Redownload, "scaricare di nuovo"
	default:
		// What came, to tell a page from something between it and the app
		// (a reverse proxy) that changed the request: no values but the
		// action, which is no secret.
		keys := make([]string, 0, len(r.PostForm))
		for k := range r.PostForm {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		s.log.Warn("downloads: action refused", "action", r.PostForm.Get("azione"), "content_type", r.Header.Get("Content-Type"),
			"content_length", r.ContentLength, "form_keys", keys, "hashes", len(r.PostForm["h"]))
		writeJSON(w, http.StatusBadRequest, map[string]any{"errors": []string{"Azione sconosciuta."}})
		return
	}
	var errs []string
	done := 0
	for _, h := range r.PostForm["h"] {
		if !download.ValidHash(h) {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), downloadsTimeout)
		err := do(ctx, h)
		cancel()
		if err != nil {
			s.log.Warn("downloads: action", "action", r.PostForm.Get("azione"), "hash", h, "err", err)
			errs = append(errs, fmt.Sprintf("Non si è potuto %s %s: %s", verb, short(h), actionError(err)))
			continue
		}
		done++
	}
	s.dlSnap.forget()
	writeJSON(w, http.StatusOK, map[string]any{"done": done, "errors": errs})
}

// actLabel is the button of an action.
func actLabel(key string) string {
	switch key {
	case "pausa":
		return "Pausa"
	case "riprendi":
		return "Riprendi"
	case "ricontrolla":
		return "Ricontrolla"
	case "riscarica":
		return "Scarica di nuovo"
	}
	return key
}

// short is the beginning of a hash, for a message.
func short(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// actionError is the reason of a refused action, in words.
func actionError(err error) string {
	switch {
	case errors.Is(err, download.ErrNoTorrent):
		return "non c'è più."
	case errors.Is(err, requests.ErrLibraryChanged):
		return "un suo file è stato cambiato in libreria, dove è lo stesso file dei download: scaricarlo di nuovo lo riscriverebbe. Se lo vuoi com'era, cancella prima quel file, in libreria e fra i download."
	case errors.Is(err, download.ErrChecking):
		return "è in controllo: non si sa ancora se è completo; riprova a controllo finito."
	case errors.Is(err, download.ErrDiskGone):
		return "il disco dei download non c'è: ricollegalo e riavvia il servizio."
	case errors.Is(err, download.ErrBusy):
		return "i file nello stesso posto si stanno togliendo: riprova fra poco."
	case errors.Is(err, download.ErrUnsupported):
		return "torrent rifiutato: solo BitTorrent v2, il motore integrato non lo gestisce."
	case errors.Is(err, download.ErrUnsafePaths):
		return "torrent rifiutato: i suoi file uscirebbero dalla sua cartella o finirebbero sui file di un altro torrent."
	case errors.Is(err, download.ErrFilesTaken):
		return "non aggiunto: i suoi file finirebbero su file che non sono suoi."
	case errors.Is(err, download.ErrRejected):
		// After the specific refusals above: the client answered and did
		// not take the torrent, most often because it is there already.
		return "il client non l'ha accettato: forse è già nei Download."
	case errors.Is(err, context.DeadlineExceeded):
		return "il motore non ha risposto in tempo."
	}
	return "errore del motore (vedi il log)."
}

type removeData struct {
	base
	Plan    view.RemovePlan
	Files   bool // "torrent and files" chosen
	Notice  string
	Done    bool
	Results []string
	Failed  bool
	Return  string // where «Indietro» of the plan leads (returnTo)
	Self    string // the address of this plan, where «Indietro» of the delete of a request leads
}

// removeData is the page of a plan of removal of hashes.
func (s *Server) removeData(r *http.Request, plan view.RemovePlan, hashes []string) removeData {
	return removeData{base: s.pageBase(r, "Elimina torrent", "download"), Plan: plan, Return: returnTo(r, "download"),
		Self: "download/elimina?" + url.Values{"h": hashes}.Encode()}
}

func (s *Server) removePlan(ctx context.Context, hashes []string) (view.RemovePlan, error) {
	c := s.opt.Downloads
	items, err := s.dlSnap.get(ctx, c.Items, true)
	if err != nil {
		return view.RemovePlan{}, err
	}
	minimum, _ := c.SeedRatios()
	return view.BuildRemovePlan(view.RemoveInput{Hashes: hashes, Items: items, SaveRoot: c.SaveRoot(), MinRatio: minimum}), nil
}

// downloadRemovePage shows the plan of a removal.
func (s *Server) downloadRemovePage(w http.ResponseWriter, r *http.Request) {
	if s.opt.Downloads == nil {
		s.notFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), downloadsTimeout)
	defer cancel()
	hashes := r.URL.Query()["h"]
	plan, err := s.removePlan(ctx, hashes)
	if err != nil {
		s.log.Warn("downloads: remove plan", "err", err)
		s.failWith(w, r, http.StatusServiceUnavailable, "Il motore non ha risposto.")
		return
	}
	d := s.removeData(r, plan, hashes)
	d.Files = filesByDefault(plan)
	s.render(w, http.StatusOK, "dlremove", "", d)
}

// filesByDefault: «Torrent e file» is the choice a plan opens with when no
// torrent of it added by hand is complete (message 610, 5), as for an orphan
// (K5): of a download half done nobody makes anything. With one complete, or
// being checked, it is «Solo il torrent». It is only the choice shown: which
// files may go is FilesRemovable, as always.
func filesByDefault(plan view.RemovePlan) bool {
	return len(plan.Torrents) > 0 && !plan.Checking && !slices.ContainsFunc(plan.Torrents, func(t view.RemoveTorrent) bool { return !t.Incomplete })
}

// downloadRemove runs the plan confirmed, if it is still the plan of now.
func (s *Server) downloadRemove(w http.ResponseWriter, r *http.Request) {
	c := s.opt.Downloads
	if c == nil {
		s.notFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), downloadsTimeout)
	plan, err := s.removePlan(ctx, r.PostForm["h"])
	cancel()
	if err != nil {
		s.log.Warn("downloads: remove plan", "err", err)
		s.failWith(w, r, http.StatusServiceUnavailable, "Il motore non ha risposto: niente è stato tolto.")
		return
	}
	d := s.removeData(r, plan, r.PostForm["h"])
	d.Files = r.PostForm.Get("file") == "si"
	switch {
	case plan.Hash != r.PostForm.Get("piano"):
		// The files chosen for what was not complete are not chosen for
		// what is complete by now.
		d.Files = d.Files && filesByDefault(plan)
		d.Notice = "Nel frattempo qualcosa è cambiato: niente è stato tolto. Ecco il piano di adesso."
		if len(plan.Torrents)+len(plan.Requests)+len(plan.Retiring)+len(plan.Orphans) == 0 {
			d.Notice = "" // none is left, maybe by this same confirmation: the page says that
		}
		s.render(w, http.StatusConflict, "dlremove", "", d)
		return
	case plan.Checking:
		// Whether they are complete is not known yet: nothing goes until
		// the check is over (the engine refuses too).
		d.Notice = "Un torrent scelto è in controllo: non si sa ancora se è completo, quindi niente è stato tolto. Riprova a controllo finito."
		s.render(w, http.StatusConflict, "dlremove", "", d)
		return
	case plan.BelowMinimum && r.PostForm.Get("sotto") != "si":
		d.Notice = "Alcuni torrent sono sotto il minimo di rapporto: per toglierli lo stesso spunta la conferma."
		s.render(w, http.StatusUnprocessableEntity, "dlremove", "", d)
		return
	}
	type removal struct {
		t     view.RemoveTorrent
		files bool
	}
	var todo []removal
	for _, t := range plan.Retiring {
		todo = append(todo, removal{t, t.FilesRemovable})
	}
	for _, t := range plan.Torrents {
		todo = append(todo, removal{t, d.Files && t.FilesRemovable})
	}
	status := http.StatusOK
	for _, x := range todo {
		t, files := x.t, x.files
		ctx, cancel := context.WithTimeout(r.Context(), downloadsTimeout)
		// With the role of the plan: one linked to a request meanwhile is
		// not removed here (its request decides), and the files another
		// torrent added meanwhile has stay (the engine looks again).
		err := c.RemoveAs(ctx, t.Hash, t.Role, files, t.Incomplete)
		cancel()
		switch {
		case errors.Is(err, download.ErrRoleChanged):
			s.log.Warn("downloads: remove: role changed since the plan, not removed", "hash", t.Hash, "err", err)
			d.Failed, status = true, http.StatusConflict
			d.Results = append(d.Results, fmt.Sprintf("«%s»: non tolto, nel frattempo è stato collegato a una richiesta: si toglie da lì", t.Name))
		case errors.Is(err, download.ErrBecameComplete):
			// Planned as not complete, complete by now: the plan made
			// again says whether it is below the minimum.
			s.log.Info("downloads: remove: the torrent completed since the plan, not removed", "hash", t.Hash)
			d.Failed, status = true, http.StatusConflict
			d.Results = append(d.Results, fmt.Sprintf("«%s»: non tolto, nel frattempo si è completato: rifai la scelta, il piano nuovo dice se è sotto il minimo", t.Name))
		case errors.Is(err, download.ErrChecking):
			// A check started after the plan: the engine refused.
			s.log.Info("downloads: remove: the torrent is being checked, not removed", "hash", t.Hash)
			d.Failed, status = true, http.StatusConflict
			d.Results = append(d.Results, fmt.Sprintf("«%s»: non tolto, %s", t.Name, actionError(err)))
		case errors.Is(err, download.ErrFilesNotOwn):
			s.log.Warn("downloads: removed, its files kept: not all its own after a restore", "hash", t.Hash, "name", t.Name)
			d.Results = append(d.Results, fmt.Sprintf("«%s»: tolto, i file restano: dopo il ripristino non risultano tutti suoi", t.Name))
		case errors.Is(err, download.ErrFilesKept):
			s.log.Warn("downloads: removed, its files kept: another torrent has them", "hash", t.Hash, "name", t.Name, "err", err)
			d.Results = append(d.Results, fmt.Sprintf("«%s»: tolto, i file restano: li usa un torrent aggiunto nel frattempo", t.Name))
		case err != nil:
			s.log.Warn("downloads: remove", "hash", t.Hash, "err", err)
			d.Failed = true
			d.Results = append(d.Results, fmt.Sprintf("«%s»: non tolto, %s", t.Name, actionError(err)))
		case files:
			s.log.Info("downloads: removed with its files", "hash", t.Hash, "name", t.Name)
			d.Results = append(d.Results, fmt.Sprintf("«%s»: tolto con i file", t.Name))
		default:
			s.log.Info("downloads: removed", "hash", t.Hash, "name", t.Name)
			d.Results = append(d.Results, fmt.Sprintf("«%s»: tolto, i file restano", t.Name))
		}
	}
	s.dlSnap.forget()
	s.forgetOrphans() // the page of the orphans does not show what is gone
	d.Done = true
	s.render(w, status, "dlremove", "", d)
}

// maxTorrentUpload is the largest .torrent file taken by the form.
const maxTorrentUpload = 5 << 20

func (s *Server) downloadAddPage(w http.ResponseWriter, r *http.Request) {
	if s.opt.Downloads == nil {
		s.notFound(w, r)
		return
	}
	s.render(w, http.StatusOK, "dladd", "", struct {
		base
		Max    string
		Notice string
		Link   string
	}{base: s.pageBase(r, "Aggiungi torrent", "download"), Max: view.BytesText(maxTorrentUpload)})
}

// downloadAdd adds a torrent by hand: a magnet, a URL or a .torrent file.
func (s *Server) downloadAdd(w http.ResponseWriter, r *http.Request) {
	c := s.opt.Downloads
	if c == nil {
		s.notFound(w, r)
		return
	}
	fail := func(status int, msg, link string) {
		s.render(w, status, "dladd", "", struct {
			base
			Max    string
			Notice string
			Link   string
		}{base: s.pageBase(r, "Aggiungi torrent", "download"), Max: view.BytesText(maxTorrentUpload), Notice: msg, Link: link})
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTorrentUpload+64<<10)
	if err := r.ParseMultipartForm(maxTorrentUpload + 64<<10); err != nil {
		fail(http.StatusRequestEntityTooLarge, "Il file è troppo grande (al massimo "+view.BytesText(maxTorrentUpload)+").", "")
		return
	}
	opts := download.AddOptions{Paused: r.PostForm.Get("pausa") == "si"}
	link := strings.TrimSpace(r.PostForm.Get("link"))
	if link != "" {
		u, err := url.Parse(link)
		if err != nil || (u.Scheme != "magnet" && u.Scheme != "http" && u.Scheme != "https") {
			fail(http.StatusBadRequest, "Serve un link magnet o un indirizzo http(s) di un file .torrent.", link)
			return
		}
		opts.URLs = append(opts.URLs, link)
	}
	if f, h, err := r.FormFile("file"); err == nil {
		data, err := io.ReadAll(io.LimitReader(f, maxTorrentUpload+1))
		f.Close()
		if err != nil || len(data) > maxTorrentUpload {
			fail(http.StatusRequestEntityTooLarge, "Il file è troppo grande (al massimo "+view.BytesText(maxTorrentUpload)+").", link)
			return
		}
		if len(data) > 0 {
			opts.Files = append(opts.Files, download.TorrentFile{Name: h.Filename, Data: data})
		}
	}
	if len(opts.URLs) == 0 && len(opts.Files) == 0 {
		fail(http.StatusBadRequest, "Incolla un link o scegli un file .torrent.", link)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := c.AddManual(ctx, opts); err != nil {
		s.log.Warn("downloads: add", "err", err)
		fail(http.StatusBadGateway, "Il torrent non è stato aggiunto: "+actionError(err), link)
		return
	}
	s.dlSnap.forget()
	redirect(w, r, "download")
}

// pageBase is the base of a page of the Download and Settings sections.
func (s *Server) pageBase(r *http.Request, title, nav string) base {
	b := base{Title: title, Root: root(r), Nav: nav, Demo: s.demo}
	switch nav {
	case "download":
		b.Script = "static/downloads.js"
		b.Class = "dlmain" // a technical page: denser
	case "impostazioni":
		b.Script = "static/settings.js"
	}
	return b
}

type linkData struct {
	base
	Hash      string
	Row       *view.DownloadRow
	RequestID int64 // already of a request
	Choices   []view.LinkChoice
	Suggested bool
	Notice    string
}

// downloadLinkPage is the first step of linking a torrent added by hand to
// a request: the request, the one the name suggests already chosen. The
// next step is the form of the request (its plan and its confirmation).
func (s *Server) downloadLinkPage(w http.ResponseWriter, r *http.Request) {
	c := s.opt.Downloads
	if c == nil || s.opt.Store == nil {
		s.notFound(w, r)
		return
	}
	h := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("h")))
	if !download.ValidHash(h) {
		s.failWith(w, r, http.StatusBadRequest, "Hash non valido.")
		return
	}
	d := linkData{base: s.pageBase(r, "Collega a una richiesta", "download"), Hash: h}
	ctx, cancel := context.WithTimeout(r.Context(), downloadsTimeout)
	defer cancel()
	items, err := s.dlSnap.get(ctx, c.Items, true)
	if err != nil {
		s.log.Warn("downloads: link", "err", err)
		s.failWith(w, r, http.StatusServiceUnavailable, "Il motore non ha risposto.")
		return
	}
	i := slices.IndexFunc(items, func(it view.DownloadItem) bool { return it.T.Has(h) })
	if i < 0 {
		s.failWith(w, r, http.StatusNotFound, "Questo torrent non c'è più.")
		return
	}
	it := items[i]
	row := view.DownloadsRow(it, s.opt.Now())
	d.Row = &row
	switch {
	case it.Orphan():
		// Its request is gone: the page of the orphans links it.
		redirect(w, r, view.OrphanLinkHref(it.T.Hash))
		return
	case it.T.Role == download.RoleManaged:
		d.RequestID = it.RequestID
	case it.T.Role == download.RoleRetiring:
		d.Notice = "È in semina fino al minimo, poi si toglie da solo: non si collega."
	default:
		if s.opt.Adopter == nil {
			d.Notice = "Collegare un torrent non è disponibile ora (vedi il log)."
			break
		}
		reqs, err := s.opt.Store.Requests(ctx)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		d.Choices = view.LinkChoices(it.T.Name, reqs)
		d.Suggested = slices.ContainsFunc(d.Choices, func(c view.LinkChoice) bool { return c.Suggested })
	}
	s.render(w, http.StatusOK, "dlcollega", "", d)
}

// downloadLinkNext leads to the form of the request chosen, with the hash
// of the torrent in it: its plan and its confirmation are those of any
// torrent linked to a request.
func (s *Server) downloadLinkNext(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	h := strings.ToLower(strings.TrimSpace(q.Get("h")))
	id, err := strconv.ParseInt(q.Get("richiesta"), 10, 64)
	if !download.ValidHash(h) || err != nil || id <= 0 {
		redirect(w, r, "download/collega?"+url.Values{"h": {h}}.Encode())
		return
	}
	redirect(w, r, fmt.Sprintf("richieste/%d/torrent?%s", id, url.Values{"hash": {h}}.Encode()))
}

// filterTitle names a request for the chip of a filtered list: from its
// torrents, which already carry it, or from the store when it has none.
func (s *Server) filterTitle(ctx context.Context, items []view.DownloadItem, id int64) string {
	for _, it := range items {
		if it.RequestID == id && it.RequestTitle != "" {
			return it.RequestTitle
		}
	}
	if s.opt.Store != nil {
		if r, err := s.opt.Store.Request(ctx, id); err == nil {
			return view.NameYear(r)
		}
	}
	return fmt.Sprintf("richiesta %d", id)
}
