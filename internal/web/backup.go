package web

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/backup"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/firstrun"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The copies of the data (message 687, 4): the page of how they go, under the
// settings, and the restore from one, only in the page of the first start. Both
// work without scripts.

// Backups makes the copies (*backup.Service).
type Backups interface {
	Status() backup.Status // touches no disk
	Wake()
	Make(ctx context.Context) error
	Adopt(ctx context.Context) error
	Waits(ctx context.Context) (backup.Waits, error)
	Resume(ctx context.Context, missing int) error
	ResumeAnd(ctx context.Context, missing int, also func(context.Context) error) error
}

// Restorer starts again from a copy (*backup.Restore).
type Restorer interface {
	Sources(ctx context.Context, folder string) ([]backup.Source, error)
	Take(ctx context.Context, path string) (backup.Opened, error)
	Open(ctx context.Context, src io.Reader) (backup.Opened, error)
	Opened() (backup.Opened, bool)
	Plan(ctx context.Context, folders map[string]string) (backup.Plan, error)
	Confirm(ctx context.Context, folders map[string]string, key, token string) error
	Failure() string
}

func (s *Server) backupRoutes(mux *http.ServeMux) {
	if s.opt.Backup == nil {
		return
	}
	s.waitsNotice() // the number is there for the first page
	mux.HandleFunc("GET /impostazioni/copia", s.backupPage)
	mux.HandleFunc("GET /impostazioni/copia/stato", s.backupState)
	mux.HandleFunc("POST /impostazioni/copia/adesso", s.backupNow)
	mux.HandleFunc("POST /impostazioni/copia/riconosci", s.backupAdopt)
	mux.HandleFunc("POST /impostazioni/copia/riprendi", s.backupResume)
	s.refillRoutes(mux)
}

type backupData struct {
	base
	Copy     copyState
	Restored bool
	Waits    backup.Waits
	Stuck    string // the files could not be looked for
	Refill   bool   // the missing files can be downloaded again from here
	CopyText string // «la copia del 30/12/2026 alle 00:02», "" when it is not known
	Notice   string
}

// copyState is how the copies go, for the page of theirs and for the row of the
// settings: one block, that asks for itself again while a copy is made.
type copyState struct {
	Folder  string // "": off
	Working bool
	Last    string // «ieri alle 03:00 (1,2 MiB)»; "" with Unknown or none
	Unknown bool   // none is known, and the folder could not be read
	Next    string
	Error   string
	Note    string
	NoSign  bool
	Asked   bool   // by a button: how it went is said
	From    string // the page the buttons go back to, without scripts
}

// Answer is what the block says to who pressed a button; "" when the error says
// it, or nobody did.
func (c copyState) Answer() string {
	switch {
	case c.Working:
		return "Sto facendo la copia…"
	case c.Asked && c.Error == "" && c.Folder != "":
		return "✓ Copia fatta"
	}
	return ""
}

func (s *Server) copyState(ctx context.Context, asked bool, from string) copyState {
	st, now := s.opt.Backup.Status(), s.opt.Now()
	// The folder just saved, before the service has looked at it.
	if db, err := s.savedSettings(ctx); err == nil && s.opt.Settings != nil {
		env := s.opt.Settings.Environment()
		folder, err := env.BackupDir, error(nil)
		if v, ok := db[config.BackupDirKey]; ok {
			folder, err = env.SettingAlone(config.BackupDirKey, v)
		}
		if err == nil && folder != st.Folder {
			st = backup.Status{Folder: folder, Making: folder != ""}
		}
	}
	c := copyState{Folder: st.Folder, Working: st.Making, Error: st.Error, Note: st.Note, NoSign: st.NoSign, Asked: asked, From: from}
	if c.Working { // of the try before
		c.Error, c.NoSign = "", false
	}
	if !st.Last.IsZero() {
		c.Last = view.MomentText(st.Last, now) + " (" + sizeText(st.Size) + ")"
	}
	c.Unknown = c.Last == "" && c.Error != ""
	if !st.Next.IsZero() {
		c.Next = view.MomentText(st.Next, now)
	}
	return c
}

