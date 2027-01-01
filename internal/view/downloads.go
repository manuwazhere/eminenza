package view

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

// The Download section: every torrent of the client, as a torrent client
// shows it. Everything people read is written here, in Go: the page and the
// JSON of its refresh carry the same words, and the script of the page only
// puts them in place.

// DownloadItem is a torrent with what the app knows about it besides the
// downloader: the request it belongs to. When it was added and finished
// come with the torrent (AddedAt, CompletedAt).
type DownloadItem struct {
	T download.Torrent
	// RequestID and RequestTitle name the request of a torrent of the
	// requests (download.RoleManaged); zero and empty otherwise.
	RequestID    int64
	RequestTitle string
}

// Orphan reports a torrent of the requests that no request has any more (a
// request deleted with «Solo la richiesta»): the page of the orphans links
// it to a request or removes it, never a request page.
func (it DownloadItem) Orphan() bool {
	return it.T.Role == download.RoleManaged && it.RequestID == 0
}

// DownloadsInput is what the list is built from.
type DownloadsInput struct {
	Items  []DownloadItem
	Filter string // a key of DownloadFilters; empty or unknown = all
	Sort   string // a key of DownloadSorts; empty or unknown = by date added
	Desc   bool
	Query  string // part of the name, any case
	// Request, when not 0, shows only the torrents of that request (R19):
	// the filters and their counts within them; the totals of the bar stay
	// those of the whole engine.
	Request   int64
	MaxActive int   // the queue: TORRENT_MAX_ACTIVE, 0 = none
	Brake     Brake // when the engine last slowed the downloads for the disk
	// Stats are the counters of all time and the signals of the network
	// of the engine; nil = none (qBittorrent).
	Stats *EngineStats
	Now   time.Time
}

// EngineStats are what the right of the status bar says of the engine.
type EngineStats struct {
	// AllTimeDown and AllTimeUp are the bytes received and sent since the
	// first start of the engine, removed torrents included.
	AllTimeDown, AllTimeUp int64
	// DHT is on; DHTNodes are its good nodes.
	DHT      bool
	DHTNodes int
	// LastIncoming is the last connection a peer opened to us that proves
	// the port open from outside (TCP over IPv4, from a public address),
	// LastIncomingV6 the last over IPv6 and LastIncomingOther the last that
	// proves nothing; zero = none since the start.
	LastIncoming, LastIncomingV6, LastIncomingOther time.Time
	// Port is the port of the peers (0: not known), UTP whether uTP is on
	// beside TCP.
	Port int
	UTP  bool
	// Router is how the port was opened on the router (UPnP).
	Router upnp.Status
	// Free is the free space of the disk of the downloads, when FreeKnown.
	Free      int64
	FreeKnown bool
}

// PortLabel is the label of the lamp of the port: "porta 36001 (TCP+uTP)",
// "porta 36001 (TCP)", or "porta" when the port is not known.
func PortLabel(port int, utp bool) string {
	if port <= 0 {
		return "porta"
	}
	transports := "TCP"
	if utp {
		transports = "TCP+uTP"
	}
	return fmt.Sprintf("porta %d (%s)", port, transports)
}

// IncomingRecent is how recent an incoming connection says that the port
// is reachable.
const IncomingRecent = 10 * time.Minute

// Brake is what the status bar says of the brake of the engine (it holds
// the downloads while the disk, the checks of the pieces or the memory are
// behind the network): when it was last on, how many times it was put on
// in the last minute, and why the last time.
type Brake struct {
	LastOn     time.Time // zero = never
	LastMinute int
	Reason     string // "disk" (or ""), "memory", "checks": embedded.BrakeReason
}

// brakeCauses is the second half of the text of the brake, by its reason;
// the disk for one not known.
var brakeCauses = map[string]string{
	"disk":   "il disco scrive più lentamente di quanto arriva dalla rete, e i download rallentano finché non recupera.",
	"memory": "la memoria è vicina al tetto, e i download rallentano finché non scende.",
	"checks": "i controlli dei pezzi sono indietro rispetto a quanto arriva dalla rete, e i download rallentano finché non recuperano.",
}

// BrakeShownFor is how long the mark of the brake stays after the brake was
// last on. The engine puts it on about ten times a minute on a slow disk,
// for less than a second each: the mark stays still instead of flashing.
const BrakeShownFor = 45 * time.Second

// DownloadFilter is a filter of the list by state.
type DownloadFilter struct {
	Key   string
	Label string
}

// DownloadFilters are the filters, in the order of the bar. They overlap as
// in a torrent client: a torrent seeding is also complete.
var DownloadFilters = []DownloadFilter{
	{"tutti", "Tutti"},
	{"download", "In download"},
	{"semina", "In semina"},
	{"coda", "In coda"},
	{"pausa", "In pausa"},
	{"completati", "Completati"},
	{"errore", "Errore"},
}

