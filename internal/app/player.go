package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/player/hls"
	"github.com/manuwazhere/eminenza/internal/player/tools"
	playerweb "github.com/manuwazhere/eminenza/internal/player/web"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// Player is the player in the browser: the addresses under player/, with the
// library and the database behind them. ffmpeg is a program of the system: it
// is looked for in the background, so that a slow one does not hold the start.
type Player struct {
	on     bool // the setting
	cancel context.CancelFunc
	ready  chan struct{} // closed when the search is over, one way or the other

	// Written before ready is closed, read after.
	report  tools.Report
	problem string // why it does not work although ffmpeg is there
	manager *hls.Manager
	handler *playerweb.Handler
	library *playerLibrary
}

// NewPlayer starts it. Only serve does, which holds serve.lock: the folder of
// the pieces is of one process. Close it after the HTTP server and before the
// database.
func NewPlayer(cfg config.Config, st *store.Store, log *slog.Logger) *Player {
	ctx, cancel := context.WithCancel(context.Background())
	p := &Player{on: cfg.Player, cancel: cancel, ready: make(chan struct{})}
	dir := filepath.Join(cfg.DataDir, "player")
	go func() {
		defer close(p.ready)
		p.start(ctx, cfg, dir, st, log)
		if p.handler == nil { // hls.New has not cleaned what a crash left
			if err := hls.Clean(dir); err != nil {
				log.Warn("player: old pieces stay on the disk", "err", err)
			}
		}
	}()
	return p
}

func (p *Player) start(ctx context.Context, cfg config.Config, dir string, st *store.Store, log *slog.Logger) {
	if !p.on {
		log.Info("player disabled (PLAYER=off)")
		return
	}
	report, err := tools.Find(ctx, tools.Config{FFmpeg: cfg.FFmpegPath, FFprobe: cfg.FFprobePath, Never: cfg.OthersFolders()})
	if err != nil {
		return // closing
	}
	p.report = report
	for _, n := range report.Notes {
		log.Warn("player: " + n.Text)
	}
	if !report.FFprobe.Found() {
		return
	}
	m, err := hls.New(hls.Config{Dir: dir, FFmpeg: report.FFmpeg.Path, FFprobe: report.FFprobe.Path, Log: log,
		Space: func(ctx context.Context) int64 {
			values, err := st.Settings(ctx)
			if err != nil {
				log.Warn("player: settings not read", "err", err)
			}
			return cfg.PlayerSpaceWith(values)
		}})
	if err != nil {
		log.Error("player disabled", "err", err)
		p.problem = "la cartella dei pezzi, player dentro DATA_DIR, non si può preparare"
		return
	}
	p.manager = m
	p.library = &playerLibrary{st: st, movies: cfg.MoviesDir, tv: cfg.TVDir}
	p.handler = playerweb.New(playerweb.Config{Find: p.library.find, Beside: p.library.beside,
		Positions: positions{st}, Manager: m, Tools: report, Log: log})
	log.Info("player ready", "ffmpeg", report.FFmpeg.Path, "version", report.FFmpeg.Version, "ffprobe", report.FFprobe.Path)
}

// Close stops every ffmpeg and waits for them.
func (p *Player) Close() error {
	p.cancel()
	<-p.ready
	if p.handler == nil {
		return nil
	}
	p.handler.Close()
	return p.manager.Close()
}

func (p *Player) searching() bool {
	select {
	case <-p.ready:
		return false
	default:
		return true
	}
}

// ServeHTTP answers under player/. It has to be behind the guard of the
// interface.
func (p *Player) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	text := "Il player è spento: la pagina Stato dice perché."
	switch {
	case p.searching():
		text = "Il player si sta preparando: riprova fra qualche secondo."
	case p.handler != nil:
		p.handler.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]string{"text": text})
}

// Status is for the Stato page.
func (p *Player) Status() view.PlayerStatus {
	st := view.PlayerStatus{On: p.on, Searching: p.on && p.searching()}
	if !p.on || st.Searching {
		return st
	}
	st.Report, st.Problem, st.Works = p.report, p.problem, p.handler != nil
	if st.Works {
		m := p.manager.Status()
		st.Watching, st.Working, st.Bytes = p.handler.Watching(), m.Working, m.Bytes
	}
	return st
}

