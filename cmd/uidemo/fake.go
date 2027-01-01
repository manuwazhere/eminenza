package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"math"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

// sim is a simulated torrent client and settings store: the torrents move
// with the clock at every reading, nothing touches a disk or the network.
type sim struct {
	mu        sync.Mutex
	env       config.Config
	db        map[string]string
	cfg       config.Config // env with db: what is in force
	torrents  []*ft
	last      time.Time
	failUntil time.Time
	// the counters of all time, and when the engine started
	allDown, allUp float64
	started        time.Time
}

// ft is a fake torrent.
type ft struct {
	hash, name string
	size       int64
	role       download.Role
	reqID      int64
	reqTitle   string
	added      time.Time
	completed  time.Time
	done       float64 // 0 to 1
	uploaded   int64
	downloaded int64
	paused     bool
	ignoreMax  bool
	metaAt     time.Time // no metadata before it
	checkUntil time.Time
	missing    bool
	stalled    bool // no seed has the missing pieces
	baseDown   float64
	baseUp     float64
	peers      int
	seeds      int
	content    string
	files      []fileSpec
	trackers   []string
	phase      float64
	// now, for the reading: speeds of the last step
	down, up float64
	queued   bool
}

type fileSpec struct {
	name string
	frac float64
}

const mb = 1e6

func hashOf(name string) string {
	s := sha1.Sum([]byte(name))
	return hex.EncodeToString(s[:])
}

var demoTrackers = []string{"udp://tracker.example.org:1337/announce", "https://tracker.example.net/announce", "udp://open.example.com:6969/announce"}

// demoStates gives each tracker of the demo a state of its own.
func demoStates(urls []string) []download.Tracker {
	states := []download.TrackerState{download.TrackerAnswered, download.TrackerFailing, download.TrackerUnresolved}
	var out []download.Tracker
	for i, u := range urls {
		out = append(out, download.Tracker{URL: u, State: states[i%len(states)]})
	}
	return out
}

