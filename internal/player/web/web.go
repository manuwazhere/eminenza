// Package web is the window where a film is watched: a piece of page, its
// script and its style, and the answers they need. It knows nothing of the
// library: who mounts it says which file a reference of the page is, and keeps
// the positions.
//
// It has to be mounted behind the guard of the interface, which checks Host
// and Origin: what starts an ffmpeg is a POST, and the GETs work only with the
// id a POST has given. The addresses are all relative.
package web

import (
	"cmp"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/hls"
	"github.com/manuwazhere/eminenza/internal/player/plan"
	"github.com/manuwazhere/eminenza/internal/player/probe"
	"github.com/manuwazhere/eminenza/internal/player/tools"
)

//go:embed static player.html
var files embed.FS

// Static are player.js and player.css.
func Static() fs.FS {
	sub, err := fs.Sub(files, "static")
	if err != nil { // the folder is in the binary
		return files
	}
	return sub
}

// Template defines "player", the window: it goes once in a page, outside of
// what htmx replaces. A button opens it with data-guarda="reference".
func Template() string {
	b, _ := files.ReadFile("player.html") // it is in the binary
	return string(b)
}

// Item is a film or an episode of the library.
type Item struct {
	Title     string // of the film, with its year, or of the show
	Poster    string // the address of its picture; empty: none
	Short     string // the title of a film on a narrow screen
	Episode   string // "S01E03 · Il titolo", the line under the show; empty for a film
	Path      string
	Key       string // of its position
	Subtitles []SubtitleFile
}

// name is the item in the log.
func (i Item) name() string {
	if i.Episode == "" {
		return i.Title
	}
	return i.Title + " · " + i.Episode
}

// SubtitleFile is a subtitle beside the video.
type SubtitleFile struct {
	Path     string
	Language string // ISO 639-1
	Forced   bool
}

// Step is the episode before or after another one.
type Step struct {
	Ref  string `json:"ref"`  // empty: there is nothing to open
	Code string `json:"code"` // S01E05; empty when it is not known
	Text string `json:"text"` // what it is, or why it cannot be opened
	Name string `json:"name,omitempty"`
}

// ErrNotFound is a reference to nothing.
var ErrNotFound = errors.New("not in the library")

// Config is what New needs.
type Config struct {
	// Find turns a reference of the page into a film. The page never sends a
	// path, nor an id that may be given to another film later.
	Find func(ctx context.Context, ref string) (Item, error)
	// Beside are the episodes around one, nil for a film. Without it there are none.
	Beside    func(ctx context.Context, ref string) (before, after *Step, err error)
	Positions Positions
	Manager   *hls.Manager
	Tools     tools.Report
	Log       *slog.Logger
}

// Handler answers under player/.
type Handler struct {
	cfg    Config
	mux    *http.ServeMux
	subs   *extractor
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu     sync.Mutex
	views  map[string]*view
	probed map[fileKey]probe.File
}

type fileKey struct {
	path  string
	size  int64
	mtime time.Time
}

// view is somebody watching something.
type view struct {
	item    Item
	key     fileKey
	info    os.FileInfo
	file    probe.File
	direct  bool // else it is a session of the Manager, with the same id
	sign    time.Time
	paused  time.Time     // since when it is in pause; zero while it goes
	trouble string        // the last thing that went wrong
	watched time.Duration // really watched up to the last writing: without more, nothing is written (fresh)
	ended   bool          // its end was written
	unsaved bool          // that its position is not written is in the log
	told    string        // the last one in the log: the browser asks again, the log says it once
}

const (
	maxViews  = 200
	forgotten = 12 * time.Hour
)