// PlayerRef is how a page names a film (season and episode 0) or an episode of
// a request to the player: "12", or "12-1-3".
func PlayerRef(request int64, season, episode int) string {
	if season == 0 && episode == 0 {
		return strconv.FormatInt(request, 10)
	}
	return fmt.Sprintf("%d-%d-%d", request, season, episode)
}

func parsePlayerRef(ref string) (request int64, season, episode int, ok bool) {
	if n, err := fmt.Sscanf(ref, "%d-%d-%d", &request, &season, &episode); err != nil || n != 3 {
		season, episode = 0, 0
		if request, err = strconv.ParseInt(ref, 10, 64); err != nil {
			return 0, 0, 0, false
		}
	}
	// Only as we write them: no signs, spaces, or anything after.
	return request, season, episode, request > 0 && season >= 0 && episode >= 0 && PlayerRef(request, season, episode) == ref
}

// playerLibrary finds the files of the library.
type playerLibrary struct {
	st         *store.Store
	movies, tv string
}

func (l *playerLibrary) find(ctx context.Context, ref string) (playerweb.Item, error) {
	none := fmt.Errorf("%.40q: %w", ref, playerweb.ErrNotFound)
	id, season, episode, ok := parsePlayerRef(ref)
	if !ok {
		return playerweb.Item{}, none
	}
	req, err := l.st.Request(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return playerweb.Item{}, none
	}
	if err != nil {
		return playerweb.Item{}, err
	}
	film := req.Kind == string(tmdb.KindMovie)
	if film != (season == 0 && episode == 0) {
		return playerweb.Item{}, none
	}
	imports, err := l.st.Imports(ctx, id)
	if err != nil {
		return playerweb.Item{}, err
	}
	// The newest first: while a version takes the place of another one there
	// may be the rows of both.
	slices.SortFunc(imports, newestFirst)
	for _, im := range imports {
		if im.Season != season {
			continue
		}
		episodes := l.episodes(req, im)
		if !slices.Contains(episodes, episode) || !l.there(req, im) {
			continue
		}
		title, line := view.NameYear(req), ""
		if !film {
			known, err := l.st.Episodes(ctx, id)
			if err != nil {
				return playerweb.Item{}, err
			}
			title, line = req.Title, view.WatchLine(season, episodes, known)
		}
		return playerweb.Item{Title: title, Short: req.Title, Episode: line, Poster: tmdb.ImageURL(req.PosterPath, "w342"), Path: im.Dest, Subtitles: subtitlesBeside(im.Dest),
			Key: watchedKey(store.WatchedKey{Kind: req.Kind, TMDBID: req.TMDBID, Season: season, Episode: slices.Min(episodes)})}, nil
	}
	return playerweb.Item{}, none
}

// episodes are those of the video im of req, 0 for a film; none of a subtitle.
func (l *playerLibrary) episodes(req store.Request, im store.Import) []int {
	switch {
	case library.IsSubtitle(im.Dest):
		return nil
	case req.Kind == string(tmdb.KindMovie):
		return []int{0}
	}
	return requests.ImportedEpisodes(im)
}

// there reports whether the file of im is on the disk, inside the library.
func (l *playerLibrary) there(req store.Request, im store.Import) bool {
	root := l.tv
	if req.Kind == string(tmdb.KindMovie) {
		root = l.movies
	}
	if !library.Inside(root, im.Dest) {
		return false
	}
	info, err := os.Stat(im.Dest)
	return err == nil && info.Mode().IsRegular()
}