// copyRows are the lines of the page Stato: how the copies go and, when the last
// try went wrong, the last one that did not. Why is at the top of the page.
func copyRows(st backup.Status, now time.Time) []engineRow {
	const name = "Copia di sicurezza"
	last := ""
	if !st.Last.IsZero() {
		last = view.MomentText(st.Last, now)
	}
	switch {
	case st.Folder == "":
		return []engineRow{{name, "spenta"}}
	case st.Error != "" && !st.Making:
		rows := []engineRow{{name, "non si fa"}}
		if last != "" {
			rows = append(rows, engineRow{"Ultima copia riuscita", last})
		}
		return rows
	case last != "":
		return []engineRow{{name, last}}
	case st.Making:
		return []engineRow{{name, "in corso"}}
	}
	return []engineRow{{name, "ancora nessuna"}}
}

func (s *Server) backupPage(w http.ResponseWriter, r *http.Request) {
	s.showBackup(w, r, http.StatusOK, "")
}

// backupState is the block alone.
func (s *Server) backupState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, http.StatusOK, "backup", "copystate", s.copyState(r.Context(), r.URL.Query().Has("chiesta"), fromPage(r)))
}

// fromPage is the page a button of the block is in.
func fromPage(r *http.Request) string {
	if r.FormValue("da") == "impostazioni" {
		return "impostazioni"
	}
	return "impostazioni/copia"
}

func (s *Server) showBackup(w http.ResponseWriter, r *http.Request, status int, notice string) {
	w.Header().Set("Cache-Control", "no-store")
	d := backupData{base: base{Title: "Copia di sicurezza", Root: root(r), Nav: "copia"}, Copy: s.copyState(r.Context(), r.URL.Query().Has("chiesta"), "impostazioni/copia"), Restored: s.opt.Restored, Refill: s.opt.Refill != nil, Notice: notice}
	if d.Restored {
		var err error
		d.Waits, err = s.lookWaits(r.Context())
		d.CopyText = copyText(d.Waits.Taken)
		if err != nil {
			d.Stuck = "Non si riesce a guardare quali file ci sono. " + backup.Text(err)
		}
	}
	s.render(w, status, "backup", "", d)
}

// waitsNow is the notice of every page after a restore: what waits, and how many
// files are not there when it is known. No page waits for a disk: the files are
// looked for beside it, and the next page has the number.
type waitsNow struct {
	Known bool
	backup.Waits
}

// CopyText is which copy the data are of.
func (w waitsNow) CopyText() string { return copyText(w.Taken) }

// copyText has the year always: a copy is often put back from another year.
func copyText(taken time.Time) string {
	if taken.IsZero() {
		return ""
	}
	return "la copia del " + taken.In(time.Local).Format("02/01/2006 alle 15:04")
}

// waitsFor is how long the number is good; «Riprendi» counts them again.
const waitsFor = 30 * time.Second

type waitsRead struct {
	at time.Time
	w  backup.Waits
}

func (s *Server) lookWaits(ctx context.Context) (backup.Waits, error) {
	w, err := s.opt.Backup.Waits(ctx)
	if err != nil {
		s.log.Warn("restore: files not looked for", "err", err)
		s.waits.Store(nil)
		return w, err
	}
	s.waits.Store(&waitsRead{time.Now(), w})
	return w, nil
}

func (s *Server) waitsNotice() *waitsNow {
	if !s.opt.Restored || s.opt.Backup == nil || s.restarting.going() { // going: «Riprendi» was pressed
		return nil
	}
	got := s.waits.Load()
	if (got == nil || time.Since(got.at) > waitsFor) && s.waitsBusy.CompareAndSwap(false, true) {
		s.wg.Go(func() {
			defer s.waitsBusy.Store(false)
			s.lookWaits(s.ctx)
		})
	}
	if got == nil {
		return &waitsNow{}
	}
	return &waitsNow{true, got.w}
}