// DownloadSort is a column the list can be sorted by.
type DownloadSort struct {
	Key   string
	Label string
	// Desc is the direction of the first click: numbers that matter most
	// when large go from the largest.
	Desc bool
}

// DownloadSorts are the columns of the table, in order.
var DownloadSorts = []DownloadSort{
	{"nome", "Nome", false},
	{"dimensione", "Dimensione", true},
	{"avanzamento", "Avanzamento", true},
	{"stato", "Stato", false},
	{"giu", "Giù", true},
	{"su", "Su", true},
	{"eta", "Tempo stimato", false},
	{"peer", "Semi / peer", true},
	{"rapporto", "Rapporto", true},
	{"aggiunto", "Aggiunto il", true},
}

// DownloadRow is a torrent as a row of the table and an entry of the JSON
// of the refresh: words only, already written for people, plus the number
// of the bar.
type DownloadRow struct {
	Hash     string `json:"h"`
	Name     string `json:"name"`
	Size     string `json:"size"`
	Pct      int    `json:"pct"`  // the width of the bar, 0 to 100
	Progress string `json:"prog"` // "42,3%"
	State    string `json:"state"`
	// Class is the kind of state, for its color: dl, seed, queue, pause,
	// done, err, meta, check, stall.
	Class string `json:"cls"`
	Down  string `json:"down"`
	Up    string `json:"up"`
	ETA   string `json:"eta"`
	Peers string `json:"peers"`
	Ratio string `json:"ratio"`
	Added string `json:"added"`
	// Note is a short line under the name: who the torrent is for, or why
	// it stands still.
	Note string `json:"note"`
	// StateNote is the small line under the state: why it is in that
	// state ("in semina fino al minimo"); empty for most.
	StateNote string `json:"stnote"`
	// Line is the short line of a card on a phone, by state: speed, time
	// and size while downloading, speed, ratio and size while seeding.
	Line string `json:"line"`
	// Acts are the actions that can be done to it now, as the keys of the
	// form of the actions, separated by spaces: "pausa ricontrolla".
	Acts string `json:"acts"`
}

// DownloadCount is a filter with how many torrents it has.
type DownloadCount struct {
	Key     string `json:"k"`
	Label   string `json:"label"`
	N       int    `json:"n"`
	Current bool   `json:"cur"`
}

// DownloadTotals is the status bar.
type DownloadTotals struct {
	Down   string `json:"down"`   // "12,4 MiB/s"
	Up     string `json:"up"`     // "1,2 MiB/s"
	Conns  string `json:"conns"`  // "58 connessioni"
	Active string `json:"active"` // "3 in download · 2 in coda (al massimo 3)"
	Braked bool   `json:"braked"`
	// Net: the engine tells its totals and its network (not qBittorrent).
	Net bool `json:"net"`
	// AllTime is "↓ 4,51 TB · ↑ 2,10 TB", since the first start.
	AllTime string `json:"all"`
	// DHTOn and PortOn are the two lamps (green or grey); their texts say
	// why, with the numbers.
	DHTOn    bool   `json:"dhtOn"`
	DHTText  string `json:"dhtText"`
	PortOn   bool   `json:"portOn"`
	PortText string `json:"portText"`
	// Port is the label of the lamp of the port: "porta 36001 (TCP+uTP)",
	// "porta" when not known.
	Port string `json:"port"`
	// Free is the free space of the disk of the downloads: "33,71 GiB
	// liberi"; "" when it is not known (the bar shows nothing).
	Free string `json:"free"`
	// BrakeText explains the brake, for the tooltip and for a phone.
	BrakeText string `json:"brakeText"`
	// The bar of a phone has a line for each thing, its name on the left: these
	// are the values alone. PortWord and DHTWord say the lamps in words.
	PortWord   string `json:"portWord"`   // "aperta"
	PortNumber string `json:"portNumber"` // "36001 (TCP+uTP)"
	DHTWord    string `json:"dhtWord"`    // "acceso"
	ConnCount  string `json:"connCount"`  // "1.248"
	Load       string `json:"load"`       // "12 attivi, 3 in coda"
	FreeSize   string `json:"freeSize"`   // "193,69 GiB", "" when not known
}

// DownloadsPage is the list, as the page and its refresh show it.
type DownloadsPage struct {
	Rows   []DownloadRow   `json:"rows"`
	Counts []DownloadCount `json:"counts"`
	Totals DownloadTotals  `json:"totals"`
	// Empty is the sentence of an empty table: "" when it has rows.
	Empty string `json:"empty"`
	// Next is when to ask again, in milliseconds: soon while data move.
	Next int `json:"next"`

	Filter  string `json:"-"`
	Sort    string `json:"-"`
	Desc    bool   `json:"-"`
	Query   string `json:"-"`
	Request int64  `json:"-"` // the request the list is of, 0 for all (R19)
}

// The refresh of the list: every second while something moves, else every
// five.
const (
	DownloadsFast = 1000
	DownloadsSlow = 5000
)