func newSim(now time.Time, env config.Config) *sim {
	s := &sim{env: env, last: now, started: now, allDown: 4.51e12, allUp: 2.1e12, db: map[string]string{"SEED_RATIO_MAX": "2.5", "TORRENT_DOWNLOAD_KIB": "30000"}}
	s.cfg, _ = env.WithSettings(s.db)
	root := env.DownloadDir
	add := func(t *ft, ago time.Duration) {
		t.hash = hashOf(t.name)
		t.added = now.Add(-ago)
		if t.content == "" {
			t.content = root + "/" + t.name
		}
		if len(t.files) == 0 {
			t.files = []fileSpec{{t.name, 1}}
		}
		if t.trackers == nil {
			t.trackers = demoTrackers[:1+len(s.torrents)%3]
		}
		t.phase = float64(len(s.torrents))
		t.downloaded = int64(t.done * float64(t.size))
		if t.done >= 1 && t.completed.IsZero() {
			t.completed = t.added.Add(40 * time.Minute)
		}
		s.torrents = append(s.torrents, t)
	}
	add(&ft{name: "archlinux-2026.11.01-x86_64.iso", size: 1_340 * mb, role: download.RoleManual, done: 1, uploaded: int64(2.5 * 1340 * mb), peers: 6, seeds: 0, baseUp: 1.1 * mb}, 9*24*time.Hour)
	add(&ft{name: "ubuntu-24.04.3-desktop-amd64.iso", size: 6_200 * mb, role: download.RoleManual, done: 1, uploaded: int64(1.4 * 6200 * mb), peers: 12, baseUp: 1.2 * mb}, 30*time.Hour)
	add(&ft{name: "Elephants.Dream.2006.1080p.BluRay.x264-DEMO", size: 815 * mb, role: download.RoleManaged, reqID: 4, reqTitle: "Elephants Dream (2006)", done: 1, uploaded: int64(0.6 * 815 * mb), peers: 5, baseUp: 600_000,
		files: []fileSpec{{"Elephants.Dream.2006.1080p.BluRay.x264-DEMO/Elephants.Dream.2006.1080p.mkv", .98}, {"Elephants.Dream.2006.1080p.BluRay.x264-DEMO/Elephants.Dream.2006.ita.srt", .02}}}, 20*time.Hour)
	add(&ft{name: "Night.of.the.Living.Dead.1968.1080p.ITA.ENG.x264", size: 1_900 * mb, role: download.RoleRetiring, done: 1, uploaded: int64(0.94 * 1900 * mb), peers: 9, baseUp: 2 * mb}, 50*time.Hour)
	add(&ft{name: "La.Grande.Avventura.Della.Natura.Selvaggia.Documentario.Completo.Parte.Uno.E.Due.2024.1080p.WEB-DL.ITA.ENG.AAC.H264-GRUPPO", size: 7_800 * mb, role: download.RoleManaged, reqID: 9, reqTitle: "La grande avventura (2024)", done: 1, uploaded: int64(1.05 * 7800 * mb), peers: 3, baseUp: 300_000}, 4*24*time.Hour)
	add(&ft{name: "vecchio-backup-film.tar", size: 2_100 * mb, role: download.RoleManual, done: 1, uploaded: int64(1.2 * 2100 * mb), content: "/srv/altro/vecchio-backup-film.tar"}, 60*24*time.Hour)
	add(&ft{name: "Spring.2019.1080p.WEB-DL.x264", size: 1_100 * mb, role: download.RoleManual, done: 1, uploaded: int64(0.3 * 1100 * mb), missing: true, files: []fileSpec{{"Spring.2019.1080p.WEB-DL.x264/Sample/sample.mkv", .04}, {"Spring.2019.1080p.WEB-DL.x264/Spring.2019.1080p.WEB-DL.x264.mkv", .9}, {"Spring.2019.1080p.WEB-DL.x264/Spring.ita.srt", .06}}}, 6*24*time.Hour)
	add(&ft{name: "Il.Monello.1921.720p.ITA.x264", size: 1_450 * mb, role: download.RoleManaged, reqID: 11, reqTitle: "Il monello (1921)", done: .45, paused: true,
		files: []fileSpec{{"Il.Monello.1921.720p.ITA.x264/Il.Monello.1921.720p.mkv", .97}, {"Il.Monello.1921.720p.ITA.x264/extra/locandina.jpg", .01}, {"Il.Monello.1921.720p.ITA.x264/Il.Monello.ita.srt", .02}}}, 3*time.Hour)
	add(&ft{name: "Glass.Half.2015.1080p.WEB-DL", size: 640 * mb, role: download.RoleManual, done: 1, peers: 4, baseUp: 400_000, checkUntil: time.Now().Add(25 * time.Second)}, 2*time.Hour)
	add(&ft{name: "debian-13.2.0-amd64-DVD-1.iso", size: 3_990 * mb, role: download.RoleManual, done: .35, baseDown: 18 * mb, baseUp: 300_000, peers: 42, seeds: 30}, 50*time.Minute)
	add(&ft{name: "Sintel.2010.1080p.ITA.ENG.x264-DEMO", size: 1_200 * mb, role: download.RoleManaged, reqID: 12, reqTitle: "Sintel (2010)", done: .72, baseDown: 9 * mb, baseUp: 150_000, peers: 18, seeds: 11,
		files: []fileSpec{{"Sintel.2010.1080p.ITA.ENG.x264-DEMO/Sintel.2010.1080p.mkv", .97}, {"Sintel.2010.1080p.ITA.ENG.x264-DEMO/Sintel.ita.srt", .01}, {"Sintel.2010.1080p.ITA.ENG.x264-DEMO/Sintel.eng.srt", .01}, {"Sintel.2010.1080p.ITA.ENG.x264-DEMO/sample.mkv", .01}}}, 40*time.Minute)
	add(&ft{name: "Agent.327.2017.1080p.WEB-DL.ITA", size: 900 * mb, role: download.RoleManaged, reqID: 13, reqTitle: "Agent 327 (2017)", done: .12, stalled: true, peers: 2, seeds: 0}, 35*time.Minute)
	add(&ft{name: "Caminandes.Llamigos.2016.1080p", size: 420 * mb, role: download.RoleManual, metaAt: time.Now().Add(30 * time.Second), baseDown: 6 * mb, peers: 0}, 30*time.Minute)
	add(&ft{name: "Big.Buck.Bunny.2008.2160p.HEVC.ITA", size: 4_600 * mb, role: download.RoleManaged, reqID: 7, reqTitle: "Big Buck Bunny (2008)", baseDown: 14 * mb, peers: 25, seeds: 20}, 20*time.Minute)
	add(&ft{name: "Tears.of.Steel.2012.1080p.ITA", size: 2_300 * mb, role: download.RoleManaged, reqID: 8, reqTitle: "Tears of Steel (2012)", baseDown: 11 * mb, peers: 15, seeds: 9}, 10*time.Minute)
	add(&ft{name: "Cosmos.Laundromat.2015.1080p", size: 1_050 * mb, role: download.RoleManaged, reqID: 10, reqTitle: "Cosmos Laundromat (2015)", baseDown: 7 * mb, peers: 8, seeds: 5}, 5*time.Minute)
	return s
}