// backupNow starts a copy and does not wait for it: the disk may be slow. How it
// goes is in the block.
func (s *Server) backupNow(w http.ResponseWriter, r *http.Request) {
	if s.copyState(r.Context(), false, "").Folder == "" {
		s.backupNo(w, r, "Prima scegli la cartella delle copie, in Impostazioni.")
		return
	}
	s.makeCopy(r)
	s.backupDone(w, r)
}

// makeCopy waits a little for it: most take less, and the answer has the result.
func (s *Server) makeCopy(r *http.Request) {
	done := make(chan struct{})
	s.wg.Go(func() {
		defer close(done)
		if err := s.opt.Backup.Make(s.ctx); err != nil {
			s.log.Warn("backup: no copy", "err", err)
		}
	})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	case <-r.Context().Done():
	}
}

// backupAdopt says that the folder without its sign is the right one, and makes
// a copy there at once.
func (s *Server) backupAdopt(w http.ResponseWriter, r *http.Request) {
	if err := s.opt.Backup.Adopt(r.Context()); err != nil {
		s.log.Warn("backup: folder not taken", "err", err)
		s.backupNo(w, r, backup.Text(err))
		return
	}
	s.makeCopy(r)
	s.backupDone(w, r)
}

func (s *Server) backupDone(w http.ResponseWriter, r *http.Request) {
	from := fromPage(r)
	if isHTMX(r) {
		w.Header().Set("Cache-Control", "no-store")
		s.render(w, http.StatusOK, "backup", "copystate", s.copyState(r.Context(), true, from))
		return
	}
	redirect(w, r, from+"?chiesta=1#copia-stato")
}

// backupNo refuses a button of the block.
func (s *Server) backupNo(w http.ResponseWriter, r *http.Request, why string) {
	if !isHTMX(r) {
		s.showBackup(w, r, http.StatusConflict, why)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	c := s.copyState(r.Context(), true, fromPage(r))
	c.Error, c.Working = why, false
	s.render(w, http.StatusOK, "backup", "copystate", c)
}

// backupResume is «Riprendi»: the wait after a restore ends, and the program
// starts again with all that goes by itself. The number of the missing files in
// the form is the one the person has seen.
func (s *Server) backupResume(w http.ResponseWriter, r *http.Request) {
	missing, err := strconv.Atoi(r.PostFormValue("mancano"))
	if err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
		return
	}
	if s.restarting.going() {
		s.toRestartWait(w, r)
		return
	}
	switch err := s.opt.Backup.Resume(r.Context(), missing); {
	case errors.Is(err, backup.ErrPlanChanged):
		s.showBackup(w, r, http.StatusConflict, "Nel frattempo i file che mancano sono cambiati: guarda il numero di adesso.")
		return
	case err != nil:
		s.log.Warn("restore: not resumed", "err", err)
		s.showBackup(w, r, http.StatusServiceUnavailable, "Non si può riprendere adesso. "+backup.Text(err))
		return
	}
	if !s.opt.Restored { // sent again after the restart
		redirect(w, r, "impostazioni/copia")
		return
	}
	s.beginRestart()
	s.resumed(w, r, "")
}

// beginRestart starts the program again, when it can.
func (s *Server) beginRestart() {
	if s.opt.Restart != nil && s.opt.Restart.Ready() == nil {
		s.restarting.begin(s.opt.Restart.Restart)
	}
}

// resumed is the answer once the wait after a restore is over. back is where the
// page that waits for the restart goes (toRestartWaitFor).
func (s *Server) resumed(w http.ResponseWriter, r *http.Request, back string) {
	if !s.restarting.going() {
		s.showBackup(w, r, http.StatusOK, "Fatto, ma da qui non si può riavviare: riavvia Eminenza a mano, poi riparte tutto.")
		return
	}
	s.toRestartWaitFor(w, r, back)
}