// New makes the handler. Close it before the Manager.
func New(cfg Config) *Handler {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	h := &Handler{cfg: cfg, mux: http.NewServeMux(), views: map[string]*view{}, probed: map[fileKey]probe.File{}}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	h.subs = &extractor{ffmpeg: cfg.Tools.FFmpeg.Path, ctx: h.ctx, wg: &h.wg, films: map[fileKey]*extraction{}}
	h.mux.HandleFunc("POST /player/film", h.film)
	h.mux.HandleFunc("POST /player/accanto", h.beside)
	h.mux.HandleFunc("POST /player/apri", h.open)
	h.mux.HandleFunc("POST /player/segno", h.sign)
	h.mux.HandleFunc("POST /player/fine", h.end)
	h.mux.HandleFunc("GET /player/v/{id}/{name}", h.media)
	h.mux.HandleFunc("GET /player/v/{id}/sottotitoli/{n}", h.subtitle)
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

// present is how long after its last sign a page is still taken for open.
const present = time.Minute

// Watching is since when each film open now is in pause, the longest first and
// those that go last, with a zero time; never which film it is (message 652, 4).
func (h *Handler) Watching() []time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	var list []time.Time
	for _, v := range h.views {
		if time.Since(v.sign) < present {
			list = append(list, v.paused)
		}
	}
	slices.SortFunc(list, func(a, b time.Time) int {
		if a.IsZero() != b.IsZero() {
			if a.IsZero() {
				return 1
			}
			return -1
		}
		return a.Compare(b)
	})
	return list
}

// Close stops the programs of the handler and waits for them.
func (h *Handler) Close() {
	h.subs.mu.Lock() // nobody is starting one
	h.cancel()
	h.subs.mu.Unlock()
	h.wg.Wait()
}

type choice struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Disabled bool   `json:"disabled,omitempty"`
	Detail   string `json:"detail"` // the same track in the «Informazioni sul video»
	// What the choice was, for the next episode: its tracks have other numbers.
	Language string `json:"language"`
	Kind     string `json:"kind"` // forced, deaf, comment; "" for the usual one
}

type besideAnswer struct {
	Before *Step `json:"before"` // both null for a film
	After  *Step `json:"after"`
}

type filmAnswer struct {
	besideAnswer
	Title     string         `json:"title"`
	Short     string         `json:"short"`
	Episode   string         `json:"episode,omitempty"`
	Poster    string         `json:"poster,omitempty"`
	Duration  float64        `json:"duration"`
	Audio     []choice       `json:"audio"`
	AudioPick string         `json:"audioPick"`
	Subtitles []choice       `json:"subtitles"`
	SubPick   string         `json:"subPick"`
	Ask       plan.Questions `json:"ask"`
	Resume    float64        `json:"resume"`            // 0 = from the beginning
	Credits   float64        `json:"credits,omitempty"` // where the end titles begin, when a chapter says it
	// Jumps is the codec of a film whose jumps may be too much for some
	// devices, "" for the others.
	Jumps string `json:"jumps"`
	// Info is what the file is, for the «Informazioni sul video».
	Info []infoGroup `json:"info"`
}

