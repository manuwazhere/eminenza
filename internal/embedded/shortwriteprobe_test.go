//go:build spikeprobe

package embedded

import (
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// hashLog catches the library's "finished hashing piece" of one engine (at
// every level: the failures without an error are logged at Debug) and
// passes everything on to the engine's own handler. On a failed check it
// reads the piece again from the disk, there and then: the library holds
// its client lock while it logs, so nothing else of it moves meanwhile.
type hashLog struct {
	next  slog.Handler
	probe *hashProbe
}

func (h hashLog) Enabled(context.Context, slog.Level) bool { return true }

func (h hashLog) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "finished hashing piece" {
		var piece int
		var correct bool
		var errText string
		r.Attrs(func(a slog.Attr) bool {
			switch a.Key {
			case "piece":
				piece = int(a.Value.Int64())
			case "correct":
				correct = a.Value.Bool()
			case "err":
				if v := a.Value.Any(); v != nil {
					if err, ok := v.(error); ok && err != nil {
						errText = err.Error()
					}
				}
			}
			return true
		})
		h.probe.hashed(piece, correct, errText)
	}
	if h.next.Enabled(ctx, r.Level) {
		return h.next.Handle(ctx, r)
	}
	return nil
}

func (h hashLog) WithAttrs(as []slog.Attr) slog.Handler {
	return hashLog{next: h.next.WithAttrs(as), probe: h.probe}
}

func (h hashLog) WithGroup(name string) slog.Handler {
	return hashLog{next: h.next.WithGroup(name), probe: h.probe}
}

// hashProbe counts the checks of the pieces of the leecher of one run.
type hashProbe struct {
	mu       sync.Mutex
	e        *Engine
	t        *torrent.Torrent
	received map[int]bool   // pieces some data of which came from a peer
	runs     map[string]int // counts by kind
	bad      []string       // one line per failed check
}

func (p *hashProbe) got(piece int) {
	p.mu.Lock()
	p.received[piece] = true
	p.mu.Unlock()
}

func (p *hashProbe) hashed(piece int, correct bool, errText string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.received[piece] {
		// The first check of a piece with nothing on the disk yet (the
		// library checks every piece it does not know): wrong by force.
		p.runs[fmt.Sprintf("initial (no data received), correct %v", correct)]++
		return
	}
	kind := "correct"
	if !correct {
		kind = "wrong"
	}
	if errText != "" {
		kind += ", err " + errText
	} else {
		kind += ", no err"
	}
	p.runs[kind]++
	if correct || p.t == nil {
		return
	}
	again, full := p.reread(piece)
	p.bad = append(p.bad, fmt.Sprintf("piece %d, err %q: read again from the disk %s (whole piece read: %v)", piece, errText, again, full))
	p.runs["wrong, read again: "+again]++
}

// reread reads the piece from the files of the leecher and checks it
// against the SHA-1 of the .torrent.
func (p *hashProbe) reread(piece int) (verdict string, full bool) {
	info := infoOf(p.t)
	if info == nil {
		return "no metadata", false
	}
	begin := int64(piece) * info.PieceLength
	end := min(begin+info.PieceLength, info.TotalLength())
	buf := make([]byte, 0, end-begin)
	for _, f := range p.t.Files() {
		lo, hi := max(begin, f.Offset()), min(end, f.Offset()+f.Length())
		if hi <= lo {
			continue
		}
		b := make([]byte, hi-lo)
		fh, err := os.Open(filepath.Join(p.e.cfg.DownloadDir, filepath.FromSlash(filePath(info, f))))
		if err != nil {
			return "file not there: " + err.Error(), false
		}
		n, err := fh.ReadAt(b, lo-f.Offset())
		fh.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return "read error: " + err.Error(), false
		}
		buf = append(buf, b[:n]...)
	}
	full = int64(len(buf)) == end-begin
	sum := sha1.Sum(buf)
	if string(sum[:]) == string(info.Pieces[piece*20:piece*20+20]) {
		return "RIGHT", full
	}
	return "WRONG", full
}