func (s *sim) failFor(d time.Duration) {
	s.mu.Lock()
	s.failUntil = time.Now().Add(d)
	s.mu.Unlock()
}

var errDown = errors.New("simulated: the engine does not answer")

// braked: as the engine on a slow disk, about ten times a minute for a
// second, but only in the first 30 seconds of every two minutes; then
// nothing, so that the mark of the brake is seen to go off.
func braked(now time.Time) bool {
	s := now.Unix() % 120
	return s < 30 && s%6 == 0
}

// brakeReason: the reason of the brake, a different one every two minutes
// (embedded.BrakeReason), so that each text of the brake is seen.
func brakeReason(now time.Time) string {
	return []string{"disk", "checks", "memory"}[now.Unix()/120%3]
}

// brakeDetails is the detail of a torrent braked, by the reason, as the
// engine says it.
var brakeDetails = map[string]string{"disk": "waiting for the disk", "checks": "waiting for the checks", "memory": "waiting for memory"}

func ratioOf(t *ft) float64 {
	if t.size <= 0 {
		return 0
	}
	if t.downloaded < t.size {
		return float64(t.uploaded) / float64(t.size)
	}
	return float64(t.uploaded) / float64(t.downloaded)
}

func (t *ft) hasMeta(now time.Time) bool { return t.metaAt.IsZero() || !now.Before(t.metaAt) }

func (t *ft) seedingDone(maxRatio float64) bool {
	return t.done >= 1 && maxRatio > 0 && !t.ignoreMax && ratioOf(t) >= maxRatio
}

// step moves the torrents to now.
func (s *sim) step(now time.Time) {
	dt := now.Sub(s.last).Seconds()
	if dt <= 0 {
		return
	}
	s.last = now
	// the queue: in order of addition, the first MaxActive downloads
	order := slices.Clone(s.torrents)
	slices.SortStableFunc(order, func(a, b *ft) int { return a.added.Compare(b.added) })
	active := 0
	for _, t := range order {
		t.queued = false
		if t.paused || t.missing || t.done >= 1 {
			continue
		}
		if s.cfg.TorrentMaxActive > 0 && active >= s.cfg.TorrentMaxActive {
			t.queued = true
			continue
		}
		active++
	}
	// speeds, then the global limit
	var total float64
	for _, t := range s.torrents {
		t.down, t.up = 0, 0
		wave := 0.75 + 0.25*math.Sin(float64(now.UnixMilli())/2300+t.phase)
		checking := now.Before(t.checkUntil)
		if t.paused || t.missing || checking {
			continue
		}
		if t.done < 1 && !t.queued && t.hasMeta(now) && !t.stalled {
			t.down = t.baseDown * wave
			if braked(now) {
				t.down *= .35
			}
			total += t.down
		}
		if t.peers > 0 && !t.seedingDone(s.cfg.SeedRatioMax) && t.done > 0 {
			t.up = t.baseUp * (0.6 + 0.4*math.Sin(float64(now.UnixMilli())/3100+t.phase))
		}
	}
	if lim := float64(s.cfg.TorrentDownloadLimit); lim > 0 && total > lim {
		for _, t := range s.torrents {
			t.down *= lim / total
		}
	}
	if lim := float64(s.cfg.TorrentUploadLimit); lim > 0 {
		var up float64
		for _, t := range s.torrents {
			up += t.up
		}
		if up > lim {
			for _, t := range s.torrents {
				t.up *= lim / up
			}
		}
	}
	var keep []*ft
	for _, t := range s.torrents {
		if t.down > 0 {
			got := t.down * dt
			t.downloaded += int64(got)
			t.done += got / float64(t.size)
			if t.done >= 1 {
				t.done = 1
				t.downloaded = t.size
				t.completed = now
				t.seeds = 0
			}
		}
		t.uploaded += int64(t.up * dt)
		s.allDown += t.down * dt
		s.allUp += t.up * dt
		// a retiring torrent goes, with its files, at the minimum ratio
		if t.role == download.RoleRetiring && t.done >= 1 && ratioOf(t) >= s.cfg.SeedRatioMin {
			continue
		}
		keep = append(keep, t)
	}
	s.torrents = keep
}