// dayText is when a copy was made: it may be of another year.
func dayText(t time.Time) string { return t.Local().Format("02/01/2006 alle 15:04") }

func sizeText(n int64) string {
	if n < 1<<20 {
		return strconv.FormatInt(max(1, n>>10), 10) + " KiB"
	}
	return view.KeepUnits(strings.Replace(strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64), ".", ",", 1) + " MiB")
}

// The restore.

const (
	doOpen    = "apri"
	doConfirm = "conferma"
	// uploadWait is how long a copy may take to come from the browser, and a
	// big one to be checked: only here, the other requests keep readWait.
	uploadWait = 30 * time.Minute
	// maxUploadBody is over the limit of package backup, which says it in words.
	maxUploadBody = 2<<30 + 32<<20
)

func (s *Server) restoreRoutes(mux *http.ServeMux) {
	if s.opt.Restore == nil {
		return
	}
	// Once confirmed the copy is not touched any more: only the restart is left.
	page := func(f http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if s.restarting.going() {
				s.toWelcomeWait(w, r)
				return
			}
			f(w, r)
		}
	}
	mux.HandleFunc("GET /benvenuto/ripristina", page(func(w http.ResponseWriter, r *http.Request) { s.showRestore(w, r, http.StatusOK, "") }))
	mux.HandleFunc("POST /benvenuto/ripristina", page(s.restoreTake))
	mux.HandleFunc("POST /benvenuto/ripristina/carica", page(s.restoreUpload))
	mux.HandleFunc("GET /benvenuto/ripristina/controllo", page(func(w http.ResponseWriter, r *http.Request) {
		s.showRestoreCheck(w, r, http.StatusOK, restoreFolders(r.URL.Query()), restoreCheckData{})
	}))
	mux.HandleFunc("POST /benvenuto/ripristina/conferma", page(s.restoreConfirm))
}

// longer gives a request the time of a big copy.
func longer(w http.ResponseWriter) {
	c, end := http.NewResponseController(w), time.Now().Add(uploadWait)
	c.SetReadDeadline(end)
	c.SetWriteDeadline(end)
}

type restoreSource struct {
	Name, When, Size, Version, Path, Error string
}

type restoreData struct {
	base
	Folder  string // of the server
	Sources []restoreSource
	Looked  bool
	Notice  string
	Failed  string // what the last restore, not done, said
}

func (s *Server) showRestore(w http.ResponseWriter, r *http.Request, status int, notice string) {
	d := restoreData{base: base{Title: "Ripristina da una copia di sicurezza", Root: root(r), Bare: true, Class: "welcome"}, Folder: strings.TrimSpace(r.FormValue("cartella")),
		Notice: notice, Failed: s.opt.Restore.Failure()}
	if d.Folder != "" {
		l, err := s.opt.Restore.Sources(r.Context(), d.Folder)
		d.Looked = err == nil
		if err != nil {
			s.log.Info("restore: folder not read", "folder", d.Folder, "err", err)
			if d.Notice = backup.Text(err); errors.Is(err, backup.ErrLost) {
				d.Notice = "Questa cartella non c'è."
			}
		}
		for _, c := range l {
			d.Sources = append(d.Sources, restoreSource{c.Name, dayText(c.At), sizeText(c.Size), c.Sheet.Version, c.Path, c.Error})
		}
	}
	s.render(w, status, "restore", "", d)
}

// restoreTake opens a copy that is in a folder of the server.
func (s *Server) restoreTake(w http.ResponseWriter, r *http.Request) {
	if !s.setupForm(w, r) {
		return
	}
	path := r.PostForm.Get("percorso")
	if r.PostForm.Get("azione") != doOpen || path == "" {
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
		return
	}
	longer(w)
	_, err := s.opt.Restore.Take(r.Context(), path)
	s.restoreOpened(w, r, err)
}