// downloadFilter reports whether a torrent is in a filter.
func downloadFilter(key string, t download.Torrent) bool {
	complete := t.Progress >= 1
	switch key {
	case "download":
		return !complete && (t.State == download.StateActive || t.State == download.StateMeta ||
			t.State == download.StateStalled || t.State == download.StateSettling)
	case "semina":
		return complete && t.State == download.StateActive
	case "coda":
		return t.State == download.StateQueued
	case "pausa":
		return t.State == download.StatePaused && t.Detail != "seeding done"
	case "completati":
		return complete && t.State != download.StateError
	case "errore":
		return t.State == download.StateError
	}
	return true
}

func validFilter(key string) string {
	for _, f := range DownloadFilters {
		if f.Key == key {
			return key
		}
	}
	return "tutti"
}

func validSort(key string) string {
	for _, s := range DownloadSorts {
		if s.Key == key {
			return key
		}
	}
	return "aggiunto"
}

// SortFirstDesc reports whether a column is sorted from the largest on its
// first click.
func SortFirstDesc(key string) bool {
	for _, s := range DownloadSorts {
		if s.Key == key {
			return s.Desc
		}
	}
	return true
}

// Downloads builds the list: the counts of every filter, then the torrents
// of the filter and of the search, sorted.
func Downloads(in DownloadsInput) DownloadsPage {
	filter, sort := validFilter(in.Filter), validSort(in.Sort)
	if in.Sort == "" {
		in.Desc = true
	}
	p := DownloadsPage{Filter: filter, Sort: sort, Desc: in.Desc, Query: strings.TrimSpace(in.Query), Request: in.Request, Next: DownloadsSlow}
	for _, f := range DownloadFilters {
		n := 0
		for _, it := range in.Items {
			if in.Request != 0 && it.RequestID != in.Request {
				continue
			}
			if downloadFilter(f.Key, it.T) {
				n++
			}
		}
		p.Counts = append(p.Counts, DownloadCount{Key: f.Key, Label: f.Label, N: n, Current: f.Key == filter})
	}
	q := strings.ToLower(p.Query)
	var shown []DownloadItem
	var down, up int64
	conns, downloading, queued := 0, 0, 0
	for _, it := range in.Items {
		t := it.T
		down += t.DLSpeed
		up += t.UpSpeed
		conns += t.NumPeers
		if moving(t) {
			p.Next = DownloadsFast
		}
		if t.State == download.StateQueued {
			queued++
		} else if downloadFilter("download", t) {
			downloading++
		}
		if in.Request != 0 && it.RequestID != in.Request {
			continue
		}
		if !downloadFilter(filter, t) || (q != "" && !strings.Contains(strings.ToLower(t.Name), q)) {
			continue
		}
		shown = append(shown, it)
	}
	sortItems(shown, sort, in.Desc)
	for _, it := range shown {
		p.Rows = append(p.Rows, downloadRow(it, in.Now))
	}
	if len(p.Rows) == 0 {
		switch {
		case in.Request != 0 && !anyOf(in.Items, in.Request):
			p.Empty = "Nessun torrent per questa richiesta."
		case len(in.Items) == 0:
			p.Empty = "Nessun torrent. Aggiungine uno con «Aggiungi torrent»."
		case q != "":
			p.Empty = fmt.Sprintf("Nessun torrent con «%s» nel nome.", p.Query)
		default:
			p.Empty = "Nessun torrent in questo filtro."
		}
	}
	p.Totals = DownloadTotals{
		Down:  orZeroSpeed(down),
		Up:    orZeroSpeed(up),
		Conns: fmt.Sprintf("%d %s", conns, Plural(conns, "connessione", "connessioni")),

		ConnCount: thousands(conns),
		Load:      fmt.Sprintf("%d %s, nessuna coda", downloading, Plural(downloading, "attivo", "attivi")),
	}
	switch {
	case in.MaxActive > 0:
		p.Totals.Active = fmt.Sprintf("%d in download · %d in coda (al massimo %d)", downloading, queued, in.MaxActive)
		p.Totals.Load = fmt.Sprintf("%d %s, %d in coda", downloading, Plural(downloading, "attivo", "attivi"), queued)
	default:
		p.Totals.Active = fmt.Sprintf("%d in download · nessuna coda", downloading)
	}
	if st := in.Stats; st != nil {
		p.Totals.Net = true
		p.Totals.AllTime = fmt.Sprintf("↓ %s · ↑ %s", BytesText(st.AllTimeDown), BytesText(st.AllTimeUp))
		switch {
		case !st.DHT:
			p.Totals.DHTWord = "spento"
			p.Totals.DHTText = "DHT spento: i peer arrivano solo da tracker e PEX."
		case st.DHTNodes == 0:
			p.Totals.DHTWord = "senza nodi"
			p.Totals.DHTText = "DHT senza nodi buoni per ora: i peer arrivano solo da tracker e PEX."
		default:
			p.Totals.DHTOn, p.Totals.DHTWord = true, "acceso"
			p.Totals.DHTText = fmt.Sprintf("DHT attivo: %d %s.", st.DHTNodes, Plural(st.DHTNodes, "nodo buono", "nodi buoni"))
		}
		p.Totals.Port, p.Totals.PortNumber = PortLabel(st.Port, st.UTP), "non nota"
		if st.Port > 0 {
			p.Totals.PortNumber = strings.TrimPrefix(p.Totals.Port, "porta ")
		}
		if st.FreeKnown {
			p.Totals.FreeSize = BytesText(st.Free)
			p.Totals.Free = p.Totals.FreeSize + " liberi"
		}
		lamp := portLamp(st, in.Now)
		p.Totals.PortOn, p.Totals.PortText, p.Totals.PortWord = lamp.On, lamp.Text, "non confermata"
		if lamp.On {
			p.Totals.PortWord = "aperta"
		}
	}
	if b := in.Brake; !b.LastOn.IsZero() && in.Now.Sub(b.LastOn) < BrakeShownFor {
		p.Totals.Braked = true
		n := max(b.LastMinute, 1)
		cause, ok := brakeCauses[b.Reason]
		if !ok {
			cause = brakeCauses["disk"]
		}
		p.Totals.BrakeText = fmt.Sprintf("Il freno ha stretto %d %s nell'ultimo minuto: %s", n, Plural(n, "volta", "volte"), cause)
	}
	return p
}

