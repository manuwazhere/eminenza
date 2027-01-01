package view

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// LiveTimeout is how long the read-only views wait for qBittorrent.
const LiveTimeout = 3 * time.Second

// Live is the state of the torrents of the app read from the downloader by
// a read-only view (request show, request list, the web pages). It is only
// shown: nothing is saved, nothing is imported and nothing is marked missing
// or blocked: that stays with the monitor.
type Live struct {
	OK       bool // the downloader answered
	At       time.Time
	Torrents []download.Torrent
	// Source is the name of the downloader in a sentence (download.Label);
	// empty when none was asked.
	Source string
	// NotRead is true when the downloader cannot be read from here (the
	// embedded engine, from the command line): its data are the saved ones.
	NotRead bool
	// Now is the clock the sentences of the reading are written by (the
	// server's, or the real one when nil): the reading carries it, so there
	// is no clock of the package for a test to replace.
	Now func() time.Time
}

// now is the instant the sentences are written for.
func (l Live) now() time.Time {
	if l.Now == nil {
		return time.Now()
	}
	return l.Now()
}

// who is the downloader of the reading in a sentence.
func (l Live) who() string {
	if l.Source == "" {
		return download.Label(nil)
	}
	return l.Source
}

// savedWhy says why the data are the saved ones: "qBittorrent non
// risponde", "il motore integrato si legge solo dal servizio".
func (l Live) savedWhy() string {
	if l.NotRead {
		return l.who() + " si legge solo dal servizio"
	}
	return l.who() + " non risponde"
}

// ReadSentence is the line under a list read now: "Download letti da
// qBittorrent alle 18:41".
func (l Live) ReadSentence(now time.Time) string {
	return "Download letti " + download.FromLabel(l.who()) + " alle " + ClockText(l.At, now)
}

// ReadNote is the note of a download read now: "letto da qBittorrent alle
// 18:41".
func (l Live) ReadNote(now time.Time) string {
	return "letto " + download.FromLabel(l.who()) + " alle " + ClockText(l.At, now)
}

// SavedSentence is the line under a list whose downloads are the saved
// ones: "qBittorrent non risponde: i download sono quelli dell'ultimo
// controllo del monitor."
func (l Live) SavedSentence() string {
	return download.CapArticle(l.savedWhy()) + ": i download sono quelli dell'ultimo controllo del monitor."
}

// Lister is what reads the torrents of our category.
type Lister interface {
	List(ctx context.Context) ([]download.Torrent, error)
}

// Read lists the torrents with a short timeout. If the list cannot be read
// the result is not OK and the saved values are used.
func Read(ctx context.Context, l Lister, now func() time.Time) Live {
	ctx, cancel := context.WithTimeout(ctx, LiveTimeout)
	defer cancel()
	torrents, err := l.List(ctx)
	if err != nil {
		return Live{Source: download.Label(l), Now: now}
	}
	return Live{OK: true, At: clockOf(now)(), Torrents: torrents, Source: download.Label(l), Now: now}
}

// clockOf is now, or the real clock when there is none.
func clockOf(now func() time.Time) func() time.Time {
	if now == nil {
		return time.Now
	}
	return now
}

// Pending reports whether the progress of a grab can still change.
func Pending(g store.Grab) bool {
	return g.State != store.GrabImported && g.State != store.GrabReplaced && g.State != store.GrabPartial
}

// AnyPending reports whether any of the grabs is pending.
func AnyPending(grabs []store.Grab) bool {
	for _, g := range grabs {
		if Pending(g) {
			return true
		}
	}
	return false
}

// Downloading reports whether a pending grab has its torrent downloading
// now, as read: active and not complete. Its page then refreshes faster.
// Not when the reading failed, nor for a torrent paused, stalled, checking,
// in error or still fetching its metadata.
func (l Live) Downloading(grabs []store.Grab) bool {
	if !l.OK {
		return false
	}
	for _, g := range grabs {
		if !Pending(g) {
			continue
		}
		for i := range l.Torrents {
			t := &l.Torrents[i]
			if t.Has(g.IDs()...) {
				if t.State == download.StateActive && t.Progress < 1 {
					return true
				}
				break
			}
		}
	}
	return false
}

