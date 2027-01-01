// Package embedded is the torrent engine inside the binary: a
// download.Downloader over anacrolix/torrent. It is a spike (phase 2 of the
// torrent path): it is here to decide whether the library fits, not to be
// merged as it is.
package embedded

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

// Config is the configuration of the engine.
type Config struct {
	// DownloadDir is where the files of the torrents go (DOWNLOAD_DIR).
	DownloadDir string
	// StateDir keeps the state of the engine: the completed pieces (bolt).
	StateDir string
	// Bind is an IP address or the name of a network interface (TORRENT_BIND):
	// when set, every socket of the engine leaves from it. Empty: no bind.
	Bind string
	// DNS is the DNS server (host:port) the engine asks, and no other, when
	// it is set (TORRENT_DNS). With the bind it is required, and its queries
	// leave from the bind address too, so the server must be reachable from
	// there (inside the VPN).
	DNS string
	// Port is the port of the peers, TCP and uTP (TORRENT_PORT); 0 = any, or
	// with UPnP one that the router opens (peerport.go).
	Port int
	// WebPort is the port of the web interface (of LISTEN_ADDR), 0 when not
	// known: the engine never listens on it, since it starts first and the
	// interface would then not start.
	WebPort int
	// WebHost is the host of LISTEN_ADDR: on another address than the engine's
	// the same port is no conflict (webPort). Empty: every address.
	WebHost string
	// UPnP asks the router to open the port (TORRENT_UPNP; portmap.go).
	// Always off with the bind set.
	UPnP bool
	// PortFile keeps the port the engine chose with the router (Port 0 and
	// UPnP; peerport.go), in DATA_DIR. Empty: not kept.
	PortFile string
	// Stopping, closed when the process is to stop, ends the search of a port
	// that New may wait for. nil: nothing does.
	Stopping <-chan struct{}
	// DownloadLimit and UploadLimit are in bytes per second; 0 = no limit
	// (TORRENT_DOWNLOAD_KIB, TORRENT_UPLOAD_KIB, in KiB/s).
	DownloadLimit, UploadLimit int64
	// MaxConnsPerTorrent caps the peers connected to each torrent
	// (TORRENT_MAX_CONNS_PER_TORRENT); 0 = defaultMaxConnsPerTorrent.
	MaxConnsPerTorrent int
	// SeedConns caps the peers connected to each torrent seeding
	// (TORRENT_SEED_CONNS); 0 = defaultSeedConns.
	SeedConns int
	// MaxConns caps the peers connected to all the torrents together
	// (TORRENT_MAX_CONNS), shared out between seeds and downloads by
	// connsBudget; 0 = no global cap.
	MaxConns int
	// MaxActive is how many torrents download at once at the start
	// (TORRENT_MAX_ACTIVE; SetMaxActive changes it); the others wait in the
	// queue (queue.go). 0 = no queue.
	MaxActive int
	// Offline turns DHT, trackers, PEX and webseeds off: only the peers given
	// in a magnet (x.pe) are reached. For tests on loopback.
	Offline bool
	// Encryption is how the engine talks to the peers (TORRENT_ENCRYPTION);
	// empty = EncryptionPrefer.
	Encryption Encryption
	// UTP turns uTP on next to TCP (TORRENT_UTP). Off by default: in the
	// spike every download that stopped had its first connection on uTP.
	UTP bool
	// CountConns, for a diagnosis of the spike only: the engine counts its
	// connections with the peers (Engine.ConnCounts), from the library's
	// callbacks.
	CountConns bool
	// DB keeps the torrents of the engine: the app's database. Required by
	// New; not read from the environment.
	DB Persister
	// SeedRatioMin and SeedRatioMax are the seeding thresholds at the start
	// (SEED_RATIO_MIN, SEED_RATIO_MAX; SetSeedRatios changes them): from the
	// minimum a retiring torrent may go, at the maximum a torrent seeds no
	// more. A minimum under 1 is taken as 1; a maximum of 0 is none.
	SeedRatioMin, SeedRatioMax float64
	// FromCopy: the data were restored from a copy, at any time, and the files
	// may not be those the database knows; Waiting: and the person has not said
	// yet to go on: no retiring torrent goes. The app reads them from the
	// database at the start; «Riprendi» starts the program again.
	FromCopy, Waiting bool
	// SampleEvery is how often the sampler reads the torrents (speeds, the
	// last activity, completion, saves); 0 = defaultSampleEvery. Not read
	// from the environment: a test makes it shorter.
	SampleEvery time.Duration

	// hooks are the hooks of the tests for this engine (nil in production):
	// in the Config, so that a test sets them before the engine starts, and
	// an engine restarted with the same Config keeps them.
	hooks *testHooks
}