// restoreUpload opens a copy that comes from the browser: it goes to the disk as
// it comes, never whole in memory.
func (s *Server) restoreUpload(w http.ResponseWriter, r *http.Request) {
	longer(w)
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBody)
	m, err := r.MultipartReader()
	if err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
		return
	}
	for {
		p, err := m.NextPart()
		if err != nil {
			s.showRestore(w, r, http.StatusUnprocessableEntity, "Scegli prima il file della copia.")
			return
		}
		if p.FormName() != "copia" || p.FileName() == "" {
			continue
		}
		_, err = s.opt.Restore.Open(r.Context(), p)
		s.restoreOpened(w, r, err)
		return
	}
}

func (s *Server) restoreOpened(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		redirect(w, r, "benvenuto/ripristina/controllo")
		return
	}
	if errors.Is(err, backup.ErrPending) && s.opt.Restart.Ready() == nil {
		s.restoreRestart(w, r)
		return
	}
	s.log.Warn("restore: copy not opened", "err", err)
	text := backup.Text(err)
	var big *http.MaxBytesError
	switch {
	case errors.As(err, &big):
		text = backup.Text(backup.ErrTooBig)
	case errors.Is(err, fs.ErrNotExist):
		text = "Questo file non c'è più: cerca di nuovo le copie."
	case errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, backup.ErrDamaged):
		text = "Il file non è arrivato tutto: riprova."
	}
	s.showRestore(w, r, http.StatusUnprocessableEntity, text)
}

type restoreCheckData struct {
	base
	When, Version           string
	Movies, Shows, Torrents int
	Folders                 []welcomeFolder
	Checked                 *firstrun.FoldersAnswer
	Plan                    backup.Plan
	Good                    bool // it can be confirmed
	KeySet                  bool // the copy has the key of TMDB
	KeyError                string
	Notice                  string
}

// restoreFolders are the folders of the form, without the one of the copies: it
// is a setting of the copy.
func restoreFolders(sent url.Values) map[string]string {
	out := map[string]string{}
	for _, f := range folderLabels {
		if v, ok := sent[f.key]; ok && len(v) > 0 && f.key != config.BackupDirKey {
			out[f.key] = strings.TrimSpace(v[0])
		}
	}
	return out
}

// showRestoreCheck is the plan of the restore with these folders: the ones not
// said are those of the copy.
func (s *Server) showRestoreCheck(w http.ResponseWriter, r *http.Request, status int, folders map[string]string, d restoreCheckData) {
	o, ok := s.opt.Restore.Opened()
	if !ok {
		redirect(w, r, "benvenuto/ripristina")
		return
	}
	d.base = base{Title: "Ripristina da una copia di sicurezza", Root: root(r), Bare: true, Class: "welcome"}
	d.When, d.Version = dayText(o.Sheet.Taken), o.Sheet.Version
	d.Movies, d.Shows, d.Torrents, d.KeySet = o.Contents.Movies, o.Contents.Shows, o.Contents.Torrents, o.KeySet
	folders = s.wholeFolders(o, folders)
	a := s.opt.FirstRun.CheckFolders(r.Context(), folders)
	plan, err := s.opt.Restore.Plan(r.Context(), folders)
	if err != nil {
		s.log.Warn("restore: no plan", "err", err)
		d.Notice = backup.Text(err)
	}
	d.Checked, d.Plan, d.Good = &a, plan, err == nil && s.foldersGood(a, folders)
	for _, f := range folderLabels {
		v, ok := folders[f.key]
		if !ok {
			continue
		}
		d.Folders = append(d.Folders, welcomeFolder{Key: f.key, Label: f.label, Value: v, Error: a.Fields[f.key], ToMake: slices.Contains(a.ToMake, f.key)})
	}
	s.render(w, status, "restorecheck", "", d)
}

