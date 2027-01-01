// Package download is what the app needs from a torrent client, whatever
// it is: the Downloader interface, the torrents and files it reports, and
// the rule that decides when the files of a torrent may be deleted.
//
// A Downloader only ever shows and touches the torrents of the app (with
// qBittorrent, the ones in its category): any other torrent is ErrNotOurs
// and nothing is done to it.
package download

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

// Errors of a Downloader.
var (
	ErrNoTorrent = errors.New("torrent not in the downloader")
	ErrNotOurs   = errors.New("torrent not in the managed category")
	// ErrRejected is returned when the downloader answers but does not
	// accept a torrent it was asked to add.
	ErrRejected = errors.New("the downloader rejected the torrent")
	// ErrUnsafePaths is returned, with ErrRejected, for a torrent whose
	// files would go outside its own folder (a name or a component of a
	// path "..", empty, with a separator), or with a file of length 0 that
	// is on the disk with data (another torrent's, which opening it would
	// empty): the embedded engine refuses it.
	ErrUnsafePaths = errors.New("files outside the torrent's folder")
	// ErrUnsupported is returned, with ErrRejected, for a torrent the
	// downloader cannot take whoever sends it: for the embedded engine, a
	// torrent of BitTorrent v2 only (a magnet with no btih, a .torrent with
	// no v1 pieces). The release is at fault for good, as for
	// ErrUnsafePaths.
	ErrUnsupported = errors.New("torrent not supported by the downloader")
	// ErrFilesKept is returned by a removal asked with the files when the
	// torrent went but its files stayed: another torrent of the client has
	// files in the same place (the embedded engine looks again under its
	// lock, at the moment of the removal).
	ErrFilesKept = errors.New("torrent removed, its files kept: another torrent has them")
	// ErrFilesNotOwn is an ErrFilesKept: the torrent came with a copy of the
	// data, and its files here were not all found to be its own.
	ErrFilesNotOwn = fmt.Errorf("they are not all its own after a restore: %w", ErrFilesKept)
	// ErrBusy is returned for a torrent whose files would go where the files
	// of a torrent being removed are being deleted: not added, to try again
	// in a moment. It is not a refusal of the torrent (ErrRejected).
	ErrBusy = errors.New("the files in the same place are being removed: try again in a moment")
	// ErrDiskGone is returned for what cannot be done while the disk of the
	// downloads is not there (the embedded engine looks for it at its
	// start): once it is back, the service has to start again.
	ErrDiskGone = errors.New("the disk of the downloads is not there")
	// ErrFilesTaken is returned for a torrent whose files would land on
	// another torrent's: in the same place as a torrent of the client, or
	// on files already on the disk with other contents (the embedded
	// engine). A send that failed, to try again later: the release is not
	// at fault for good, and it is not a refusal of the torrent
	// (ErrRejected).
	ErrFilesTaken = errors.New("the files of the torrent would land on another torrent's")
	// ErrRoleChanged is returned by a removal for a torrent whose role is
	// no longer the one of the plan (linked to a request meanwhile).
	ErrRoleChanged = errors.New("the torrent changed role since the plan")
	// ErrBecameComplete is returned by a removal of a torrent planned as not
	// complete that completed since: nothing is done, the caller decides
	// again (a complete one below the minimum seeds on to it).
	ErrBecameComplete = errors.New("the torrent became complete since the plan")
	// ErrChecking is returned by a removal of a torrent planned as not
	// complete, or by a person, while its pieces are checked: whether it is
	// complete is not known yet, and nothing is done.
	ErrChecking = errors.New("the torrent is being checked: whether it is complete is not known yet")
)

// Downloader is a torrent client bound to the torrents of the app: it only
// adds to them and lists them, and Get, Files and Delete refuse any other
// torrent with ErrNotOurs before doing anything.
type Downloader interface {
	Add(ctx context.Context, opts AddOptions) error
	// List returns the torrents of the app only.
	List(ctx context.Context) ([]Torrent, error)
	// Get returns the torrent with the given v1 or v2 info hash:
	// ErrNoTorrent when there is none, ErrNotOurs when it is not the app's.
	Get(ctx context.Context, hash string) (Torrent, error)
	Files(ctx context.Context, hash string) ([]File, error)
	// Delete removes a torrent of the app, with its files when deleteFiles
	// is true. It does not decide about the files (requests.filesVerdict
	// does); the embedded engine may only keep them, when another torrent
	// has files in the same place at the moment of the removal: the
	// torrent goes and the error is ErrFilesKept.
	Delete(ctx context.Context, hash string, deleteFiles bool) error
	// SaveRoot is the folder of the downloads as the downloader sees it,
	// the root of FilesRemovable: QBT_SAVE_PATH with qBittorrent,
	// DOWNLOAD_DIR with the embedded engine. Empty: no file is ever deleted.
	SaveRoot() string
}

