package web

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/firstrun"
	"github.com/manuwazhere/eminenza/internal/upnp"
	"github.com/manuwazhere/eminenza/internal/view"
)

// SettingsBackend keeps the settings and applies them to the engine.
type SettingsBackend interface {
	// Settings returns the settings of the database.
	Settings(ctx context.Context) (map[string]string, error)
	// SaveSettings writes and removes settings of the database together.
	SaveSettings(ctx context.Context, set map[string]string, unset []string) error
	// ApplySettings applies at once the settings that can be (limits,
	// ratios, queue) from the configuration with the settings in force; nil
	// when there is no engine running.
	ApplySettings(ctx context.Context, cfg config.Config) error
	// EngineDown is why the embedded engine does not run, in the words of the
	// Status and Download pages; empty when it runs or there is none. It
	// waits for nothing.
	EngineDown() string
	// Environment is the configuration of the environment alone, before
	// the settings of the database: the origin of a value, and what a
	// setting removed goes back to.
	Environment() config.Config
	// InUse is what is in use now, start being the configuration at the start:
	// what the engine took since is over it.
	InUse(start config.Config) config.Config
	// DNS are the servers the engine that runs asks for the names (host:port),
	// and whether they are those of the system; none when no engine runs.
	DNS(ctx context.Context) (servers []string, system bool)
}

// wasPrefix is before the name of a setting in the hidden field with the value
// the page was loaded with (settings.html).
const wasPrefix = "era."

const settingsTimeout = 5 * time.Second

type settingsData struct {
	base
	Sections []view.SettingSection
	Setup    []view.SetupRow // the key of TMDB and the folders; none without FirstRun
	Env      []view.EnvRow
	Copy     *copyState // nil: no copies
	Refill   bool       // the missing files can be downloaded again from the page of the copies
	Embedded bool
	Saved    string
	Above    []aboveMax // downloads that stay above the maximum just saved
	Notice   string
	Down     string // why the engine does not run
	NewPort  bool   // «Cambia porta» next to the port of the peers
	Restart  *restartBox
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request, status int, shown, was, errs map[string]string, unset map[string]bool, saved, notice string) {
	d := settingsData{base: s.pageBase(r, "Impostazioni", "impostazioni"), Embedded: s.opt.Config.Downloader == config.DownloaderEmbedded,
		Saved: saved, Notice: notice, Down: s.opt.Settings.EngineDown(), NewPort: s.portChanger() != nil}
	ctx, cancel := context.WithTimeout(r.Context(), settingsTimeout)
	defer cancel()
	db, err := s.opt.Settings.Settings(ctx)
	if err != nil {
		s.log.Warn("settings: read", "err", err)
		s.failWith(w, r, http.StatusServiceUnavailable, "Le impostazioni non si possono leggere (vedi il log).")
		return
	}
	if saved != "" {
		if d.Above, err = s.keptAbove(ctx, r.URL.Query()); err != nil {
			s.log.Warn("settings: downloads above the maximum", "err", err)
		}
	}
	var ifaces []view.NetInterface
	if s.opt.Interfaces != nil {
		ifaces = s.opt.Interfaces()
	}
	dns, system := s.opt.Settings.DNS(ctx)
	d.Sections = view.SettingsForm(view.SettingsInput{Env: s.opt.Settings.Environment(), Getenv: s.opt.Getenv, DB: db, Shown: shown, Was: was, Errors: errs, Unset: unset,
		Interfaces: ifaces, Profile: s.profile, PlayerFree: playerFree(s.opt.Config.DataDir), Router: s.routerNow(ctx), DNS: dns, SystemDNS: system, Now: time.Now()})
	d.Env = view.EngineEnvRows(s.opt.Config)
	if s.opt.Backup != nil {
		c := s.copyState(ctx, r.URL.Query().Has("chiesta"), "impostazioni")
		d.Copy, d.Refill = &c, s.opt.Refill != nil
	}
	if s.opt.FirstRun != nil {
		d.Setup = view.SetupForm(view.SetupInput{Env: s.opt.Settings.Environment(), Getenv: s.opt.Getenv, DB: db, Shown: shown, Was: was, Errors: errs, Notes: s.keptNotes(db)})
		d.Env = slices.DeleteFunc(d.Env, func(r view.EnvRow) bool { // not of the environment alone
			_, saved := db[r.Name]
			return saved || r.Name == config.DownloadDirKey
		})
	}
	if d.Restart = s.restartBox(r.Context(), db); d.Saved == "" && r.URL.Query().Get("ripartita") == s.bootID && s.opt.Boot != nil {
		d.Saved = view.Restarted(s.opt.Boot())
	}
	s.render(w, status, "settings", "", d)
}