// thousands is a count with its points: "1.248".
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	return s
}

// agoText is a time past, short and rounded down (9 min 59 s is "9 min",
// never the 10 of a limit not yet reached): "45 s", "12 min", "2 h 14 min",
// "3 g".
func agoText(d time.Duration) string {
	sec := max(int64(d.Seconds()), 1)
	switch {
	case sec < 60:
		return fmt.Sprintf("%d s", sec)
	case sec < 3600:
		return fmt.Sprintf("%d min", sec/60)
	case sec < 86400:
		if m := sec % 3600 / 60; m > 0 {
			return fmt.Sprintf("%d h %d min", sec/3600, m)
		}
		return fmt.Sprintf("%d h", sec/3600)
	}
	return fmt.Sprintf("%d g", sec/86400)
}

// moving reports whether a torrent changes from one second to the next.
func moving(t download.Torrent) bool {
	return t.DLSpeed > 0 || t.UpSpeed > 0 || t.State == download.StateSettling || t.State == download.StateMeta
}

func orZeroSpeed(bps int64) string {
	if s := SpeedText(bps); s != "" {
		return s
	}
	return "0 B/s"
}

// stateRank orders the states for the sort by state: what needs a look first.
func stateRank(t download.Torrent) int {
	switch t.State {
	case download.StateError:
		return 0
	case download.StateStalled:
		return 1
	case download.StateMeta:
		return 2
	case download.StateSettling:
		return 3
	case download.StateActive:
		if t.Progress < 1 {
			return 4
		}
		return 7
	case download.StateQueued:
		return 5
	case download.StatePaused:
		if t.Detail == "seeding done" {
			return 8
		}
		return 6
	}
	return 9
}

// sortItems sorts by a column, then by name and hash, so that two torrents
// with the same value never swap places between two refreshes.
func sortItems(items []DownloadItem, key string, desc bool) {
	eta := func(t download.Torrent) int64 {
		if t.Progress >= 1 {
			return math.MaxInt64 - 1
		}
		if t.ETA <= 0 {
			return math.MaxInt64
		}
		return t.ETA
	}
	slices.SortStableFunc(items, func(a, b DownloadItem) int {
		x, y := a.T, b.T
		var c int
		switch key {
		case "nome":
			c = cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
		case "dimensione":
			c = cmp.Compare(x.Size, y.Size)
		case "avanzamento":
			c = cmp.Compare(x.Progress, y.Progress)
		case "stato":
			c = cmp.Compare(stateRank(x), stateRank(y))
		case "giu":
			c = cmp.Compare(x.DLSpeed, y.DLSpeed)
		case "su":
			c = cmp.Compare(x.UpSpeed, y.UpSpeed)
		case "eta":
			c = cmp.Compare(eta(x), eta(y))
		case "peer":
			c = cmp.Or(cmp.Compare(x.NumSeeds, y.NumSeeds), cmp.Compare(x.NumPeers, y.NumPeers))
		case "rapporto":
			c = cmp.Compare(x.Ratio, y.Ratio)
		case "aggiunto":
			c = x.AddedAt.Compare(y.AddedAt)
		}
		if desc {
			c = -c
		}
		return cmp.Or(c, cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), cmp.Compare(x.Hash, y.Hash))
	})
}

// retiringStopped is said of a torrent that should seed to the minimum ratio
// and has a file missing: it does not seed, so it does not come to the minimum.
const retiringStopped = "di una richiesta eliminata: è fermo e non semina"