// LiveCache shares one reading of qBittorrent among everyone who asks within
// ttl, so that several open pages do not multiply the calls. A reading that
// failed is shared too (for a shorter time): a qBittorrent that does not
// answer is not asked again by every page.
type LiveCache struct {
	Source Lister
	TTL    time.Duration
	Now    func() time.Time // the clock of the cache and of the readings it gives (nil: the real one)

	mu   sync.Mutex
	last Live
	at   time.Time // when last was read; zero before the first reading
}

func (c *LiveCache) clock() time.Time { return clockOf(c.Now)() }

// Get returns the cached reading, or reads again when it is older than the
// TTL. Concurrent callers wait for the one reading.
func (c *LiveCache) Get(ctx context.Context) Live {
	c.mu.Lock()
	defer c.mu.Unlock()
	ttl := c.TTL
	if !c.last.OK && ttl > 2*time.Second {
		ttl = 2 * time.Second
	}
	if !c.at.IsZero() && c.clock().Sub(c.at) < ttl {
		return c.last
	}
	c.last = Read(ctx, c.Source, c.Now)
	c.at = c.clock()
	return c.last
}

// Overlay returns the grabs with the progress and the state qBittorrent
// reports now, and the note «in coda» of a download waiting in the queue. A grab whose torrent is not in the list keeps what was saved
// (it is not called missing here); imported and replaced ones are untouched.
func (l Live) Overlay(grabs []store.Grab) []store.Grab {
	out := make([]store.Grab, len(grabs))
	copy(out, grabs)
	if !l.OK {
		return out
	}
	for i, g := range out {
		if !Pending(g) || g.State == store.GrabImportFailed || g.State == store.GrabPartial {
			continue
		}
		for j := range l.Torrents {
			t := &l.Torrents[j]
			if !t.Has(g.IDs()...) {
				continue
			}
			out[i].Progress = t.Progress
			switch {
			case t.State == download.StateQueued && t.Progress < 1:
				out[i].Note = requests.QueuedNote
			case g.Note == requests.QueuedNote:
				out[i].Note = "" // out of the queue since the monitor saw it
			}
			switch {
			case g.State == store.GrabHeld:
				// A held pack (D42) is never complete for the page: it stays
				// what it is, and the table of the seasons does not count it.
			case t.Progress >= 1 && !t.Checking:
				// Not while it is checked, paused or queued too: whether
				// it is complete is not known yet.
				out[i].State = store.GrabCompleted
			case g.State == store.GrabCompleted || g.State == store.GrabMissing || g.State == store.GrabReserved:
				out[i].State = store.GrabDownloading
			}
			out[i].CheckedAt = l.At
			break
		}
	}
	return out
}

// ClockText writes the time of day, with the date when it is not today.
func ClockText(t, now time.Time) string {
	t, now = t.In(time.Local), now.In(time.Local)
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return When(t)
}

// savedAt is the time of the data a request shows when qBittorrent was not
// asked or did not answer: the last check of its pending downloads.
func savedAt(grabs []store.Grab) time.Time {
	var at time.Time
	for _, g := range grabs {
		if Pending(g) && g.CheckedAt.After(at) {
			at = g.CheckedAt
		}
	}
	return at
}

// DataNote tells where the numbers of the pending downloads come from and
// when: "letto da qBittorrent alle 18:41" or "dato salvato delle 18:27,
// qBittorrent non risponde". Empty when no download is pending.
func (l Live) DataNote(grabs []store.Grab) string {
	if !AnyPending(grabs) {
		return ""
	}
	if l.OK {
		return "letto " + download.FromLabel(l.who()) + " alle " + ClockText(l.At, l.now())
	}
	at := savedAt(grabs)
	if at.IsZero() {
		return "dato salvato, mai controllato dal monitor, " + l.savedWhy()
	}
	return "dato salvato delle " + ClockText(at, l.now()) + ", " + l.savedWhy()
}

// ShortNote is the note of a row of the list: "dato delle 18:27", only for a
// saved value; a live one is explained by the line under the table.
func (l Live) ShortNote(grabs []store.Grab) string {
	if l.OK || !AnyPending(grabs) {
		return ""
	}
	at := savedAt(grabs)
	if at.IsZero() {
		return ", dato mai controllato"
	}
	return fmt.Sprintf(", dato delle %s", ClockText(at, l.now()))
}