// Describer is implemented by a downloader that says what it is: the
// texts for the user name it only where it matters (who does not answer,
// who was read), and are neutral elsewhere.
type Describer interface {
	// Label is its name in an Italian sentence: "qBittorrent", "il motore
	// integrato".
	Label() string
	// Kind is its value of DOWNLOADER, for the logs: "qbittorrent",
	// "embedded".
	Kind() string
	// Elsewhere says, after "il torrent è", where a torrent that is not
	// the app's is (ErrNotOurs).
	Elsewhere() string
}

// Label is the name of the downloader d in an Italian sentence, or a
// generic one when d does not say it (nil, a fake of the tests).
func Label(d any) string {
	if x, ok := d.(Describer); ok {
		return x.Label()
	}
	return "il client torrent"
}

// LabelCap is Label at the start of a sentence: "Il motore integrato";
// a name stays as it is ("qBittorrent").
func LabelCap(d any) string {
	return CapArticle(Label(d))
}

// From is "da" before the name of the downloader d: "da qBittorrent", "dal
// motore integrato".
func From(d any) string {
	return FromLabel(Label(d))
}

// FromLabel is From for a name already read.
func FromLabel(l string) string {
	if rest, ok := strings.CutPrefix(l, "il "); ok {
		return "dal " + rest
	}
	return "da " + l
}

// CapArticle puts the capital letter on a text that starts with the article
// "il ", and leaves any other text as it is.
func CapArticle(s string) string {
	if strings.HasPrefix(s, "il ") {
		return "I" + s[1:]
	}
	return s
}

// Kind is the value of DOWNLOADER of d for the logs, "" when d does not
// say it.
func Kind(d any) string {
	if x, ok := d.(Describer); ok {
		return x.Kind()
	}
	return ""
}

// Elsewhere says, after "il torrent è", where a torrent that is not the
// app's is (ErrNotOurs).
func Elsewhere(d any) string {
	if x, ok := d.(Describer); ok {
		return x.Elsewhere()
	}
	return "fuori dai torrent dell'app"
}

// Preparer is implemented by a downloader that needs setting up before the
// first torrent is added (qBittorrent: the category of the app).
type Preparer interface {
	Prepare(ctx context.Context) error
}

// TorrentFile is the content of a .torrent file to add.
type TorrentFile struct {
	Name string // file name shown to the downloader; "release.torrent" when empty
	Data []byte
}

// AddOptions describes torrents to add.
type AddOptions struct {
	URLs   []string      // magnet links or http(s) URLs of .torrent files
	Files  []TorrentFile // .torrent files
	Paused bool
}

// State is what a torrent is doing, in the terms the monitor decides on.
type State int

const (
	// StateActive: downloading or seeding.
	StateActive State = iota
	// StateMeta: a magnet still fetching its metadata. No piece is known
	// yet, so availability says nothing.
	StateMeta
	// StateStalled: a download that gets no data.
	StateStalled
	// StatePaused: stopped on purpose.
	StatePaused
	// StateSettling: the files are being checked or moved; at 100% it is
	// not done yet.
	StateSettling
	// StateError: the downloader reports an error (e.g. missing files).
	StateError
	// StateQueued: a download waiting for its turn in the downloader's
	// queue of the active downloads (qBittorrent queuedDL, the embedded
	// engine over TORRENT_MAX_ACTIVE). It gets no data on purpose: never a
	// stall, and the monitor never replaces it, however long it waits.
	StateQueued
)

// String returns the name of the state, for messages; the downloader's own
// words are in Torrent.Detail.
func (s State) String() string {
	switch s {
	case StateActive:
		return "active"
	case StateMeta:
		return "meta"
	case StateStalled:
		return "stalled"
	case StatePaused:
		return "paused"
	case StateSettling:
		return "settling"
	case StateError:
		return "error"
	case StateQueued:
		return "queued"
	}
	return "State(" + strconv.Itoa(int(s)) + ")"
}