// film says what there is to watch and what to ask the browser.
func (h *Handler) film(w http.ResponseWriter, r *http.Request) {
	item, err := h.cfg.Find(r.Context(), r.FormValue("ref"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	f, _, _, err := h.probe(r.Context(), item.Path)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	a := filmAnswer{besideAnswer: h.around(r), Title: item.Title, Poster: item.Poster, Short: cmp.Or(item.Short, item.Title), Episode: item.Episode, Duration: f.Duration.Seconds(), Ask: plan.Ask(f), AudioPick: strconv.Itoa(plan.PickAudio(f, "it")), Info: about(filepath.Base(item.Path), f)}
	language := ""
	for _, t := range f.Audio {
		id := strconv.Itoa(t.Index)
		c := choice{ID: id, Label: audioLabel(t), Detail: audioDetail(f, t), Language: t.Language}
		if t.Commentary || t.Described {
			c.Kind = "comment"
		}
		a.Audio = append(a.Audio, c)
		if id == a.AudioPick {
			language = t.Language
		}
	}
	a.Subtitles, a.SubPick = h.subtitles(item, f, language)
	if p, ok, err := h.cfg.Positions.Load(r.Context(), item.Key); err != nil {
		h.cfg.Log.Warn("player: position not read", "err", err) // the film can be watched all the same
	} else if ok && p.At > 0 {
		if f.Duration > 0 { // a shorter version may have come since: past its end, or on its end titles
			p.Duration = f.Duration
		}
		if !p.seen() {
			a.Resume = p.At.Seconds()
		}
	}
	if f.Video != nil {
		if open, err := h.cfg.Manager.OpenGOP(r.Context(), hls.Film{Path: item.Path, File: f, Plan: plan.Plan{Video: f.Video.Index}}); err != nil {
			h.cfg.Log.Debug("player: no index", "film", item.Path, "err", err)
		} else if open {
			a.Jumps = f.Video.Codec
		}
	}
	a.Credits = credits(f).Seconds()
	reply(w, a)
}

// creditsTitle is the name of a chapter of the end titles, whole.
var creditsTitle = regexp.MustCompile(`(?i)^\s*(?:(?:end|closing|final)\s+)?(?:credits?|titles)(?:\s+roll)?\s*$|^\s*(?:titoli|crediti)\s+(?:di\s+coda|finali)\s*$|^\s*(?:outro|ending)\s*$`)

// credits is where the end titles begin: at a chapter with their name in the
// last 15% of the film; 0 when there is none.
func credits(f probe.File) time.Duration {
	for _, c := range f.Chapters {
		if creditsTitle.MatchString(c.Title) && c.Start >= f.Duration*85/100 && c.Start < f.Duration {
			return c.Start
		}
	}
	return 0
}

// around asks for the episodes before and after. The film can be watched
// without them.
func (h *Handler) around(r *http.Request) (a besideAnswer) {
	if h.cfg.Beside == nil {
		return a
	}
	var err error
	if a.Before, a.After, err = h.cfg.Beside(r.Context(), r.FormValue("ref")); err != nil {
		h.cfg.Log.Warn("player: episodes around not read", "err", err)
	}
	return a
}

// beside says them again: at the end of an episode the next one may have come.
func (h *Handler) beside(w http.ResponseWriter, r *http.Request) { reply(w, h.around(r)) }

// subtitles lists the ones beside the film (f0, f1…) and in it (s3, s4…). The
// one to begin with is the forced one in the language that is heard: it has
// only what the film itself leaves untranslated.
func (h *Handler) subtitles(item Item, f probe.File, heard string) (list []choice, pick string) {
	add := func(id, language string, forced, deaf, readable bool) {
		c := choice{ID: id, Label: subtitleLabel(language, forced, deaf), Detail: subtitleDetail(language, forced, deaf), Disabled: !readable, Language: language}
		switch {
		case forced:
			c.Kind = "forced"
		case deaf:
			c.Kind = "deaf"
		}
		if !readable {
			c.Label += ": a immagini, non ancora"
		}
		if forced && readable && pick == "" && language != "" && language == heard {
			pick = id
		}
		list = append(list, c)
	}
	for i, s := range item.Subtitles {
		add("f"+strconv.Itoa(i), s.Language, s.Forced, false, true)
	}
	for _, s := range f.Subtitles {
		add("s"+strconv.Itoa(s.Index), s.Language, s.Forced, s.HearingImpaired, h.cfg.Tools.Can.ToText(s.Codec))
	}
	return list, pick
}

type openAnswer struct {
	ID     string    `json:"id,omitempty"`
	Source string    `json:"src,omitempty"`
	Mode   plan.Mode `json:"mode"`
	Reason string    `json:"reason"`
	// Notices are said over the picture for a moment when it begins.
	Notices []string `json:"notices,omitempty"`
	How     string   `json:"how,omitempty"` // the same as Mode, in the «Informazioni sul video»
}

// notices are what a person may see or hear and ask why.
func notices(f probe.File, p plan.Plan) (list []string) {
	if f.Video != nil && f.Video.Interlaced {
		list = append(list, "Registrazione TV: nei movimenti si possono vedere delle righe")
	}
	if p.Mode == plan.Audio {
		list = append(list, "Audio convertito in AAC")
	}
	return list
}

// open decides how the film goes to this browser, and begins.
func (h *Handler) open(w http.ResponseWriter, r *http.Request) {
	item, err := h.cfg.Find(r.Context(), r.FormValue("ref"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	f, key, info, err := h.probe(r.Context(), item.Path)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	audio, err := strconv.Atoi(r.FormValue("audio"))
	if err != nil {
		audio = plan.PickAudio(f, "it")
	}
	if r.FormValue("pezzi") == "1" { // the device needs the help that only the pieces give with the jumps
		r.Form.Del("file")
	}
	b := plan.Browser{Files: set(r.Form["file"]), Pieces: set(r.Form["pezzo"]), HLS: r.FormValue("hls") == "1"}
	p := plan.Decide(f, b, h.cfg.Tools.Can, audio)
	a := openAnswer{Mode: p.Mode, Reason: p.Reason}
	v := &view{item: item, key: key, info: info, file: f, sign: time.Now()}
	switch {
	case !p.Playable():
		reply(w, a)
		return
	case p.Mode == plan.Direct:
		var raw [16]byte
		_, _ = rand.Read(raw[:]) // never fails, by its documentation
		a.ID, v.direct = hex.EncodeToString(raw[:]), true
		a.Source = "player/v/" + a.ID + "/film"
	default:
		if a.ID, err = h.cfg.Manager.Open(r.Context(), hls.Film{Path: item.Path, File: f, Plan: p, OnlyIDR: r.FormValue("idr") == "1" && f.Video.Codec == "h264"}, 0); err != nil {
			h.fail(w, r, err)
			return
		}
		a.Source = "player/v/" + a.ID + "/index.m3u8"
	}
	a.Notices, a.How = notices(f, p), how(p.Mode)
	// The same page may open the film again (another audio track): what it watched
	// before is written already.
	v.watched, _ = seconds(cmp.Or(r.FormValue("visti"), "0"))
	h.mu.Lock()
	h.forget()
	h.views[a.ID] = v
	h.mu.Unlock()
	h.cfg.Log.Info("player: a film is opened", "film", item.name(), "mode", p.Mode, "audio", p.Audio)
	reply(w, a)
}

func set(l []string) map[string]bool {
	m := map[string]bool{}
	for _, s := range l {
		m[s] = true
	}
	return m
}

// forget drops the old views. Called with the lock.
func (h *Handler) forget() {
	for id, v := range h.views {
		if time.Since(v.sign) > forgotten {
			delete(h.views, id)
		}
	}
	for len(h.views) >= maxViews {
		oldest := ""
		for id, v := range h.views {
			if oldest == "" || v.sign.Before(h.views[oldest].sign) {
				oldest = id
			}
		}
		delete(h.views, oldest)
	}
}

func (h *Handler) view(id string) (*view, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.views[id]
	return v, ok
}

// sign is the page saying where it is, every fifteen seconds or so. The answer
// is what went wrong since the last time, which a browser does not tell the
// page.
func (h *Handler) sign(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	text := ""
	h.mu.Lock()
	v, ok := h.views[id]
	if ok {
		text, v.trouble, v.sign = v.trouble, "", time.Now()
		if r.FormValue("guarda") == "1" {
			v.paused = time.Time{}
		} else if v.paused.IsZero() {
			v.paused = v.sign
		}
	}
	h.mu.Unlock()
	if !ok {
		reply(w, map[string]string{"text": hls.Text(hls.ErrUnknown)})
		return
	}
	if !v.direct {
		if err := h.cfg.Manager.Sign(id, r.FormValue("guarda") == "1"); err != nil && text == "" {
			text = hls.Text(err)
		}
	}
	h.save(r, v)
	reply(w, map[string]string{"text": text})
}

// end is the page saying goodbye.
func (h *Handler) end(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	if v, ok := h.view(id); ok {
		h.save(r, v)
		h.mu.Lock()
		delete(h.views, id)
		h.mu.Unlock()
		h.cfg.Manager.End(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) save(r *http.Request, v *view) {
	at, err1 := seconds(r.FormValue("punto"))
	watched, err2 := seconds(r.FormValue("visti"))
	if err1 != nil || err2 != nil || at > v.file.Duration+time.Minute {
		return
	}
	p := Position{At: at, Duration: v.file.Duration, When: time.Now()}
	ended := r.FormValue("finito") == "1"
	if !h.fresh(v, watched, ended && p.atEnd()) {
		return
	}
	// The page may be closing: the position is written all the same.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	if err := keep(ctx, h.cfg.Positions, v.item.Key, p, watched, ended); err != nil {
		h.mu.Lock()
		again := v.unsaved
		v.unsaved = true
		v.watched, v.ended = 0, false // the next time all of it is written
		h.mu.Unlock()
		if !again { // every fifteen seconds is too often to say it
			h.cfg.Log.Warn("player: position not written", "film", v.item.name(), "err", err)
		}
	}
}

// fresh reports whether a page has something to write: it watched more than the
// last time it said so, or it came to the end, once. A film left in pause says
// where it is as well, for hours, and it would take the place of what is watched
// elsewhere meanwhile (message 660, 2).
func (h *Handler) fresh(v *view, watched time.Duration, end bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if v.ended && !end && watched < v.watched {
		v.watched, v.ended = 0, false // it went on after its end: the page counts again
	}
	if watched <= v.watched && (!end || v.ended) {
		return false
	}
	v.watched, v.ended = max(watched, v.watched), end
	return true
}

func seconds(s string) (time.Duration, error) {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	if !(n >= 0 && n < 1e6) {
		return 0, fmt.Errorf("%v seconds", n)
	}
	return time.Duration(n * float64(time.Second)), nil
}

// media gives the film, whole or in pieces.
func (h *Handler) media(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	v, ok := h.view(id)
	if !ok {
		http.Error(w, hls.Text(hls.ErrUnknown), http.StatusNotFound)
		return
	}
	var err error
	if v.direct {
		err = whole(w, r, v)
	} else {
		err = h.cfg.Manager.Serve(w, r, id, r.PathValue("name"))
	}
	if err != nil && r.Context().Err() == nil {
		text := hls.Text(err)
		h.mu.Lock()
		again := v.told == text
		v.trouble, v.told = text, text
		h.mu.Unlock()
		if !again {
			h.cfg.Log.Info("player: something not given", "film", v.item.name(), "what", r.PathValue("name"), "err", err)
		}
	}
}

// whole gives the file as it is.
func whole(w http.ResponseWriter, r *http.Request, v *view) error {
	if r.PathValue("name") != "film" {
		http.NotFound(w, r)
		return nil
	}
	f, err := os.Open(v.key.path)
	if err != nil {
		http.Error(w, hls.Text(hls.ErrChanged), http.StatusNotFound)
		return fmt.Errorf("open the film: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, v.info) || info.Size() != v.info.Size() {
		// A browser that has half of a film would go on with half of another.
		http.Error(w, hls.Text(hls.ErrChanged), http.StatusNotFound)
		return hls.ErrChanged
	}
	kind := "video/mp4"
	if v.file.Container == probe.Matroska {
		kind = "video/x-matroska"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(hls.Steady(w, r.Context()), r, "", info.ModTime(), f)
	return nil
}

// subtitle gives one as WebVTT, and may take its time.
func (h *Handler) subtitle(w http.ResponseWriter, r *http.Request) {
	v, ok := h.view(r.PathValue("id"))
	n := r.PathValue("n")
	number, err := strconv.Atoi(strings.TrimLeft(n, "fs"))
	if !ok || err != nil || number < 0 {
		http.NotFound(w, r)
		return
	}
	var out []byte
	switch {
	case n[0] == 'f' && number < len(v.item.Subtitles):
		out, err = beside(v.item.Subtitles[number].Path)
	case n[0] == 's' && slices.ContainsFunc(v.file.Subtitles, func(s probe.Subtitle) bool { return s.Index == number && s.Text() }):
		out, err = h.subs.vtt(r.Context(), v.key, v.file, number)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		h.cfg.Log.Warn("player: subtitles not given", "film", v.item.name(), "err", err)
		http.Error(w, "Questi sottotitoli non si riescono a leggere.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = hls.Steady(w, r.Context()).Write(out)
}

// probe looks inside a file, once.
func (h *Handler) probe(ctx context.Context, path string) (probe.File, fileKey, os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return probe.File{}, fileKey{}, nil, fmt.Errorf("open the film: %w", err)
	}
	key := fileKey{path, info.Size(), info.ModTime()}
	h.mu.Lock()
	f, ok := h.probed[key]
	h.mu.Unlock()
	if ok {
		return f, key, info, nil
	}
	if f, err = (probe.Prober{Path: h.cfg.Tools.FFprobe.Path}).File(ctx, path); err != nil {
		return probe.File{}, key, nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.probed) >= maxViews {
		clear(h.probed)
	}
	h.probed[key] = f
	return f, key, info, nil
}

// fail answers an error with a sentence for the page: {"text": …}.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
		return
	}
	status, text := http.StatusInternalServerError, "Questo film non si riesce ad aprire."
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, os.ErrNotExist):
		status, text = http.StatusNotFound, "Questo film non è più nella libreria: ricarica la pagina."
	case errors.Is(err, probe.ErrUnreadable):
		text = "Questo file è rovinato o non è un video."
	case errors.As(err, new(*hls.Refusal)), errors.Is(err, hls.ErrClosed):
		status, text = http.StatusServiceUnavailable, hls.Text(err)
	case errors.Is(err, hls.ErrNoIndex):
		text = hls.Text(err)
	}
	h.cfg.Log.Info("player: a film is not opened", "err", err)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"text": text})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v) // the browser is gone, if it fails
}