// files are the videos of req that find would open, each once.
func (l *playerLibrary) files(ctx context.Context, req store.Request) ([]view.WatchFile, error) {
	imports, err := l.st.Imports(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(imports, newestFirst)
	var out []view.WatchFile
	for _, im := range imports {
		eps := l.episodes(req, im)
		if len(eps) == 0 {
			continue
		}
		f := view.WatchFile{Season: im.Season, First: slices.Min(eps), Last: slices.Max(eps)}
		if _, twice := view.FileOf(out, f.Season, f.First); twice || !l.there(req, im) {
			continue
		}
		f.Ref = PlayerRef(req.ID, f.Season, f.First)
		out = append(out, f)
	}
	return out, nil
}

// beside are the episodes before and after the file of ref, in the library or
// not; none of a film.
func (l *playerLibrary) beside(ctx context.Context, ref string) (before, after *playerweb.Step, err error) {
	id, season, episode, ok := parsePlayerRef(ref)
	if !ok || season == 0 && episode == 0 {
		return nil, nil, nil
	}
	req, err := l.st.Request(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	files, err := l.files(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	known, err := l.st.Episodes(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	b, a := view.Beside(season, episode, files, known)
	return (*playerweb.Step)(&b), (*playerweb.Step)(&a), nil
}

// Files are the videos of a request that can be watched now: none while the
// player does not work.
func (p *Player) Files(ctx context.Context, req store.Request) ([]view.WatchFile, error) {
	if p.searching() || p.handler == nil {
		return nil, nil
	}
	return p.library.files(ctx, req)
}

func newestFirst(a, b store.Import) int {
	if c := b.At.Compare(a.At); c != 0 {
		return c
	}
	return cmp.Compare(b.ID, a.ID)
}

// subtitlesBeside finds film.srt, film.it.srt, film.en.forced.srt next to
// film.mkv: those of the import, and those somebody has put there. A folder
// that cannot be read has none.
func subtitlesBeside(video string) []playerweb.SubtitleFile {
	entries, err := os.ReadDir(filepath.Dir(video))
	if err != nil {
		return nil
	}
	base := strings.TrimSuffix(filepath.Base(video), filepath.Ext(video))
	var out []playerweb.SubtitleFile
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), base+".")
		if !ok || !e.Type().IsRegular() {
			continue
		}
		words := strings.Split(strings.ToLower(rest), ".")
		switch words[len(words)-1] {
		case "srt", "ass", "ssa", "vtt":
		default:
			continue
		}
		s := playerweb.SubtitleFile{Path: filepath.Join(filepath.Dir(video), e.Name())}
		for _, w := range words[:len(words)-1] {
			switch w {
			case "it", "ita":
				s.Language = "it"
			case "en", "eng":
				s.Language = "en"
			case "forced":
				s.Forced = true
			}
		}
		out = append(out, s)
	}
	return out
}

// positions keeps where people are in the table watched.
type positions struct{ st *store.Store }

func watchedKey(k store.WatchedKey) string {
	return fmt.Sprintf("%s/%d/%d/%d", k.Kind, k.TMDBID, k.Season, k.Episode)
}

func parseWatchedKey(key string) (k store.WatchedKey, err error) {
	kind, rest, _ := strings.Cut(key, "/")
	k.Kind = kind
	if _, err := fmt.Sscanf(rest, "%d/%d/%d", &k.TMDBID, &k.Season, &k.Episode); err != nil {
		return k, fmt.Errorf("position key %q: %w", key, err)
	}
	return k, nil
}

func (p positions) Load(ctx context.Context, key string) (playerweb.Position, bool, error) {
	k, err := parseWatchedKey(key)
	if err != nil {
		return playerweb.Position{}, false, err
	}
	w, ok, err := p.st.Watched(ctx, k)
	return playerweb.Position{At: w.Position, Duration: w.Duration, When: w.WatchedAt}, ok, err
}

func (p positions) Save(ctx context.Context, key string, at playerweb.Position) error {
	k, err := parseWatchedKey(key)
	if err != nil {
		return err
	}
	return p.st.SavePosition(ctx, k, at.At, at.Duration, at.When)
}

func (p positions) Finish(ctx context.Context, key string, at playerweb.Position) error {
	k, err := parseWatchedKey(key)
	if err != nil {
		return err
	}
	return p.st.MarkSeen(ctx, k, at.Duration, at.When)
}