// defaultSampleEvery is the turn of the sampler when Config.SampleEvery is 0.
const defaultSampleEvery = time.Second

// sampleEvery is the turn of the sampler.
func (c Config) sampleEvery() time.Duration {
	if c.SampleEvery > 0 {
		return c.SampleEvery
	}
	return defaultSampleEvery
}

// testHooks are the hooks a test sets on one engine (Config.hooks).
type testHooks struct {
	// sample runs at each turn of the sampler, before it reads the
	// torrents: a test holds the sampler there, so that the state of the
	// last sample (full) stays as it is. A hook that waits must end with
	// e.stop too: Close waits for the sampler.
	sample atomic.Pointer[func()]
	// stat runs before each look at a file of anyFileOnDisk.
	stat atomic.Pointer[func()]
	// names are the times of the names of the trackers (trackers.go).
	names nameTimes
	// routers takes the place of the search of the routers (openPort), with
	// routerTimes: without it a test has no router at all.
	routers     upnp.Discoverer
	routerTimes upnp.Times
}

// Persister keeps the torrents of the engine, their role and what the
// engine cannot learn again: the app's database (*store.Store).
type Persister interface {
	EngineTorrents(ctx context.Context) ([]store.EngineTorrent, error)
	AddEngineTorrent(ctx context.Context, t store.EngineTorrent) error
	// SaveEngineTorrents and DeleteEngineTorrent add the bytes moved to
	// the totals of all time in their transaction.
	SaveEngineTorrents(ctx context.Context, ts []store.EngineTorrent, moved store.EngineMoved) error
	DeleteEngineTorrent(ctx context.Context, hash string, moved store.EngineMoved) error
	// MarkEngineTorrentRemoving marks the row of a torrent about to be
	// dropped (1: without its files, 2: with them): a removal that
	// survives a stop halfway (finishRemoval).
	MarkEngineTorrentRemoving(ctx context.Context, hash string, mode int) error
	// SetEngineTorrentRole saves the role of a torrent at once (setRole).
	SetEngineTorrentRole(ctx context.Context, hash, role string) error
	// OwnEngineTorrent marks a torrent judged, with its metadata when not
	// nil (own): only such a torrent is trusted at a start.
	OwnEngineTorrent(ctx context.Context, hash string, metainfo []byte, content string, at time.Time) error
	// MarkEngineTorrentInvalid marks a torrent refused when its metadata
	// came: it comes back stopped at a start (whenInfo, restore).
	MarkEngineTorrentInvalid(ctx context.Context, hash string) error
	EngineTotals(ctx context.Context) (store.EngineMoved, error)
	// ImportEngineTorrents keeps all or none, only into an empty table.
	ImportEngineTorrents(ctx context.Context, ts []store.EngineTorrent) error
	Path() string // the file of the database, for the messages
}

// webPort is WebPort when a listener of the engine on ip (nil: on every
// address) would take it from the web interface, 0 otherwise.
func (c Config) webPort(ip net.IP) int {
	if !config.WebMeets(c.WebHost, ip) {
		return 0
	}
	return c.WebPort
}

// defaultMaxConnsPerTorrent is the cap of peers per torrent without
// TORRENT_MAX_CONNS_PER_TORRENT (80 with 400 in all since 17 December:
// with the seeds of the library, 50 of 200 left some 20 peers to each of
// several downloads; config.Load has the same).
const defaultMaxConnsPerTorrent = 80

// perTorrentConns is the cap of peers per torrent.
func (c Config) perTorrentConns() int {
	if c.MaxConnsPerTorrent > 0 {
		return c.MaxConnsPerTorrent
	}
	return defaultMaxConnsPerTorrent
}

// defaultSeedConns is the cap of peers per torrent seeding without
// TORRENT_SEED_CONNS.
const defaultSeedConns = 10

// seedConns is the cap of peers per torrent seeding.
func (c Config) seedConns() int {
	if c.SeedConns > 0 {
		return c.SeedConns
	}
	return defaultSeedConns
}