// DownloadStateText is the state of a torrent in words, and its class.
func DownloadStateText(t download.Torrent) (text, class string) {
	switch t.State {
	case download.StateError:
		switch t.Detail {
		case "missing files":
			return "file mancanti", "err"
		case "disk missing":
			return "disco dei download assente", "err"
		case "write failed":
			return "scrittura non riuscita", "err"
		case "invalid torrent":
			return "torrent non valido", "err"
		case "files of another torrent":
			return "file di un altro torrent", "err"
		case "check failed":
			return "controllo non riuscito: usa Ricontrolla", "err"
		}
		return "errore", "err"
	case download.StateStalled:
		return "in stallo", "stall"
	case download.StateMeta:
		return "cerca i metadati", "meta"
	case download.StateSettling:
		return "in controllo", "check"
	case download.StateQueued:
		return "in coda", "queue"
	case download.StatePaused:
		if t.Detail == "seeding done" {
			return "semina conclusa", "done"
		}
		return "in pausa", "pause"
	case download.StateActive:
		if t.Progress >= 1 {
			return "in semina", "seed"
		}
		return "in download", "dl"
	}
	return t.Detail, ""
}

// orphanNote is what the list and the panel say of an orphan.
const orphanNote = "orfano: nessuna richiesta (pagina Orfani)"

// OrphanLinkHref and OrphanRemoveHref are the pages of the orphans that
// link an orphan to a request and remove it, with its plan.
func OrphanLinkHref(hash string) string   { return "orfani/" + hash + "/collega" }
func OrphanRemoveHref(hash string) string { return "orfani/" + hash + "/rimuovi" }

// DownloadsRow is the row of one torrent, as the list shows it.
func DownloadsRow(it DownloadItem, now time.Time) DownloadRow { return downloadRow(it, now) }

func downloadRow(it DownloadItem, now time.Time) DownloadRow {
	t := it.T
	state, class := DownloadStateText(t)
	var stateNote string
	if t.Role == download.RoleRetiring && class == "seed" {
		state, stateNote = "in condivisione", "in semina fino al minimo"
	}
	r := DownloadRow{
		Hash:      t.Hash,
		Name:      t.Name,
		Size:      BytesText(t.Size),
		Pct:       int(math.Floor(t.Progress * 100)),
		Progress:  ProgressText(t.Progress),
		State:     state,
		StateNote: stateNote,
		Class:     class,
		Down:      SpeedText(t.DLSpeed),
		Up:        SpeedText(t.UpSpeed),
		Peers:     fmt.Sprintf("%d / %d", t.NumSeeds, t.NumPeers),
		Ratio:     RatioText(t.Ratio),
		Added:     DateText(t.AddedAt, now),
	}
	if t.Size <= 0 {
		r.Size = "—"
	}
	if t.Progress < 1 && t.State != download.StateError {
		r.ETA = ETAShort(t.ETA, t.State == download.StateActive || t.State == download.StateStalled)
	}
	switch t.Role {
	case download.RoleManaged:
		switch {
		case it.RequestTitle != "":
			r.Note = "richiesta: " + it.RequestTitle
		case it.Orphan():
			r.Note = orphanNote
		default:
			r.Note = "di una richiesta"
		}
	case download.RoleManual:
		r.Note = "aggiunto a mano"
	case download.RoleRetiring:
		r.Note = "semina fino al minimo di rapporto, poi si toglie da solo con i file"
		if t.State == download.StateError && t.Detail == "missing files" {
			r.Note = retiringStopped
		}
	}
	paused := t.State == download.StatePaused && t.Detail != "seeding done"
	var acts []string
	if !paused && t.State != download.StateError {
		acts = append(acts, "pausa")
	}
	if t.State == download.StatePaused {
		acts = append(acts, "riprendi")
	}
	if t.State != download.StateMeta && t.State != download.StateSettling && t.Detail != "invalid torrent" && t.Detail != "disk missing" {
		acts = append(acts, "ricontrolla")
	}
	if t.State == download.StateError && (t.Detail == "missing files" || t.Detail == "write failed") {
		acts = append(acts, "riscarica")
	}
	r.Acts = strings.Join(acts, " ")
	r.Line = cardLine(t, r)
	return r
}

// cardLine is the line under the bar of a card: what matters in that state.
func cardLine(t download.Torrent, r DownloadRow) string {
	size := r.Size
	if t.Size <= 0 {
		size = ""
	}
	var parts []string
	switch r.Class {
	case "dl", "stall":
		parts = []string{"↓ " + orZeroSpeed(t.DLSpeed), r.ETA, size}
	case "seed":
		parts = []string{"↑ " + orZeroSpeed(t.UpSpeed), "rapporto " + r.Ratio, size}
	case "done":
		parts = []string{"rapporto " + r.Ratio, size}
	case "meta":
		parts = []string{fmt.Sprintf("%d %s", t.NumPeers, Plural(t.NumPeers, "peer collegato", "peer collegati"))}
	default:
		parts = []string{r.Progress, size}
	}
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " · ")
}