// Torrent is a torrent as a downloader reports it.
type Torrent struct {
	Hash       string // the hash the downloader lists it under
	InfoHashV1 string // empty when not known, or for a v2-only torrent
	InfoHashV2 string // empty when not known, or for a v1-only torrent
	Name       string
	State      State
	// Detail is the state in the downloader's own words (qBittorrent:
	// "stalledDL", "checkingUP"...), for logs and notes.
	Detail string
	// Invalid: its files would go outside its folder (the embedded engine,
	// a magnet whose metadata came so): in error until it is removed, it
	// can never go on, and the files at those paths are not its own (a
	// refusal that depends on the disk is judged again at the next start).
	// Never set by qBittorrent.
	Invalid bool
	// Conflict: its files would land on another torrent's (the embedded
	// engine, a magnet whose metadata came so, or files on the disk whose
	// pieces did not match): stopped, nothing written, never removed with
	// its files. A send that failed (ErrFilesTaken), not a release at
	// fault. Never set by qBittorrent.
	Conflict bool
	// Checking: its pieces are being checked, so whether it is complete is
	// not known yet (Progress counts the pieces checked), whatever State
	// shows: a torrent paused or queued checks its pieces too. Every
	// decision that a torrent is not complete waits for the end of it.
	// The embedded engine and qBittorrent (its checking states) set it.
	Checking     bool
	Progress     float64 // 0 to 1
	Size         int64
	DLSpeed      int64     // bytes per second
	ETA          int64     // seconds left; 0 or less when not known
	SavePath     string    // as the downloader sees it
	ContentPath  string    // as the downloader sees it; empty before the metadata
	LastActivity int64     // last time data was sent or received, Unix seconds
	Availability float64   // distributed copies among peers; below 1 some pieces are nowhere; -1 unknown
	NumSeeds     int       // connected seeds
	AddedAt      time.Time // when it was added; zero when not known
	CompletedAt  time.Time // when it was first complete; zero while not, or not known

	// Filled by a Controller (the embedded engine) only; zero with
	// qBittorrent.
	UpSpeed    int64   // bytes per second sent
	NumPeers   int     // connected peers, seeds included
	Uploaded   int64   // bytes sent, every run
	Downloaded int64   // useful bytes received, every run
	Ratio      float64 // see the rule of the downloader (embedded: seedRatio)
	Role       Role    // empty with a downloader without roles
}

// Role is what a torrent is to the app, for a downloader that keeps torrents
// of its own besides those of the requests (the embedded engine).
type Role string

const (
	// RoleManaged: a torrent of the requests, the only one List and Get show.
	RoleManaged Role = "managed"
	// RoleManual: added by hand, outside the requests.
	RoleManual Role = "manual"
	// RoleRetiring: its request deleted, it seeds until the minimum ratio and
	// then goes with its files.
	RoleRetiring Role = "retiring"
)

// Controller is implemented by a downloader that is a whole torrent client
// (the embedded engine), for the Download section: every torrent, whatever
// its role, can be paused, resumed and checked again, and the speed limits
// change while it runs. The requests use Downloader only.
type Controller interface {
	// ListAll returns every torrent, each with its Role.
	ListAll(ctx context.Context) ([]Torrent, error)
	// AddManual adds torrents by hand, outside the requests.
	AddManual(ctx context.Context, opts AddOptions) error
	// Pause stops a torrent on purpose: no data in or out, kept after a
	// restart. Resume undoes it.
	Pause(ctx context.Context, hash string) error
	Resume(ctx context.Context, hash string) error
	// Recheck checks every piece of a torrent again from the disk. A
	// torrent in error for a missing file comes out of it if the check
	// finds its data back; otherwise it stays stopped, in error.
	Recheck(ctx context.Context, hash string) error
	// Redownload takes a torrent with a missing file out of its error and
	// fetches again what the check of its data does not find.
	Redownload(ctx context.Context, hash string) error
	// Remove removes a torrent whatever its role, with its files when
	// deleteFiles is true; as Delete, it does not decide about the files.
	Remove(ctx context.Context, hash string, deleteFiles bool) error
	// RemoveAs is Remove of a torrent with the role of the plan that
	// decided it: ErrRoleChanged, and nothing done, when its role is
	// another by now ("" is any role). Both return ErrFilesKept when the
	// torrent went and its files stayed, another torrent having files in
	// the same place. incomplete: the plan saw it not complete; complete
	// by now, it is not removed and the error is ErrBecameComplete (the
	// plan made again decides, with the minimum ratio).
	RemoveAs(ctx context.Context, hash string, role Role, deleteFiles, incomplete bool) error
	// Adopt makes a torrent added by hand one of the requests; Release is
	// its inverse, for an adoption whose grab could not be recorded.
	Adopt(ctx context.Context, hash string) error
	Release(ctx context.Context, hash string) error
	// FilesOf returns the files of a torrent of any role.
	FilesOf(ctx context.Context, hash string) ([]File, error)
	// Retire makes a torrent of the requests retiring (its request deleted
	// below the minimum ratio): it seeds on and goes, with its files, once
	// it reaches the minimum ratio.
	Retire(ctx context.Context, hash string) error
	// RateLimits returns the speed limits in bytes per second, 0 for none;
	// SetRateLimits changes them at once. Keeping them for the next start
	// is the caller's (the settings of the database).
	RateLimits() (download, upload int64)
	SetRateLimits(ctx context.Context, download, upload int64) error
	// SeedRatios returns the seeding thresholds in force (the maximum 0 for
	// none); SetSeedRatios changes them at once, for every torrent. Keeping
	// them is the caller's, as for the limits.
	SeedRatios() (minimum, maximum float64)
	SetSeedRatios(ctx context.Context, minimum, maximum float64) error
	// MaxActive returns how many torrents download at once, the others
	// queued (StateQueued), 0 for no queue; SetMaxActive changes it at
	// once. Keeping it is the caller's, as for the limits.
	MaxActive() int
	SetMaxActive(ctx context.Context, n int) error
	// NetStats returns the totals of all time and the signals of the
	// network, for the status bar of the Download section.
	NetStats(ctx context.Context) (NetStats, error)
}