// connsBudget is the cap of peers of each seed and of each download
// (decided on 13 November). Without a global cap: the cap per seed and the
// cap per torrent. With one, the seeds take at most half of it, all of it
// when nothing downloads, each min(cap per seed, their share / seeds); the
// downloads share what the seeds leave, each min(cap per torrent, rest /
// downloads). Never under 1, so that no torrent is left without peers:
// with more seeds than their share (over 200 seeds with a global cap of
// 400), or more torrents than the cap, the total goes over the global cap
// by up to one peer each.
func connsBudget(perTorrent, perSeed, global, seeds, downloads int) (seed, download int) {
	seed, download = perSeed, perTorrent
	if global <= 0 {
		return seed, download
	}
	share := global
	if downloads > 0 {
		share = global / 2
	}
	if seeds > 0 {
		seed = max(1, min(perSeed, share/seeds))
	}
	if downloads > 0 {
		download = max(1, min(perTorrent, (global-seeds*seed)/downloads))
	}
	return seed, download
}

// Encryption is how the handshake with the peers goes (MSE).
type Encryption string

const (
	// EncryptionPrefer is the library's default: an obfuscated handshake
	// first, a plain one accepted; after an obfuscated handshake the data go
	// in plain text when the peer offers it.
	EncryptionPrefer Encryption = config.EncryptionPrefer
	// EncryptionPlainFirst tries a plain handshake first and still accepts
	// an obfuscated one.
	EncryptionPlainFirst Encryption = config.EncryptionPlainFirst
	// EncryptionRequire accepts only an obfuscated handshake, and the data
	// always go in RC4.
	EncryptionRequire Encryption = config.EncryptionRequire
)

// FromConfig is the configuration of the engine from the app's, which
// reads and checks the variables (config.Load); check does the rest.
func FromConfig(c config.Config) Config {
	portFile := ""
	if c.DataDir != "" {
		portFile = filepath.Join(c.DataDir, PortFileName)
	}
	return Config{
		PortFile:           portFile,
		DownloadDir:        c.DownloadDir,
		StateDir:           c.TorrentStateDir,
		Bind:               c.TorrentBind,
		DNS:                c.TorrentDNS,
		Port:               c.TorrentPort,
		WebPort:            c.WebPort(),
		WebHost:            c.WebHost(),
		UPnP:               c.TorrentUPnP,
		DownloadLimit:      c.TorrentDownloadLimit,
		UploadLimit:        c.TorrentUploadLimit,
		MaxConnsPerTorrent: c.TorrentMaxConnsPerOne,
		SeedConns:          c.TorrentSeedConns,
		MaxConns:           c.TorrentMaxConns,
		MaxActive:          c.TorrentMaxActive,
		Encryption:         Encryption(c.TorrentEncryption),
		UTP:                c.TorrentUTP,
		SeedRatioMin:       c.SeedRatioMin,
		SeedRatioMax:       c.SeedRatioMax,
	}
}

// check reports what is missing or wrong.
func (c Config) check() error {
	var errs []error
	if c.DownloadDir == "" {
		errs = append(errs, errors.New("DOWNLOAD_DIR is required"))
	}
	if c.StateDir == "" {
		errs = append(errs, errors.New("TORRENT_STATE_DIR is required"))
	}
	if c.Bind != "" {
		if c.DNS == "" {
			errs = append(errs, errors.New("TORRENT_DNS is required with TORRENT_BIND: the engine resolves names only from the bind address"))
		} else if _, err := dnsServer(c.DNS); err != nil {
			errs = append(errs, err)
		}
	} else if c.DNS != "" {
		if _, err := dnsServer(c.DNS); err != nil {
			errs = append(errs, err)
		}
	}
	if c.MaxConnsPerTorrent < 0 || c.SeedConns < 0 || c.MaxConns < 0 {
		errs = append(errs, errors.New("TORRENT_MAX_CONNS_PER_TORRENT, TORRENT_SEED_CONNS and TORRENT_MAX_CONNS: not negative"))
	}
	if c.MaxActive < 0 {
		errs = append(errs, errors.New("TORRENT_MAX_ACTIVE: not negative"))
	}
	switch c.Encryption {
	case "", EncryptionPrefer, EncryptionPlainFirst, EncryptionRequire:
	default:
		errs = append(errs, fmt.Errorf("TORRENT_ENCRYPTION: prefer, plain-first or require, not %q", c.Encryption))
	}
	return errors.Join(errs...)
}

// dnsServer is the address of the DNS server: host:port, or an IP address
// alone for port 53 (config.DNSServer, which checks the setting).
func dnsServer(s string) (string, error) { return config.DNSServer(s) }