// BytesText is a size as people read it, in units of 2^10 (the same ones the
// plans and the lists of releases use, requests.SizeText): "812 KiB", "64,5
// MiB", "420 MiB", "3,99 GiB". The speeds (bar.go) stay decimal.
func BytesText(n int64) string {
	const kib, mib, gib, tib = 1 << 10, 1 << 20, 1 << 30, 1 << 40
	switch {
	case n <= 0:
		return "0 B"
	case n >= tib:
		return decimal(float64(n)/tib, 2) + " TiB"
	case n >= gib:
		return decimal(float64(n)/gib, 2) + " GiB"
	case n >= 100*mib:
		return fmt.Sprintf("%d MiB", n/mib)
	case n >= mib:
		return decimal(float64(n)/mib, 1) + " MiB"
	case n >= kib:
		return fmt.Sprintf("%d KiB", n/kib)
	}
	return fmt.Sprintf("%d B", n)
}

// Cut is a value of the list in two pieces, one after the other the value as
// it is: the wide list lines them up where they meet.
type Cut struct{ Key, A, B string }

// CutValue cuts a value of the row (its name as in DownloadRow's JSON): the
// peers before the bar, the ratio before the comma, the others before their
// unit. downloads.js has the same rule.
func CutValue(key, v string) Cut {
	at := strings.LastIndex(v, " ")
	switch key {
	case "peers":
		at = strings.Index(v, " / ")
	case "ratio":
		at = strings.Index(v, ",")
	}
	if at < 0 {
		return Cut{key, v, ""}
	}
	return Cut{key, v[:at], v[at:]}
}

// decimal writes x with at most places decimals, cut and not rounded up, and
// the comma.
func decimal(x float64, places int) string {
	p := math.Pow(10, float64(places))
	s := fmt.Sprintf("%.*f", places, math.Floor(x*p)/p)
	return strings.Replace(s, ".", ",", 1)
}

// ProgressText is the progress with one decimal, never 100% before the end:
// "42,3%", "99,9%", "100%".
func ProgressText(p float64) string {
	switch {
	case p >= 1:
		return "100%"
	case p <= 0:
		return "0%"
	}
	return decimal(p*100, 1) + "%"
}

// ETAShort is a time left for a column: "45 s", "12 min", "2 h 14 min",
// "3 g". Unknown is "∞" when the torrent should move (it downloads, or stands
// still), "" otherwise.
func ETAShort(sec int64, wanted bool) string {
	switch {
	case sec <= 0:
		if wanted {
			return "∞"
		}
		return ""
	case sec < 60:
		return fmt.Sprintf("%d s", sec)
	case sec < 3600:
		return fmt.Sprintf("%d min", (sec+30)/60)
	case sec < 86400:
		h, m := sec/3600, (sec%3600+30)/60
		if m == 60 {
			h, m = h+1, 0
		}
		if m == 0 {
			return fmt.Sprintf("%d h", h)
		}
		return fmt.Sprintf("%d h %d min", h, m)
	case sec < 100*86400:
		return fmt.Sprintf("%d g", (sec+43200)/86400)
	}
	return "∞"
}

var monthsShort = [...]string{"gen", "feb", "mar", "apr", "mag", "giu", "lug", "ago", "set", "ott", "nov", "dic"}

// DateText is a moment for a column: "oggi 18:22", "ieri 09:05",
// "14 nov 18:22", also of the year before, and "3 mar 2025" more than six months
// away (message 616); "—" when not known.
func DateText(t, now time.Time) string {
	if t.IsZero() {
		return "—"
	}
	t, now = t.In(time.Local), now.In(time.Local)
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		return "oggi " + t.Format("15:04")
	case time.Date(y1, m1, d1+1, 0, 0, 0, 0, time.Local).Equal(time.Date(y2, m2, d2, 0, 0, 0, 0, time.Local)):
		return "ieri " + t.Format("15:04")
	case !t.Before(now.AddDate(0, -6, 0)) && !t.After(now.AddDate(0, 6, 0)):
		return fmt.Sprintf("%d %s %s", d1, monthsShort[m1-1], t.Format("15:04"))
	}
	return fmt.Sprintf("%d %s %d", d1, monthsShort[m1-1], y1)
}

// DetailTracker is a tracker in the panel; State is empty before its first
// announce ends.
type DetailTracker struct {
	URL   string
	State string
}

var trackerTexts = map[download.TrackerState]string{
	download.TrackerAnswered:   "contattato",
	download.TrackerFailing:    "non risponde, riprovo",
	download.TrackerResolving:  "risolvo il nome",
	download.TrackerUnresolved: "nome non risolto, riprovo",
	download.TrackerBlocked:    "nome bloccato dal DNS",
	download.TrackerNoIPv6:     "non usato: IPv6, e il motore esce da un indirizzo IPv4",
	download.TrackerInvalid:    "non usato: indirizzo non valido",
}

