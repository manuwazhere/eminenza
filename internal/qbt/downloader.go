package qbt

import (
	"context"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// noETA is what qBittorrent says when it cannot tell the time left.
const noETA = 8640000

// Downloader is the client seen as a download.Downloader: the torrents of
// the managed category, in the neutral types.
type Downloader struct {
	c *Client
}

var (
	_ download.Downloader = (*Downloader)(nil)
	_ download.Preparer   = (*Downloader)(nil)
	_ download.Describer  = (*Downloader)(nil)
)

// NewDownloader returns the Downloader of the client.
func NewDownloader(c *Client) *Downloader { return &Downloader{c: c} }

// Client returns the client, for what only qBittorrent has (its version,
// the category).
func (d *Downloader) Client() *Client { return d.c }

// SaveRoot is QBT_SAVE_PATH, the save path of the category.
func (d *Downloader) SaveRoot() string { return d.c.savePath }

// Label, Kind and Elsewhere say what the downloader is (download.Describer).
func (d *Downloader) Label() string     { return "qBittorrent" }
func (d *Downloader) Kind() string      { return "qbittorrent" }
func (d *Downloader) Elsewhere() string { return "in un'altra categoria di qBittorrent" }

// Prepare makes sure the managed category exists (EnsureCategory).
func (d *Downloader) Prepare(ctx context.Context) error {
	_, err := d.c.EnsureCategory(ctx)
	return err
}

// Add adds torrents in the managed category.
func (d *Downloader) Add(ctx context.Context, opts download.AddOptions) error {
	o := AddOptions{URLs: opts.URLs, Paused: opts.Paused}
	for _, f := range opts.Files {
		o.Files = append(o.Files, TorrentFile{Name: f.Name, Data: f.Data})
	}
	return d.c.Add(ctx, o)
}

// List returns the torrents of the managed category.
func (d *Downloader) List(ctx context.Context) ([]download.Torrent, error) {
	ts, err := d.c.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]download.Torrent, len(ts))
	for i, t := range ts {
		out[i] = t.Neutral()
	}
	return out, nil
}

// Get returns a torrent of the managed category.
func (d *Downloader) Get(ctx context.Context, hash string) (download.Torrent, error) {
	t, err := d.c.Get(ctx, hash)
	if err != nil {
		return download.Torrent{}, err
	}
	return t.Neutral(), nil
}

// Files returns the files of a torrent of the managed category.
func (d *Downloader) Files(ctx context.Context, hash string) ([]download.File, error) {
	fs, err := d.c.Files(ctx, hash)
	if err != nil {
		return nil, err
	}
	out := make([]download.File, len(fs))
	for i, f := range fs {
		out[i] = download.File{Name: f.Name, Size: f.Size, Progress: f.Progress, Wanted: f.Priority != 0}
	}
	return out, nil
}

// Delete removes a torrent of the managed category.
func (d *Downloader) Delete(ctx context.Context, hash string, deleteFiles bool) error {
	return d.c.Delete(ctx, hash, deleteFiles)
}

// Neutral is the torrent in the neutral types: the state as the monitor
// decides on it (the qBittorrent one in Detail), an unknown ETA as 0.
func (t Torrent) Neutral() download.Torrent {
	eta := t.ETA
	if eta >= noETA {
		eta = 0
	}
	return download.Torrent{
		Hash: t.Hash, InfoHashV1: t.InfoHashV1, InfoHashV2: t.InfoHashV2, Name: t.Name,
		State: stateOf(t.State), Detail: t.State,
		Progress: t.Progress, Size: t.Size, DLSpeed: t.DLSpeed, ETA: eta,
		SavePath: t.SavePath, ContentPath: t.ContentPath,
		LastActivity: t.LastActivity, Availability: t.Availability, NumSeeds: t.NumSeeds,
		AddedAt: unixTime(t.AddedOn), CompletedAt: unixTime(t.CompletionOn),
		Checking: checking(t.State),
	}
}

// checking reports whether a qBittorrent state is a check of the pieces
// (download.Torrent.Checking): not moving nor allocating, which are
// settling too.
func checking(s string) bool {
	switch s {
	case "checkingUP", "checkingDL", "checkingResumeData", "queuedForChecking":
		return true
	}
	return false
}

// unixTime is a time qBittorrent gives in Unix seconds; zero for 0 or less
// (completion_on is -1, or 0, before the end).
func unixTime(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

// stateOf maps a qBittorrent state. A download waiting in the queue
// (queuedDL) is queued; a torrent seeding or waiting to seed (queuedUP),
// downloading or in a state not known here is active.
func stateOf(s string) download.State {
	switch s {
	case "stalledDL":
		return download.StateStalled
	case "metaDL", "forcedMetaDL":
		return download.StateMeta
	case "stoppedDL", "pausedDL", "stoppedUP", "pausedUP": // qBittorrent 5 says stopped, 4.x paused
		return download.StatePaused
	case "moving", "checkingUP", "checkingDL", "checkingResumeData", "queuedForChecking", "allocating":
		return download.StateSettling
	case "error", "missingFiles":
		return download.StateError
	case "queuedDL":
		return download.StateQueued
	}
	return download.StateActive
}