const shortWriteChild = "EMINENZA_SHORTWRITE_CHILD"

// Do honest peers on loopback give failed checks of pieces ("finished
// hashing piece ... correct=false", seen together with "short write")?
// And is a piece whose check failed right or wrong when read again from the
// disk? Right means a race between the write of the piece and its check;
// wrong means bad data on the disk from honest peers.
//
// It runs in a child process with the classic file storage (the app's).
// SHORTWRITE_RUNS downloads (300 by default), each of a torrent of three
// files (about 24 MiB) from three seeders at once, pieces of 256 KiB as on
// the server.
func TestShortWriteProbe(t *testing.T) {
	if os.Getenv(shortWriteChild) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestShortWriteProbe$", "-test.count=1", "-test.v", "-test.timeout=60m")
		cmd.Env = append(os.Environ(), shortWriteChild+"=1", "TORRENT_STORAGE_DEFAULT_FILE_IO=classic")
		out, err := cmd.CombinedOutput()
		t.Logf("child with classic:\n%s", out)
		if err != nil {
			t.Fatalf("child: %v", err)
		}
		return
	}
	runs := 300
	if v, err := strconv.Atoi(os.Getenv("SHORTWRITE_RUNS")); err == nil {
		runs = v
	}
	totals := map[string]int{}
	var bad []string
	pieces := 0
	start := time.Now()
	for run := range runs {
		n, counts, lines := shortWriteRun(t, run)
		pieces += n
		for k, v := range counts {
			totals[k] += v
		}
		for _, l := range lines {
			bad = append(bad, fmt.Sprintf("run %d: %s", run, l))
		}
	}
	t.Logf("%d runs, %d pieces downloaded, in %v", runs, pieces, time.Since(start).Round(time.Second))
	for k, v := range totals {
		t.Logf("checks %s: %d", k, v)
	}
	for _, l := range bad {
		t.Log(l)
	}
}

// shortWriteRun downloads one torrent from three seeders and returns the
// number of its pieces and the counts of the checks of the leecher.
func shortWriteRun(t *testing.T, run int) (int, map[string]int, []string) {
	ctx := context.Background()
	const piece = 256 << 10
	files := map[string]int{"a.mkv": 16<<20 + 12345, "b.mkv": 8<<20 + 777, "c.nfo": 4321}
	src := t.TempDir()
	data := makeTorrent(t, src, "Film", piece, files)
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	var seeds []string
	for range 3 {
		cfg := testConfig(t)
		if err := os.CopyFS(filepath.Join(cfg.DownloadDir, "Film"), os.DirFS(filepath.Join(src, "Film"))); err != nil {
			t.Fatal(err)
		}
		s, err := newTest(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, s, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
		seeds = append(seeds, peerAddr(t, s))
	}
	probe := &hashProbe{runs: map[string]int{}, received: map[int]bool{}}
	l, err := newEngineWith(testConfig(t), time.Now, func(tc *torrent.ClientConfig) {
		testLibConfig(tc)
		tc.Slogger = slog.New(hashLog{next: tc.Slogger.Handler(), probe: probe})
		tc.Callbacks.ReceivedUsefulData = append(tc.Callbacks.ReceivedUsefulData, func(ev torrent.ReceivedUsefulDataEvent) {
			probe.got(int(ev.Message.Index))
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	magnet := "magnet:?xt=urn:btih:" + hs.V1 + "&dn=Film"
	for _, s := range seeds {
		magnet += "&x.pe=" + s
	}
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnet}}); err != nil {
		t.Fatal(err)
	}
	en, err := l.findAny(hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	probe.mu.Lock()
	probe.e, probe.t = l, en.t
	probe.mu.Unlock()
	got := waitFor(t, l, hs.V1, 60*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	n := int((got.Size + piece - 1) / piece)
	probe.mu.Lock()
	defer probe.mu.Unlock()
	forgetRecords()
	return n, probe.runs, probe.bad
}