func (s *sim) torrentOf(t *ft, now time.Time) download.Torrent {
	out := download.Torrent{
		Hash: t.hash, InfoHashV1: t.hash, Name: t.name, Size: t.size, Progress: t.done,
		DLSpeed: int64(t.down), UpSpeed: int64(t.up), NumPeers: t.peers, NumSeeds: t.seeds,
		Uploaded: t.uploaded, Downloaded: t.downloaded, Ratio: ratioOf(t), Role: t.role,
		SavePath: s.env.DownloadDir, ContentPath: t.content, Availability: -1,
		AddedAt: t.added, CompletedAt: t.completed,
	}
	if t.down > 0 {
		out.ETA = int64(float64(t.size) * (1 - t.done) / t.down)
	}
	switch {
	case t.missing:
		out.State, out.Detail = download.StateError, "missing files"
	case now.Before(t.checkUntil):
		out.State, out.Detail = download.StateSettling, "checking"
	case t.paused:
		out.State, out.Detail = download.StatePaused, "paused"
	case t.queued:
		out.State, out.Detail = download.StateQueued, "queued"
	case !t.hasMeta(now):
		out.State, out.Detail = download.StateMeta, "metadata"
		out.Size, out.ContentPath, out.NumPeers = 0, "", 0
	case t.seedingDone(s.cfg.SeedRatioMax):
		out.State, out.Detail = download.StatePaused, "seeding done"
	case t.done >= 1:
		out.State, out.Detail = download.StateActive, "seeding"
	case t.stalled:
		out.State, out.Detail = download.StateStalled, "stalled"
		out.Availability = .4
	case braked(now):
		out.State, out.Detail = download.StateActive, brakeDetails[brakeReason(now)]
	default:
		out.State, out.Detail = download.StateActive, "downloading"
	}
	if t.done < 1 && out.Availability < 0 && t.seeds > 0 {
		out.Availability = float64(t.seeds) + .3
	}
	return out
}

func (s *sim) itemOf(t *ft, now time.Time) view.DownloadItem {
	return view.DownloadItem{T: s.torrentOf(t, now), RequestID: t.reqID, RequestTitle: t.reqTitle}
}

func (s *sim) read(ctx context.Context) (time.Time, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	now := time.Now()
	if now.Before(s.failUntil) {
		return now, errDown
	}
	s.step(now)
	return now, nil
}

func (s *sim) find(hash string) (*ft, error) {
	for _, t := range s.torrents {
		if t.hash == strings.ToLower(hash) {
			return t, nil
		}
	}
	return nil, download.ErrNoTorrent
}

// Items lists every torrent.
func (s *sim) Items(ctx context.Context) ([]view.DownloadItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, err := s.read(ctx)
	if err != nil {
		return nil, err
	}
	var out []view.DownloadItem
	for _, t := range s.torrents {
		out = append(out, s.itemOf(t, now))
	}
	return out, nil
}

var peerSources = []string{"Tr", "Hg", "X", "I", "Ha", "Tr", "X"}