// keptNotes are the sentences of Options.Kept, each until its folder is saved
// again.
func (s *Server) keptNotes(db map[string]string) map[string]string {
	out := map[string]string{}
	for _, k := range s.opt.Kept {
		if db[k.Key] == k.Saved {
			out[k.Key] = k.Text
		}
	}
	return out
}

// routerNow is what the engine that runs did with the router; nothing with
// UPnP off, or from an engine that is down.
func (s *Server) routerNow(ctx context.Context) upnp.Status {
	if s.opt.Downloads == nil || s.opt.Config.Downloader != config.DownloaderEmbedded || !s.opt.Config.TorrentUPnP {
		return upnp.Status{}
	}
	st, err := s.opt.Downloads.Stats(ctx)
	if err != nil || st == nil {
		return upnp.Status{}
	}
	return view.SettingsRouter(st, time.Now())
}

// PortChanger is a DownloadClient whose port the page can change.
type PortChanger interface {
	ChangePort(ctx context.Context, w view.PortWritten) view.PortAnswer
}

// portChanger is nil when there is no embedded engine: then the page has no
// «Cambia porta».
func (s *Server) portChanger() PortChanger {
	if s.opt.Settings == nil || s.opt.Config.Downloader != config.DownloaderEmbedded {
		return nil
	}
	c, _ := s.opt.Downloads.(PortChanger)
	return c
}

// settingsPort is «Cambia porta»: another port for the values written in the
// page, which are saved by nothing here. The answer comes when the search
// ends; the search ends when the page is closed.
func (s *Server) settingsPort(w http.ResponseWriter, r *http.Request) {
	c := s.portChanger()
	if c == nil {
		s.notFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil || !r.PostForm.Has("TORRENT_PORT") || !r.PostForm.Has("TORRENT_UPNP") || !r.PostForm.Has("TORRENT_BIND") {
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
		return
	}
	env := s.opt.Settings.Environment()
	ctx, cancel := context.WithTimeout(r.Context(), settingsTimeout)
	db, err := s.opt.Settings.Settings(ctx)
	cancel()
	if err != nil {
		s.log.Warn("settings: read", "err", err)
		s.failWith(w, r, http.StatusServiceUnavailable, "Le impostazioni non si possono leggere (vedi il log).")
		return
	}
	a := c.ChangePort(r.Context(), view.PortWritten{Port: r.PostForm.Get("TORRENT_PORT"), UPnP: r.PostForm.Get("TORRENT_UPNP"),
		Bind: r.PostForm.Get("TORRENT_BIND"), Saved: view.EngineChoosesPort(env, db)})
	ctx, cancel = context.WithTimeout(r.Context(), settingsTimeout)
	defer cancel()
	a.Router = view.RouterHint(env, db, s.routerNow(ctx), time.Now())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	if s.opt.Settings == nil {
		s.notFound(w, r)
		return
	}
	s.settingsPage(w, r, http.StatusOK, nil, nil, nil, nil, s.savedMessage(r), "")
}

// settingsSave checks the form as serve checks the settings, then writes
// only what changes and removes the settings whose box of a reset is
// ticked, in one transaction; then the settings that can be applied at once
// are applied. A reset is saved with the rest, never on its own: the other
// fields keep what was typed in them.
func (s *Server) settingsSave(w http.ResponseWriter, r *http.Request) {
	if s.opt.Settings == nil {
		s.notFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), settingsTimeout)
	defer cancel()
	db, err := s.opt.Settings.Settings(ctx)
	if err != nil {
		s.log.Warn("settings: read", "err", err)
		s.failWith(w, r, http.StatusServiceUnavailable, "Le impostazioni non si possono leggere (vedi il log).")
		return
	}
	// was: the values the page was loaded with. What is sent as it was is not
	// a change, whatever the database has by now.
	sent, was := map[string]string{}, map[string]string{}
	for _, k := range config.SettingKeys {
		if v, ok := r.PostForm[k]; ok && len(v) > 0 {
			sent[k] = v[0]
		}
		if v, ok := r.PostForm[wasPrefix+k]; ok && len(v) > 0 {
			was[k] = v[0]
		}
	}
	setup := map[string]string{} // the key and the folders changed in the page
	if s.opt.FirstRun != nil {
		for _, k := range config.SetupKeys {
			v, ok := r.PostForm[k]
			if !ok || k == config.DownloaderKey || k == config.IndexersKey {
				continue
			}
			if k == config.TMDBKey { // never back in the page, not even to correct it
				if strings.TrimSpace(v[0]) != "" {
					setup[k] = v[0]
				}
				continue
			}
			sent[k] = v[0]
			if w, ok := r.PostForm[wasPrefix+k]; ok {
				was[k] = w[0]
			}
			if w, ok := was[k]; !ok || strings.TrimSpace(v[0]) != strings.TrimSpace(w) {
				setup[k] = v[0]
			}
		}
	}
	var unset []string
	ticked := map[string]bool{}
	for _, k := range r.PostForm["ripristina"] {
		if config.IsSetting(k) && !ticked[k] {
			unset, ticked[k] = append(unset, k), true
		}
	}
	ch := view.CheckSettingsForm(s.opt.Settings.Environment(), s.profile, db, view.ChangedFields(sent, was), unset)
	if len(ch.Errors) > 0 {
		s.settingsPage(w, r, http.StatusUnprocessableEntity, sent, was, ch.Errors, ticked, "", "Niente è stato salvato: correggi i valori segnati.")
		return
	}
	// The key and the folders first: they are tried for real, and refused they
	// stop the rest too. The tries have their own limits, longer than ctx.
	var first firstrun.Saved
	if len(setup) > 0 {
		if first, err = s.opt.FirstRun.Save(r.Context(), setup); err != nil {
			s.log.Warn("settings: save the key and the folders", "err", err)
			s.settingsPage(w, r, http.StatusInternalServerError, sent, was, nil, ticked, "", "Niente è stato salvato (vedi il log).")
			return
		}
		if len(first.Fields) > 0 {
			notice := "Niente è stato salvato: correggi i valori segnati."
			if setup[config.TMDBKey] != "" {
				notice += " La chiave di TMDB va riscritta."
			}
			s.settingsPage(w, r, http.StatusUnprocessableEntity, sent, was, first.Fields, ticked, "", notice)
			return
		}
		ctx, cancel = context.WithTimeout(r.Context(), settingsTimeout)
		defer cancel()
	}
	if len(ch.Set) > 0 || len(ch.Unset) > 0 {
		if err := s.opt.Settings.SaveSettings(ctx, ch.Set, ch.Unset); err != nil {
			s.log.Warn("settings: save", "err", err)
			notice := "Niente è stato salvato (vedi il log)."
			if len(first.Changed) > 0 {
				notice = "Salvata solo questa parte: " + view.SettingNames(first.Changed) + ". Il resto no (vedi il log)."
			}
			s.settingsPage(w, r, http.StatusInternalServerError, sent, was, nil, ticked, "", notice)
			return
		}
		s.log.Info("settings saved from the web", "keys", keysOf(ch.Set), "removed", ch.Unset)
	}
	if s.opt.Backup != nil && slices.Contains(first.Changed, config.BackupDirKey) {
		s.opt.Backup.Wake()
	}
	s.dlSnap.forget()
	changed := maps.Clone(ch.Set)
	for _, k := range ch.Unset {
		changed[k] = ""
	}
	q := url.Values{"salvato": {strings.Join(append(first.Changed, keysOf(changed)...), ",")}}
	if len(changed) > 0 && s.opt.Settings.EngineDown() != "" {
		q.Set("dopo", engineStopped) // nothing to apply them to
	} else if len(changed) > 0 {
		if err := s.opt.Settings.ApplySettings(ctx, ch.Config); err != nil {
			s.log.Warn("settings: apply", "err", err)
			q.Set("dopo", "1")
		}
	}
	redirect(w, r, "impostazioni?"+q.Encode())
}