// DownloadDetail is the panel of one torrent, by tab.
type DownloadDetail struct {
	Row      DownloadRow
	General  []KV
	Files    []DetailFile
	Peers    []DetailPeer
	PeerNote []string // pieces refused, bans, where the peers come from
	Trackers []DetailTracker
	// RequestID links the request of a torrent of the requests; 0 = none.
	RequestID int64
	Manual    bool // added by hand: it can be linked to a request
	// Orphan: a torrent of the requests without a request (DownloadItem.
	// Orphan); OrphanLink, when it can be linked (not blocked), is the
	// address of the link from the page of the orphans.
	Orphan     bool
	OrphanLink string
	// Retiring: its request deleted, it seeds to the minimum.
	Retiring bool
	Missing  []string
	// Pieces is the bar of the pieces, compressed; nil before the metadata.
	Pieces []PieceSeg
}

// KV is a name and its value.
type KV struct {
	Key   string
	Value string
}

// DetailFile is a file of a torrent.
type DetailFile struct {
	Name     string
	Size     string
	Pct      int
	Progress string
	Skipped  bool // not to be downloaded
	// Done is what is on the disk (the size by the progress), Left what is
	// still to come: «—» for a file not to be downloaded.
	Done string
	Left string
}

// DetailPeer is a connected peer.
type DetailPeer struct {
	Addr   string
	Source string
	// Client is the name of its client («—» when it says nothing); Pct and
	// Progress the part of the pieces it has; Down and Up the speeds of now
	// («0 B/s» when none).
	Client   string
	Pct      int
	Progress string
	Down, Up string
	// Network (TCP, uTP), Received and Sent (the whole connection): the
	// columns of a wide panel.
	Network        string
	Received, Sent string
}

// DownloadDetailInput is what the panel is built from.
type DownloadDetailInput struct {
	Item       DownloadItem
	Files      []download.File
	Peers      []PeerInput
	BadPieces  int64
	Banned     int
	FromPeers  int64
	FromWebSrc int64
	Trackers   []download.Tracker
	// Pieces are the runs of the states of the pieces, read only for the
	// torrent of the detail.
	Pieces   []PieceRun
	MinRatio float64
	MaxRatio float64
	Now      time.Time
}

// PeerInput is a peer as the engine names it: an address and a source code
// of the library (Tr, Hg, Ha, X, I, M), the client of its extended handshake
// and its peer ID, the network, the part of the pieces it has, the bytes
// both ways and the speeds of now in bytes per second.
type PeerInput struct {
	Addr           string
	Source         string
	Client         string
	PeerID         [20]byte
	Network        string
	Progress       float64
	Received, Sent int64
	Down, Up       float64
}

// peerIDClients are the clients of the peer IDs in the Azureus style
// (-qB4630-), by their two letters.
var peerIDClients = map[string]string{
	"qB": "qBittorrent",
	"TR": "Transmission",
	"DE": "Deluge",
	"UT": "µTorrent",
	"lt": "rTorrent",
	"LT": "libtorrent",
	"AZ": "Vuze",
	"BI": "BiglyBT",
}

// PeerClient is the name of the client of a peer: the one it gives in its
// extended handshake, else the one of its peer ID (qBittorrent 4.6.3 from
// -qB4630-), else «—».
func PeerClient(client string, id [20]byte) string {
	if c := strings.TrimSpace(client); c != "" {
		return c
	}
	if id[0] == '-' && id[7] == '-' {
		if name, ok := peerIDClients[string(id[1:3])]; ok {
			v := id[3:7]
			for _, c := range v {
				if c < '0' || c > '9' {
					return name
				}
			}
			ver := string(v[0]) + "." + string(v[1]) + "." + string(v[2])
			if v[3] != '0' {
				ver += "." + string(v[3])
			}
			return name + " " + ver
		}
	}
	return "—"
}

// networkText is the network of a connection as people read it: the
// library writes "tcp" or "udp", with a 4 or a 6 after it, and a
// connection over UDP is always uTP.
func networkText(n string) string {
	switch strings.ToLower(strings.TrimRight(n, "46")) {
	case "tcp":
		return "TCP"
	case "utp", "udp":
		return "uTP"
	case "":
		return "—"
	}
	return n
}

var peerSources = map[string]string{
	"Tr": "tracker",
	"Hg": "DHT",
	"Ha": "DHT (annuncio)",
	"X":  "PEX",
	"I":  "connessione in entrata",
	"M":  "dal magnet",
}