// Detail is the panel of a torrent.
func (s *sim) Detail(ctx context.Context, hash string) (view.DownloadDetailInput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, err := s.read(ctx)
	if err != nil {
		return view.DownloadDetailInput{}, err
	}
	t, err := s.find(hash)
	if err != nil {
		return view.DownloadDetailInput{}, err
	}
	in := view.DownloadDetailInput{Item: s.itemOf(t, now), Trackers: demoStates(t.trackers)}
	if t.hasMeta(now) {
		left := t.done
		for _, f := range t.files {
			p := 0.0
			if f.frac > 0 {
				p = math.Min(1, left/f.frac)
			}
			left = math.Max(0, left-f.frac)
			if t.missing && f.frac > .5 {
				p = 0
			}
			in.Files = append(in.Files, download.File{Name: f.name, Size: int64(f.frac * float64(t.size)), Progress: p, Wanted: !strings.Contains(f.name, "/extra/")})
		}
	}
	if in.Item.T.State == download.StateActive || in.Item.T.State == download.StateStalled {
		nets := []string{"192.0.2.", "198.51.100.", "203.0.113."}
		for i := 0; i < t.peers && i < 30; i++ {
			in.Peers = append(in.Peers, view.PeerInput{Addr: fmt.Sprintf("%s%d:%d", nets[i%3], 10+i*7%240, 6881+i*13), Source: peerSources[i%len(peerSources)]})
		}
	}
	if t.hasMeta(now) {
		in.Pieces = piecesOf(t, now)
	}
	if t.name == "debian-13.2.0-amd64-DVD-1.iso" {
		in.BadPieces, in.Banned = 3, 1
		in.FromPeers, in.FromWebSrc = t.downloaded*9/10, t.downloaded/10
	}
	return in, nil
}

// AddManual adds a fake torrent: a magnet waits for its metadata.
func (s *sim) AddManual(ctx context.Context, opts download.AddOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, err := s.read(ctx)
	if err != nil {
		return err
	}
	var names []string
	for _, u := range opts.URLs {
		name := "torrent-" + now.Format("150405")
		if p, err := url.Parse(u); err == nil {
			if p.Scheme == "magnet" && p.Query().Get("dn") != "" {
				name = p.Query().Get("dn")
			} else if p.Scheme != "magnet" {
				name = strings.TrimSuffix(path.Base(p.Path), ".torrent")
			}
		}
		names = append(names, name)
	}
	for _, f := range opts.Files {
		names = append(names, strings.TrimSuffix(f.Name, ".torrent"))
	}
	for i, name := range names {
		if _, err := s.find(hashOf(name)); err == nil {
			return fmt.Errorf("%q: already there", name)
		}
		t := &ft{name: name, hash: hashOf(name), size: int64(700+i*900) * mb, role: download.RoleManual, added: now, paused: opts.Paused,
			metaAt: now.Add(8 * time.Second), baseDown: 8 * mb, baseUp: 200_000, peers: 14, seeds: 9, trackers: demoTrackers[:1], phase: float64(len(s.torrents))}
		t.content = s.env.DownloadDir + "/" + name
		t.files = []fileSpec{{name, 1}}
		s.torrents = append(s.torrents, t)
	}
	return nil
}

func (s *sim) with(ctx context.Context, hash string, f func(t *ft, now time.Time) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, err := s.read(ctx)
	if err != nil {
		return err
	}
	t, err := s.find(hash)
	if err != nil {
		return err
	}
	return f(t, now)
}

func (s *sim) Pause(ctx context.Context, hash string) error {
	return s.with(ctx, hash, func(t *ft, _ time.Time) error {
		t.paused, t.ignoreMax = true, false
		return nil
	})
}

func (s *sim) Resume(ctx context.Context, hash string) error {
	return s.with(ctx, hash, func(t *ft, _ time.Time) error {
		if t.missing {
			return errors.New("missing files: check it again first")
		}
		if t.seedingDone(s.cfg.SeedRatioMax) {
			t.ignoreMax = true
		}
		t.paused = false
		return nil
	})
}

func (s *sim) Recheck(ctx context.Context, hash string) error {
	return s.with(ctx, hash, func(t *ft, now time.Time) error {
		t.checkUntil = now.Add(6 * time.Second)
		return nil
	})
}

func (s *sim) Redownload(ctx context.Context, hash string) error {
	return s.with(ctx, hash, func(t *ft, now time.Time) error {
		if !t.missing {
			return errors.New("no missing file")
		}
		t.missing = false
		t.checkUntil = now.Add(5 * time.Second)
		t.done, t.downloaded, t.completed = .97, int64(.97*float64(t.size)), time.Time{}
		t.baseDown, t.peers, t.seeds = 4*mb, 6, 4
		return nil
	})
}

func (s *sim) RemoveAs(ctx context.Context, hash string, _ download.Role, deleteFiles, _ bool) error {
	return s.with(ctx, hash, func(t *ft, _ time.Time) error {
		s.torrents = slices.DeleteFunc(s.torrents, func(x *ft) bool { return x == t })
		return nil
	})
}