// wholeFolders are the folders of the restore: those said, or of the copy; the
// one of the downloads only with our engine.
func (s *Server) wholeFolders(o backup.Opened, said map[string]string) map[string]string {
	out := map[string]string{}
	for _, f := range folderLabels {
		if f.key == config.BackupDirKey || f.key == config.DownloadDirKey && o.Sheet.Downloader != config.DownloaderEmbedded {
			continue
		}
		if out[f.key] = said[f.key]; out[f.key] == "" {
			out[f.key] = o.Sheet.Folders[f.key]
		}
	}
	return out
}

// foldersGood: checked, or none to check (a copy without a library).
func (s *Server) foldersGood(a firstrun.FoldersAnswer, folders map[string]string) bool {
	none := !slices.ContainsFunc(slices.Collect(maps.Values(folders)), func(v string) bool { return v != "" })
	return a.OK || none && len(a.Fields) == 0
}

// restoreConfirm is every button of that page.
func (s *Server) restoreConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.setupForm(w, r) {
		return
	}
	folders, do := restoreFolders(r.PostForm), r.PostForm.Get("azione")
	o, ok := s.opt.Restore.Opened()
	if !ok {
		redirect(w, r, "benvenuto/ripristina")
		return
	}
	if key, isMake := strings.CutPrefix(do, doMake); isMake && folders[key] != "" {
		if a := s.opt.FirstRun.Make(r.Context(), folders[key]); !a.OK {
			s.showRestoreCheck(w, r, http.StatusUnprocessableEntity, folders, restoreCheckData{Notice: a.Text})
			return
		}
		do = doCheck
	}
	if do == doCheck {
		q := url.Values{}
		for k, v := range folders {
			q.Set(k, v)
		}
		redirect(w, r, "benvenuto/ripristina/controllo?"+q.Encode())
		return
	}
	if do != doConfirm {
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
		return
	}
	folders = s.wholeFolders(o, folders)
	if !s.foldersGood(s.opt.FirstRun.CheckFolders(r.Context(), folders), folders) {
		s.showRestoreCheck(w, r, http.StatusUnprocessableEntity, folders, restoreCheckData{})
		return
	}
	key := firstrun.CleanKey(r.PostForm.Get(config.TMDBKey))
	if key != "" { // one that cannot be tried is taken, as in the first start
		if a := s.opt.FirstRun.TryKey(r.Context(), key); a.Refused {
			s.showRestoreCheck(w, r, http.StatusUnprocessableEntity, folders, restoreCheckData{KeyError: a.Text})
			return
		}
	}
	if err := s.opt.Restart.Ready(); err != nil { // before anything is written
		s.log.Error("restore: the program cannot start again", "err", err)
		s.showRestoreCheck(w, r, http.StatusInternalServerError, folders, restoreCheckData{Notice: "Da qui non si può riavviare: niente è stato fatto (vedi il log)."})
		return
	}
	longer(w)
	switch err := s.opt.Restore.Confirm(r.Context(), folders, key, r.PostForm.Get("piano")); {
	case errors.Is(err, backup.ErrPending): // pressed twice: the first is the one
	case errors.Is(err, backup.ErrPlanChanged):
		s.showRestoreCheck(w, r, http.StatusConflict, folders, restoreCheckData{Notice: "Le cartelle o i file sono cambiati da quando hai aperto questa pagina: guarda di nuovo, poi conferma."})
		return
	case err != nil:
		s.log.Warn("restore: not confirmed", "err", err)
		s.showRestoreCheck(w, r, http.StatusUnprocessableEntity, folders, restoreCheckData{Notice: backup.Text(err)})
		return
	}
	s.restoreRestart(w, r)
}

// restoreRestart starts the program again, which puts the copy in place.
func (s *Server) restoreRestart(w http.ResponseWriter, r *http.Request) {
	if s.restarting.begin(s.opt.Restart.Restart) {
		s.log.Info("restore confirmed, restarting")
	}
	s.toWelcomeWait(w, r)
}