// BuildDownloadDetail writes the panel of a torrent.
func BuildDownloadDetail(in DownloadDetailInput) DownloadDetail {
	t := in.Item.T
	d := DownloadDetail{Row: downloadRow(in.Item, in.Now), RequestID: in.Item.RequestID, Manual: t.Role == download.RoleManual, Retiring: t.Role == download.RoleRetiring, Pieces: PieceBar(in.Pieces)}
	role := map[download.Role]string{
		download.RoleManaged:  "di una richiesta",
		download.RoleManual:   "aggiunto a mano",
		download.RoleRetiring: "in semina fino al minimo, poi si toglie da solo con i file",
	}[t.Role]
	if t.Role == download.RoleRetiring && t.State == download.StateError && t.Detail == "missing files" {
		role = retiringStopped
	}
	if in.Item.Orphan() {
		d.Orphan, role = true, orphanNote
		if !t.Invalid && !t.Conflict {
			d.OrphanLink = OrphanLinkHref(t.Hash)
		}
	}
	maxText := "nessuno"
	if in.MaxRatio > 0 {
		maxText = RatioText(in.MaxRatio)
	}
	avail := "non nota"
	if t.Availability >= 0 && t.Progress < 1 {
		avail = decimal(t.Availability, 2)
	} else if t.Progress >= 1 {
		avail = "completo da noi"
	}
	add := func(k, v string) { d.General = append(d.General, KV{k, v}) }
	add("Stato", d.Row.State)
	if role != "" {
		add("Ruolo", role)
	}
	if in.Item.RequestTitle != "" {
		add("Richiesta", in.Item.RequestTitle)
	}
	add("Dimensione", BytesText(t.Size))
	add("Scaricati", BytesText(t.Downloaded))
	add("Caricati", BytesText(t.Uploaded))
	add("Rapporto", fmt.Sprintf("%s (minimo %s, massimo %s)", RatioText(t.Ratio), RatioText(in.MinRatio), maxText))
	add("Disponibilità", avail)
	add("Aggiunto", DateText(in.Item.T.AddedAt, in.Now))
	if !in.Item.T.CompletedAt.IsZero() {
		add("Completato", DateText(in.Item.T.CompletedAt, in.Now))
	}
	add("Percorso", OrDash(t.ContentPath))
	add("Hash", t.Hash)
	if t.InfoHashV2 != "" && t.InfoHashV2 != t.Hash {
		add("Hash v2", t.InfoHashV2)
	}
	for _, f := range in.Files {
		done := int64(math.Round(float64(f.Size) * min(max(f.Progress, 0), 1)))
		left := BytesText(f.Size - done)
		if !f.Wanted {
			left = "—"
		}
		d.Files = append(d.Files, DetailFile{Name: f.Name, Size: BytesText(f.Size), Pct: int(math.Floor(f.Progress * 100)), Progress: ProgressText(f.Progress), Skipped: !f.Wanted,
			Done: BytesText(done), Left: left})
	}
	peers := slices.Clone(in.Peers)
	// the ones that give the most first, then the ones that have the most
	slices.SortStableFunc(peers, func(a, b PeerInput) int {
		if c := cmp.Compare(b.Down, a.Down); c != 0 {
			return c
		}
		return cmp.Compare(b.Progress, a.Progress)
	})
	for _, p := range peers {
		src := peerSources[p.Source]
		if src == "" {
			src = p.Source
		}
		prog := min(max(p.Progress, 0), 1)
		d.Peers = append(d.Peers, DetailPeer{Addr: p.Addr, Source: src, Client: PeerClient(p.Client, p.PeerID),
			Pct: int(math.Floor(prog * 100)), Progress: ProgressText(prog),
			Down: orZeroSpeed(int64(p.Down)), Up: orZeroSpeed(int64(p.Up)),
			Network: networkText(p.Network), Received: BytesText(p.Received), Sent: BytesText(p.Sent)})
	}
	if in.BadPieces > 0 {
		d.PeerNote = append(d.PeerNote, fmt.Sprintf("%d %s con dati sbagliati, scaricati di nuovo", in.BadPieces, Plural(int(in.BadPieces), "pezzo", "pezzi")))
	}
	if in.Banned > 0 {
		d.PeerNote = append(d.PeerNote, fmt.Sprintf("%d %s bloccati per dati sbagliati (per tutti i torrent)", in.Banned, Plural(in.Banned, "indirizzo", "indirizzi")))
	}
	if in.FromWebSrc > 0 {
		d.PeerNote = append(d.PeerNote, fmt.Sprintf("dai peer %s, dai web seed (HTTP) %s", BytesText(in.FromPeers), BytesText(in.FromWebSrc)))
	}
	for _, t := range in.Trackers {
		d.Trackers = append(d.Trackers, DetailTracker{URL: t.URL, State: trackerTexts[t.State]})
	}
	return d
}

// anyOf reports whether a torrent of the list is of the request.
func anyOf(items []DownloadItem, request int64) bool {
	for _, it := range items {
		if it.RequestID == request {
			return true
		}
	}
	return false
}

// LoadPieces are the pieces of a line that has " · " between them: the page
// wraps it only there, and draws the dot only between two on the same line.
func LoadPieces(s string) []string { return strings.Split(s, " · ") }