func (s *sim) SaveRoot() string { return s.env.DownloadDir }

func (s *sim) MaxActive() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.TorrentMaxActive
}

func (s *sim) SeedRatios() (float64, float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.SeedRatioMin, s.cfg.SeedRatioMax
}

// Stats: the DHT finds its first good nodes 20 s after the start; the last
// incoming connection is 9 min 30 s old at the start (the lamp goes grey
// after 30 s), and a new one comes 2 minutes after the start, then every 3.
func (s *sim) Stats(context.Context) (*view.EngineStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	up := now.Sub(s.started)
	st := &view.EngineStats{AllTimeDown: int64(s.allDown), AllTimeUp: int64(s.allUp), DHT: true,
		Port: 36001, UTP: true, Free: 38_870_000_000 - int64(s.allDown)%1_000_000_000, FreeKnown: true}
	if up > 20*time.Second {
		st.DHTNodes = 280 + int(40*math.Sin(float64(now.Unix())/40))
	}
	st.LastIncoming = s.started.Add(-9*time.Minute - 30*time.Second)
	if up >= 2*time.Minute {
		st.LastIncoming = s.started.Add(2*time.Minute + (up-2*time.Minute)/(3*time.Minute)*(3*time.Minute))
	}
	return st, nil
}

func (s *sim) Brake() view.Brake {
	now := time.Now().Truncate(time.Second)
	var b view.Brake
	for i := 0; i < 120; i++ {
		at := now.Add(-time.Duration(i) * time.Second)
		if !braked(at) {
			continue
		}
		if b.LastOn.IsZero() {
			b.LastOn, b.Reason = at, brakeReason(at)
		}
		if i < 60 {
			b.LastMinute++
		}
	}
	return b
}

// Settings, kept in memory.
func (s *sim) Settings(context.Context) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.db), nil
}

func (s *sim) SaveSettings(_ context.Context, set map[string]string, unset []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.Copy(s.db, set)
	for _, k := range unset {
		delete(s.db, k)
	}
	return nil
}

// InUse is what the demo runs with.
func (s *sim) InUse(start config.Config) config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// EngineDown: the engine of the demo always runs.
func (s *sim) EngineDown() string { return "" }

// DNS: the demo asks nothing; the address is one of the examples.
func (s *sim) DNS(context.Context) ([]string, bool) { return []string{"192.0.2.53:53"}, true }

// ApplySettings applies the limits, the ratios and the queue at once; the
// encryption waits for a start that never comes.
func (s *sim) ApplySettings(_ context.Context, cfg config.Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	enc := s.cfg.TorrentEncryption
	s.cfg = cfg
	s.cfg.TorrentEncryption = enc
	return nil
}

// piecesOf makes up the pieces of a torrent: scattered as with the rarest
// first, a thin edge of partial ones, the checked part of a check, and the
// pieces of the big file gone when the files are missing.
func piecesOf(t *ft, now time.Time) []view.PieceRun {
	n := int(min(max(t.size/(4*mb), 200), 20000))
	check := -1.0
	if now.Before(t.checkUntil) {
		check = 1 - t.checkUntil.Sub(now).Seconds()/25
	}
	var gapFrom, gapTo float64 = 2, 2
	if t.missing {
		at := 0.0
		for _, f := range t.files {
			if f.frac > .5 {
				gapFrom, gapTo = at, at+f.frac
			}
			at += f.frac
		}
	}
	var runs []view.PieceRun
	for i := 0; i < n; i++ {
		x := float64(i) / float64(n)
		h := fnv.New32a()
		fmt.Fprintf(h, "%s/%d", t.hash, i)
		r := float64(h.Sum32()) / (1 << 32)
		st := view.PieceMissing
		switch {
		case x >= gapFrom && x < gapTo:
		case check >= 0 && x > check+.01:
		case check >= 0 && x > check:
			st = view.PiecePartial
		case r < t.done:
			st = view.PieceDone
		case t.done < 1 && r < t.done+.004:
			st = view.PiecePartial
		}
		if k := len(runs); k > 0 && runs[k-1].State == st {
			runs[k-1].Length++
		} else {
			runs = append(runs, view.PieceRun{State: st, Length: 1})
		}
	}
	return runs
}

// Environment is the configuration of the environment alone.
func (s *sim) Environment() config.Config { return s.env }