// NetStats are the totals of all time of a Controller and the signals of
// its network.
type NetStats struct {
	// AllTimeDown and AllTimeUp are the bytes received (useful data) and
	// sent since the first start, removed torrents included.
	AllTimeDown, AllTimeUp int64
	// DHT is on; DHTNodes are its good nodes.
	DHT      bool
	DHTNodes int
	// LastIncoming is the last connection a peer opened to us that proves
	// the port open from outside: TCP over IPv4 from a public address, its
	// handshake complete. LastIncomingV6 is the last from a public IPv6
	// address, LastIncomingOther the last of any other kind (from the home,
	// or uTP), which prove nothing. Zero: none since the start.
	LastIncoming, LastIncomingV6, LastIncomingOther time.Time
	// Port is the port the peers reach us at (TCP, and uTP when UTP); 0
	// when not known.
	Port int
	UTP  bool
	// Router is how the port was opened on the router (UPnP), as last known.
	Router upnp.Status
}

// IDs lists every identifier of the torrent, lower-case: the hash it is
// listed under, the v1 and v2 info hashes when known, and the v2 hash cut to
// 40 digits. A hybrid torrent is listed under its v2 hash cut to 40 digits by
// some versions of qBittorrent, so its v1 hash alone would never match the
// list: two torrents are the same when any identifier is the same.
func (t Torrent) IDs() []string {
	var out []string
	add := func(id string) {
		id = strings.ToLower(strings.TrimSpace(id))
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	add(t.Hash)
	add(t.InfoHashV1)
	add(t.InfoHashV2)
	if len(t.InfoHashV2) >= 40 {
		add(t.InfoHashV2[:40])
	}
	if len(t.Hash) > 40 { // a v2 hash given as the id
		add(t.Hash[:40])
	}
	return out
}

// Has reports whether any of the identifiers is one of the torrent's. An
// identifier of 64 digits (v2) also matches by its first 40.
func (t Torrent) Has(ids ...string) bool {
	mine := t.IDs()
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if id == "" {
			continue
		}
		if slices.Contains(mine, id) || (len(id) == 64 && slices.Contains(mine, id[:40])) {
			return true
		}
	}
	return false
}

// File is a file of a torrent.
type File struct {
	Name     string // relative to the torrent's save path, with slashes
	Size     int64
	Progress float64
	Wanted   bool // false: not to be downloaded
}

// Tracker is a tracker of a torrent, as it was given, with its state.
type Tracker struct {
	URL   string
	State TrackerState
}

// TrackerState is how a tracker is doing.
type TrackerState string

const (
	TrackerPending    TrackerState = ""           // not announced to yet
	TrackerAnswered   TrackerState = "answered"   // it answered the last announce
	TrackerFailing    TrackerState = "failing"    // it did not: tried again
	TrackerResolving  TrackerState = "resolving"  // its name is being resolved
	TrackerUnresolved TrackerState = "unresolved" // its name did not resolve: tried again
	TrackerBlocked    TrackerState = "blocked"    // its name is blocked by the DNS (0.0.0.0): not used, asked again
	TrackerNoIPv6     TrackerState = "no-ipv6"    // IPv6 only, with the engine bound to an IPv4 address: not used
	TrackerInvalid    TrackerState = "invalid"    // not an address: not used
)

// ValidHash reports whether h is a v1 or v2 info hash. Anything else is to
// be refused before it reaches a downloader: qBittorrent's torrents/delete
// takes "all" and "|"-separated lists too.
func ValidHash(h string) bool {
	if len(h) != 40 && len(h) != 64 {
		return false
	}
	for _, r := range h {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

// FilesRemovable reports whether the files of a torrent of the app may be
// deleted with it: only when they are strictly inside root (the folder of
// the downloads as the downloader sees it, Downloader.SaveRoot), never with root
// empty or before the torrent has its metadata. It is the one rule of every
// removal that deletes files.
func FilesRemovable(root, contentPath string) bool {
	return root != "" && strings.TrimSpace(contentPath) != "" && library.Inside(root, contentPath)
}