// engineStopped is the value of «dopo» after a save with the engine down.
const engineStopped = "fermo"

// savedMessage is the sentence after a save or a reset, from the names of
// the settings in the address (never words taken from it).
func (s *Server) savedMessage(r *http.Request) string {
	q := r.URL.Query()
	later := q.Get("dopo")
	if !q.Has("salvato") {
		return ""
	}
	set := map[string]string{}
	for _, k := range strings.Split(q.Get("salvato"), ",") {
		if config.IsSetting(k) || config.IsSetup(k) {
			set[k] = ""
		}
	}
	if later != "" && later != engineStopped && len(set) > 0 {
		return "Salvato, si applicherà al riavvio: il motore non l'ha preso ora (vedi il log)."
	}
	var inUse map[string]bool
	ctx, cancel := context.WithTimeout(r.Context(), settingsTimeout)
	defer cancel()
	if db, err := s.opt.Settings.Settings(ctx); err == nil { // if not, the page says it
		if saved, err := s.opt.Settings.Environment().WithSettings(db); err == nil {
			inUse = view.SettingsInUse(saved, s.opt.Settings.InUse(s.opt.Config))
		}
	}
	return view.SettingsSaved(set, later == engineStopped, inUse)
}

func keysOf(m map[string]string) []string {
	var out []string
	for _, k := range config.SettingKeys {
		if _, ok := m[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

// playerFree is the disk free where the pieces of the player are; 0: not known.
func playerFree(dir string) int64 {
	n, err := download.FreeSpace(dir)
	if err != nil {
		return 0
	}
	return n
}
