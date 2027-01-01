package requests

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// «Riscarica quello che manca» (message 691, B): the database is there and files
// of the library are not. PlanRefill looks, title by title, and changes nothing;
// StartRefill writes down what the person confirmed, in one row of the table of
// the settings (config.RefillMark), and the rounds of the monitor do it
// (refill_run.go), each looking again at what it is about to do. So a stop at any
// point goes on at the next start, and what is confirmed while the data of a copy
// wait for «Riprendi» begins after it.
//
// The downloads stay as they are in the database, imported: none goes back to
// «in download», so nothing looks for an alternative or a replacement of them.
// No file is ever removed or written over here.

// RefillKind is what is done for the lost files of a download.
type RefillKind string

const (
	RefillLink   RefillKind = "link"   // whole among the downloads: only the hardlink
	RefillFetch  RefillKind = "fetch"  // the same torrent is downloaded again, then linked
	RefillSearch RefillKind = "search" // no torrent any more: searched as a new one
)

// RefillTitle is one download with files lost.
type RefillTitle struct {
	RequestID, GrabID int64
	Title             string // «Uno (2001)», «Serie, stagione 1: le puntate 2 e 3»
	Release           string
	Kind              RefillKind
	Files             int   // that come back in the library
	Bytes             int64 // to download: known for RefillFetch (0 when its torrent is another's here too), about for RefillSearch
	Choose            bool  // RefillSearch: the person chooses the release, nothing is sent
	Chosen            bool  // the person had chosen the release that is lost, and the program looks for another (RefillSearch)
	Waits             bool  // RefillFetch: without sources it stays and waits, no other release is taken
	ByHand            bool  // RefillSearch: no automatic search looks for it (specials, single episodes)

	imports []int64
}

// RefillLeft is a download with something to say that is left alone.
type RefillLeft struct {
	RequestID int64
	Title     string
	Why       string // in Italian
}

// RefillGoing is a download confirmed before and not done yet.
type RefillGoing struct {
	RequestID int64
	Title     string
	Kind      RefillKind
	Note      string // why it does not go on, in Italian; "" when it does
}

// The folders of RefillFolder.Key.
const (
	FolderDownloads = "download"
	FolderMovies    = "film"
	FolderShows     = "serie"
)

// RefillFolder is a folder with files the database knows.
type RefillFolder struct {
	Key, Path string
	Files     int  // that should be there
	Missing   int  // that are not
	Gone      bool // the folder itself is not there
}

// Empty reports whether none of its files is there: a disk not mounted looks so.
func (f RefillFolder) Empty() bool { return f.Files > 0 && f.Missing == f.Files }

// Name is the folder in a sentence, in Italian.
func (f RefillFolder) Name() string {
	return map[string]string{FolderDownloads: "dei download", FolderMovies: "dei film", FolderShows: "delle serie"}[f.Key]
}

// RefillPlan is what StartRefill would do now.
type RefillPlan struct {
	Titles []RefillTitle
	// Titles (requests) by what is done for them; Choose are those of Search
	// that the person chooses a release for.
	Link, Fetch, Search, Choose int
	Files                       int // of the library that come back, or are searched

	Bytes       int64 // to download for the same torrents, at least
	SearchBytes int64 // about, for what is searched: the weight of the files lost
	Free        int64 // on the disk of the downloads
	FreeUnknown bool

	// OnlyDownloads are the titles whole in the library whose files are not
	// among the downloads any more: nothing is downloaded for them.
	OnlyDownloads int
	Left          []RefillLeft
	Going         []RefillGoing
	Folders       []RefillFolder

	Warnings []string // in Italian
	Blocked  string   // why it cannot start, in Italian; "" when it can
	Ask      string   // what the person has to say yes to besides (sure), in Italian; "" when nothing
	Token    string   // StartRefill wants the one of the plan that was shown

	// StallAfter is how long nobody has a torrent before another release is searched.
	StallAfter time.Duration

	going int64 // bytes still to come for what was confirmed before
}

// Nothing reports whether there is nothing to do.
func (p RefillPlan) Nothing() bool { return len(p.Titles) == 0 }

// What StartRefill refuses; nothing was done, and the plan given is the one of now.
var (
	ErrRefillChanged = errors.New("the plan of the missing files has changed")
	ErrRefillNothing = errors.New("no file is missing")
	ErrRefillBlocked = errors.New("the missing files cannot be downloaded now")  // RefillPlan.Blocked
	ErrRefillSure    = errors.New("the folders with no file were not confirmed") // RefillPlan.Ask
)

// refillMark is the value of config.RefillMark: what was confirmed and is not
// done yet. No path is in it.
type refillMark struct {
	// Sure are the folders with no file that the person said are the right ones
	// (RefillFolder.Key), until they have one.
	Sure    []string      `json:"sure,omitempty"`
	Entries []refillEntry `json:"entries"`
}

type refillEntry struct {
	Grab    int64      `json:"grab"`
	Kind    RefillKind `json:"kind"`
	Imports []int64    `json:"imports"`           // the rows of the files lost
	Asked   bool       `json:"asked,omitempty"`   // the torrent was asked its data again
	Started bool       `json:"started,omitempty"` // and was seen to go, resumed if it was paused
	Note    string     `json:"note,omitempty"`    // why it does not go on, in Italian
}

func (e refillEntry) is(o refillEntry) bool { return e.Grab == o.Grab && e.Kind == o.Kind }

func readRefill(ctx context.Context, st *store.Store) (m refillMark, restored bool, err error) {
	v, err := st.Settings(ctx)
	if err != nil {
		return m, false, err
	}
	restored = v[config.RestoredMark] != ""
	if text := v[config.RefillMark]; text != "" {
		if json.Unmarshal([]byte(text), &m) != nil {
			m = refillMark{} // not ours: the person looks again, and the monitor goes on
		}
	}
	return m, restored, nil
}

// changeRefill reads the mark in tx, changes it and writes it.
func changeRefill(ctx context.Context, tx *store.Store, change func(*refillMark)) error {
	m, _, err := readRefill(ctx, tx)
	if err != nil {
		return err
	}
	change(&m)
	if len(m.Entries) == 0 {
		return tx.UnsetSetting(ctx, config.RefillMark)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return tx.SetSetting(ctx, config.RefillMark, string(b))
}

// refilling reports whether the files of a grab are to come back: no automatic
// replacement of it begins meanwhile.
func (s *Service) refilling(ctx context.Context, grabID int64) (bool, error) {
	m, _, err := readRefill(ctx, s.Store)
	return slices.ContainsFunc(m.Entries, func(e refillEntry) bool { return e.Grab == grabID }), err
}

// allTorrents are the torrents of the client, of any role for one that has them.
func (s *Service) allTorrents(ctx context.Context) ([]download.Torrent, error) {
	if c, ok := s.Torrents.(download.Controller); ok {
		return c.ListAll(ctx)
	}
	return s.Torrents.List(ctx)
}

func (s *Service) filesOf(ctx context.Context, hash string) ([]download.File, error) {
	if c, ok := s.Torrents.(download.Controller); ok {
		return c.FilesOf(ctx, hash)
	}
	return s.Torrents.Files(ctx, hash)
}

func torrentOfIDs(all []download.Torrent, ids []string) *download.Torrent {
	for i := range all {
		if all[i].Has(ids...) {
			return &all[i]
		}
	}
	return nil
}

// wholeTorrent reports whether the client is sure to have every file of t.
func wholeTorrent(t *download.Torrent) bool {
	return t.Progress >= 1 && !t.Checking && !settling(t.State) && t.State != download.StateError && !t.Invalid && !t.Conflict
}

// beingChecked: whether it is whole is not known yet.
func beingChecked(t *download.Torrent) bool {
	return t.State != download.StateError && (t.Checking || settling(t.State))
}

// isThere reports whether p is a file of this size. One that cannot be looked at
// for another reason than not being there is an error.
func isThere(p string, size int64) (bool, error) {
	fi, err := os.Stat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	}
	return fi.Mode().IsRegular() && fi.Size() == size, nil
}

// refillRow is a file of the library and where it came from.
type refillRow struct {
	im     store.Import
	lost   bool   // not in the library
	other  bool   // there, and of another weight than the one remembered
	source string // among the downloads; "" when not known
	ready  bool   // source is there, with its weight
	whole  bool   // and the client has every piece of it, whatever the rest of its torrent
}

// refillRows looks at the files of a grab. t is its torrent, with its files; nil
// when it is not in the client any more: then the file remembered counts when it
// has the very weight of the one imported and no torrent is writing there.
func refillRows(imports []store.Import, t *download.Torrent, files []download.File, all []download.Torrent) ([]refillRow, error) {
	var rows []refillRow
	for _, im := range imports {
		r := refillRow{im: im}
		fi, err := os.Lstat(im.Dest)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			r.lost = true
		case err != nil:
			return nil, err
		default:
			r.other = im.Size > 0 && fi.Mode().IsRegular() && fi.Size() != im.Size
		}
		size, progress := im.Size, 1.0
		if t == nil {
			r.source = im.Source
		} else {
			r.source, size, progress = sourceIn(t, files, im)
		}
		if r.source != "" && (t != nil || size > 0) {
			if r.ready, err = isThere(r.source, size); err != nil {
				return nil, err
			}
		}
		if t == nil && r.ready {
			r.ready = !slices.ContainsFunc(all, func(o download.Torrent) bool { return samePlace(o.ContentPath, r.source) && !wholeTorrent(&o) })
		}
		r.whole = r.ready && progress >= 1
		rows = append(rows, r)
	}
	return rows, nil
}

// sourceIn is the file of the torrent t that im was made from: the one at that
// path or, with the folder of the downloads moved, the only one with its name and
// its weight. With its size, and how much of it the client has.
func sourceIn(t *download.Torrent, files []download.File, im store.Import) (found string, size int64, progress float64) {
	n := 0
	for _, f := range files {
		p := filepath.Join(t.SavePath, filepath.FromSlash(f.Name))
		if !library.Inside(t.SavePath, p) {
			continue
		}
		if p == filepath.Clean(im.Source) {
			return p, f.Size, f.Progress
		}
		if filepath.Base(p) == filepath.Base(im.Source) && f.Size == im.Size {
			found, size, progress, n = p, f.Size, f.Progress, n+1
		}
	}
	if n != 1 {
		return "", 0, 0
	}
	return found, size, progress
}

// refillHeld splits the files lost of a download whose torrent is gone: held are
// those of a film, or of an episode, whose video is nowhere while a subtitle of
// it is still in the library or among the downloads (rows are all the files of
// the download). The row of the subtitle would hold the episode, so nobody would
// search it, and the subtitle of a new release of the film would find its place
// taken: they are left to the person.
func refillHeld(rows, lost []refillRow) (held, free []refillRow) {
	same := func(a, b refillRow) bool {
		x, y := ImportedEpisodes(a.im), ImportedEpisodes(b.im)
		return a.im.Season == b.im.Season && (len(x)+len(y) == 0 || slices.ContainsFunc(x, func(e int) bool { return slices.Contains(y, e) }))
	}
	stuck, _ := splitRows(lost, func(r refillRow) bool {
		return !r.ready && !library.IsSubtitle(r.im.Dest) && slices.ContainsFunc(rows, func(o refillRow) bool {
			return library.IsSubtitle(o.im.Dest) && (!o.lost || o.ready) && same(r, o)
		})
	})
	return splitRows(lost, func(r refillRow) bool {
		return (!r.ready || library.IsSubtitle(r.im.Dest)) && slices.ContainsFunc(stuck, func(v refillRow) bool { return same(r, v) })
	})
}

// missingBytes is what a torrent lacks on the disk, by the files that are not
// there or not of their weight.
func missingBytes(t *download.Torrent, files []download.File) (n int64, err error) {
	for _, f := range files {
		if !f.Wanted || f.Size == 0 {
			continue
		}
		there, err := isThere(filepath.Join(t.SavePath, filepath.FromSlash(f.Name)), f.Size)
		if err != nil {
			return 0, err
		}
		if !there {
			n += f.Size
		}
	}
	return n, nil
}

// Redownload is the «Scarica di nuovo» of a torrent, for who is asked by the
// person: refused (ErrLibraryChanged) when it would write on a file changed in
// the library, by the same judgement of «Riscarica quello che manca».
func Redownload(ctx context.Context, c download.Controller, hash string) error {
	all, err := c.ListAll(ctx)
	if err != nil {
		return fmt.Errorf("list torrents: %w", err)
	}
	if t := torrentOfIDs(all, []string{hash}); t != nil {
		files, err := c.FilesOf(ctx, t.Hash)
		if err != nil {
			return fmt.Errorf("files of the torrent: %w", err)
		}
		if edited, err := refillWouldRewrite(t, files); err != nil {
			return fmt.Errorf("look at the files of the torrent: %w", err)
		} else if edited {
			return ErrLibraryChanged
		}
	}
	return c.Redownload(ctx, hash)
}

// ErrLibraryChanged: a file of the torrent was changed in the library, where it
// is the same file of the downloads.
var ErrLibraryChanged = errors.New("a file of the torrent was changed in the library: downloading it again would write on it")

// refillWouldRewrite reports whether downloading the torrent again would write on
// a file that somebody changed in the library: the engine checks the whole torrent
// and writes the wrong pieces in place, and a file with another name too (a
// hardlink: the one of the library) changes there as well. Seen by its weight: a
// change that keeps it is not seen without reading the pieces (message 692).
func refillWouldRewrite(t *download.Torrent, files []download.File) (bool, error) {
	for _, f := range files {
		p := filepath.Join(t.SavePath, filepath.FromSlash(f.Name))
		if !library.Inside(t.SavePath, p) {
			continue
		}
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && fi.Mode().IsRegular() && fi.Size() != f.Size && st.Nlink > 1 {
			return true, nil
		}
	}
	return false, nil
}

// refillComing reports whether something else is bringing what g holds: a
// download on its way, or a replacement. Those have their own rules.
func (s *Service) refillComing(ctx context.Context, g store.Grab, grabs []store.Grab) (bool, error) {
	if !inTheLibrary(g) {
		return true, nil
	}
	if has, err := s.Store.HasSwapForGrab(ctx, g.ID); err != nil || has {
		return has, err
	}
	return slices.ContainsFunc(grabs, func(o store.Grab) bool {
		return o.ID != g.ID && (o.State.Active() || o.State == store.GrabReserved) && holdingOf(o).shares(holdingOf(g))
	}), nil
}

const (
	refillOther      = "in libreria c'è un file con un peso diverso da quello ricordato: non lo tocco"
	refillComingNote = "c'è già un altro download in corso per questo titolo"
	refillOutside    = "il file stava fuori dalle cartelle della libreria di adesso"
	refillNotOurs    = "il suo torrent è fermo perché i suoi file finirebbero su quelli di un altro"
	refillLeaving    = "il suo torrent sta per essere tolto"
	refillQBT        = "il torrent è in qBittorrent, e da qui non si può riscaricare: in qBittorrent fai «Forza ricontrollo» e poi «Avvia». Quando è intero, torna qui per rimetterlo in libreria"
	refillEdited     = "un altro file dello stesso torrent è stato cambiato in libreria, dove è lo stesso file dei download: riscaricare lo riscriverebbe com'era, quindi non lo faccio"
	refillSubtitle   = "mancano solo i sottotitoli, e non sono più fra i download"
	refillSubLeft    = "il video non c'è più da nessuna parte, ma ci sono ancora i suoi sottotitoli, e finché ci sono non lo cerco di nuovo: cancella il file dei sottotitoli dalla libreria e dai download, poi guarda di nuovo"
	refillNoSource   = "non si sa quale file del torrent era"
)

// PlanRefill looks at every file of the library and at where it came from. It
// changes nothing, and asks nobody but the downloader and the disk.
func (s *Service) PlanRefill(ctx context.Context) (RefillPlan, error) {
	p := RefillPlan{StallAfter: s.stallAfter()}
	mark, _, err := readRefill(ctx, s.Store)
	if err != nil {
		return p, err
	}
	all, err := s.allTorrents(ctx)
	if err != nil {
		return p, fmt.Errorf("list torrents: %w", err)
	}
	reqs, err := s.Store.Requests(ctx)
	if err != nil {
		return p, err
	}
	slices.SortStableFunc(reqs, func(a, b store.Request) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), cmp.Compare(a.ID, b.ID))
	})
	weighed := map[string]bool{} // torrents already counted: a pack is one for all its seasons
	for _, req := range reqs {
		if err := ctx.Err(); err != nil {
			return p, err
		}
		if err := s.planRefillOf(ctx, &p, req, all, mark, weighed); err != nil {
			return p, fmt.Errorf("files of request %d: %w", req.ID, err)
		}
	}
	about := map[int64]bool{}
	for _, x := range p.Titles {
		for _, id := range x.imports {
			about[id] = true
		}
	}
	if p.Folders, err = s.refillFolders(ctx, all, about); err != nil {
		return p, err
	}
	s.judgeRefill(&p)
	p.Token = p.token()
	return p, nil
}

func (s *Service) planRefillOf(ctx context.Context, p *RefillPlan, req store.Request, all []download.Torrent, mark refillMark, weighed map[string]bool) error {
	imports, err := s.Store.Imports(ctx, req.ID)
	if err != nil || len(imports) == 0 {
		return err
	}
	grabs, err := s.Store.Grabs(ctx, req.ID)
	if err != nil {
		return err
	}
	items, err := s.Store.Items(ctx, req.ID)
	if err != nil {
		return err
	}
	counted := map[RefillKind]bool{}
	onlyDownloads, choose := false, false
	for _, g := range grabs {
		mine := rowsOf(g, imports)
		if len(mine) == 0 {
			continue
		}
		t := torrentOfIDs(all, g.IDs())
		var files []download.File
		if t != nil {
			if files, err = s.filesOf(ctx, t.Hash); err != nil && !errors.Is(err, download.ErrNoTorrent) {
				return err
			}
		}
		rows, err := refillRows(mine, t, files, all)
		if err != nil {
			return err
		}
		var lost, others []refillRow
		gone := false
		for _, r := range rows {
			switch {
			case r.lost:
				lost = append(lost, r)
			case r.other:
				others = append(others, r)
			default:
				gone = gone || t != nil && !r.ready && !beingChecked(t)
			}
		}
		left := func(rows []refillRow, why string) {
			p.Left = append(p.Left, RefillLeft{req.ID, refillName(req, rows), why})
		}
		if len(others) > 0 {
			left(others, refillOther)
		}
		if len(lost) == 0 {
			onlyDownloads = onlyDownloads || gone
			continue
		}
		going := false
		for _, e := range mark.Entries {
			if e.Grab == g.ID {
				p.Going = append(p.Going, RefillGoing{req.ID, refillName(req, lost), e.Kind, e.Note})
				going = going || e.Note == ""
			}
		}
		if going {
			if t != nil && !weighed[t.Hash] && !wholeTorrent(t) {
				weighed[t.Hash] = true
				p.going += int64(float64(t.Size) * (1 - t.Progress))
			}
			continue
		}
		coming, err := s.refillComing(ctx, g, grabs)
		if err != nil {
			return err
		}
		if coming {
			left(lost, refillComingNote)
			continue
		}
		if slices.ContainsFunc(lost, func(r refillRow) bool { return s.refillRoot(r.im.Dest) == "" }) {
			left(lost, refillOutside)
			continue
		}
		add := func(kind RefillKind, rows []refillRow) *RefillTitle {
			x := RefillTitle{RequestID: req.ID, GrabID: g.ID, Title: refillName(req, rows), Release: g.Title, Kind: kind, Files: len(rows)}
			for _, r := range rows {
				x.imports = append(x.imports, r.im.ID)
			}
			p.Titles = append(p.Titles, x)
			p.Files += len(rows)
			counted[kind] = true
			return &p.Titles[len(p.Titles)-1]
		}
		if t == nil {
			held, free := refillHeld(rows, lost)
			if len(held) > 0 {
				left(held, refillSubLeft)
			}
			ready, search := splitRows(free, func(r refillRow) bool { return r.ready })
			if len(ready) > 0 {
				add(RefillLink, ready)
			}
			if len(search) == 0 {
				continue
			}
			if !slices.ContainsFunc(search, func(r refillRow) bool { return !library.IsSubtitle(r.im.Dest) }) {
				left(search, refillSubtitle)
				continue
			}
			x := add(RefillSearch, search)
			for _, r := range search {
				x.Bytes += r.im.Size
			}
			x.Choose, x.ByHand, x.Chosen = req.ByHand, searchedByHandOnly(req, items, g), byHand(g) && !req.ByHand
			choose = choose || req.ByHand
			p.SearchBytes += x.Bytes
			continue
		}
		// A file that the client has whole is only linked, also while others of its
		// torrent are missing.
		place, fetch := splitRows(lost, func(r refillRow) bool { return r.whole || r.ready && (wholeTorrent(t) || beingChecked(t)) })
		_, control := s.Torrents.(download.Controller)
		switch {
		case t.Invalid || t.Conflict:
			left(lost, refillNotOurs)
		case t.Role == download.RoleRetiring:
			left(lost, refillLeaving)
		default:
			if len(place) > 0 {
				add(RefillLink, place)
			}
			if len(fetch) == 0 {
				continue
			}
			if slices.ContainsFunc(fetch, func(r refillRow) bool { return r.source == "" }) {
				left(fetch, refillNoSource)
				continue
			}
			if !control {
				left(fetch, refillQBT)
				continue
			}
			if edited, err := refillWouldRewrite(t, files); err != nil {
				return err
			} else if edited {
				left(fetch, refillEdited)
				continue
			}
			shared, err := s.refillShared(ctx, g, t, grabs)
			if err != nil {
				return err
			}
			x := add(RefillFetch, fetch)
			x.Waits = req.ByHand || byHand(g) || shared || g.State != store.GrabImported || len(fetch) != len(rows)
			if weighed[t.Hash] {
				continue
			}
			weighed[t.Hash] = true
			if x.Bytes, err = missingBytes(t, files); err != nil {
				return err
			}
			p.Bytes += x.Bytes
		}
	}
	for kind, n := range map[RefillKind]*int{RefillLink: &p.Link, RefillFetch: &p.Fetch, RefillSearch: &p.Search} {
		if counted[kind] {
			*n++
		}
	}
	if choose {
		p.Choose++
	}
	if onlyDownloads && len(counted) == 0 {
		p.OnlyDownloads++
	}
	return nil
}

func splitRows(rows []refillRow, is func(refillRow) bool) (yes, no []refillRow) {
	for _, r := range rows {
		if is(r) {
			yes = append(yes, r)
		} else {
			no = append(no, r)
		}
	}
	return yes, no
}

// searchedByHandOnly reports whether no automatic search looks for what g is a
// download of: a special, or episodes of a season that was not asked for.
func searchedByHandOnly(req store.Request, items []store.Item, g store.Grab) bool {
	if req.Kind != string(tmdb.KindShow) {
		return false
	}
	return g.Season == 0 || !slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == g.Season && it.Episode == 0 })
}

// refillName is the title of some files of a request, in Italian.
func refillName(req store.Request, rows []refillRow) string {
	name := req.Title
	if req.Kind != string(tmdb.KindShow) {
		if req.Year > 0 {
			name += fmt.Sprintf(" (%d)", req.Year)
		}
		return name
	}
	season := rows[0].im.Season
	var eps []int
	for _, r := range rows {
		eps = append(eps, ImportedEpisodes(r.im)...)
	}
	if season > 0 {
		name += fmt.Sprintf(", stagione %d", season)
	} else {
		name += ", speciali"
	}
	if eps = sortedCopy(eps); len(eps) > 0 {
		name += ": " + episodesLabel(eps)
	}
	return name
}

// refillRoot is the folder of the library a file is in, "" for none.
func (s *Service) refillRoot(dest string) string {
	if s.Library == nil {
		return ""
	}
	for _, root := range []string{s.Library.MoviesDir, s.Library.TVDir} {
		if root != "" && library.Inside(root, dest) {
			return root
		}
	}
	return ""
}

// refillFolders counts, for the three folders, the files the database knows and
// those that are there: of the library those imported, of the downloads the
// torrents of the library still in the client, and the files that those of about
// (rows of the imports, what is to come back) were made from when their torrent
// went. Of the other files whose torrent went only those still there count: most
// went with it, and nothing is wrong.
func (s *Service) refillFolders(ctx context.Context, all []download.Torrent, about map[int64]bool) ([]RefillFolder, error) {
	downloads := RefillFolder{Key: FolderDownloads, Path: s.SavePath}
	movies, shows := RefillFolder{Key: FolderMovies}, RefillFolder{Key: FolderShows}
	if s.Library != nil {
		movies.Path, shows.Path = s.Library.MoviesDir, s.Library.TVDir
	}
	count := func(f *RefillFolder, p string) {
		f.Files++
		if _, err := os.Lstat(p); err != nil {
			f.Missing++
		}
	}
	grabs, err := s.Store.LibraryGrabs(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	requests, alone := map[int64]bool{}, map[int64]bool{}
	for _, g := range grabs {
		requests[g.RequestID] = true
		t := torrentOfIDs(all, g.IDs())
		alone[g.ID] = t == nil
		if t != nil && !seen[t.Hash] && t.ContentPath != "" {
			seen[t.Hash] = true
			count(&downloads, t.ContentPath)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(requests)) {
		imports, err := s.Store.Imports(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, im := range imports {
			if alone[im.GrabID] && library.Inside(s.SavePath, im.Source) {
				if _, err := os.Lstat(im.Source); err == nil || about[im.ID] {
					count(&downloads, im.Source)
				}
			}
			switch s.refillRoot(im.Dest) {
			case "":
			case shows.Path:
				count(&shows, im.Dest)
			default:
				count(&movies, im.Dest)
			}
		}
	}
	out := []RefillFolder{downloads, movies, shows}
	for i := range out {
		if out[i].Path != "" {
			fi, err := os.Stat(out[i].Path)
			out[i].Gone = err != nil || !fi.IsDir()
		}
	}
	return out, nil
}

// judgeRefill says what stops the plan and what it asks.
func (s *Service) judgeRefill(p *RefillPlan) {
	if p.Nothing() {
		return
	}
	var gone, empty []string
	for _, f := range p.Folders {
		switch {
		case f.Gone && (f.Files > 0 || f.Key == FolderDownloads):
			gone = append(gone, fmt.Sprintf("La cartella %s (%s) non c'è.", f.Name(), f.Path))
		case f.Empty():
			empty = append(empty, fmt.Sprintf("Nella cartella %s (%s) non c'è nessuno dei file che dovrebbero esserci (%d).", f.Name(), f.Path, f.Files))
		}
	}
	free, err := s.freeSpace()
	p.Free, p.FreeUnknown = free, err != nil
	switch {
	case len(gone) > 0:
		p.Blocked = strings.Join(gone, " ") + " Collega il disco, o correggi la cartella nelle Impostazioni, e riprova."
	case err == nil && p.Bytes > 0 && p.Bytes+p.going > free:
		p.Blocked = fmt.Sprintf("Non c'è abbastanza spazio sul disco dei download: servono %s e ce ne sono %s.", SizeText(p.Bytes+p.going), SizeText(free))
	case s.Indexer == nil:
		p.Blocked = "Eminenza non sta controllando i download: completa le Impostazioni e riavvia."
	}
	if len(empty) > 0 {
		p.Ask = strings.Join(empty, " ") + " Se un disco è staccato, i file finirebbero nella cartella vuota che sta sotto: sei sicuro che il disco sia quello giusto?"
	}
	if err != nil && p.Bytes > 0 {
		p.Warnings = append(p.Warnings, "Non si riesce a leggere quanto spazio c'è sul disco dei download.")
	}
	if err == nil && p.Blocked == "" && p.SearchBytes > 0 && p.Bytes+p.SearchBytes > free {
		p.Warnings = append(p.Warnings, fmt.Sprintf("Per i titoli da cercare di nuovo lo spazio può non bastare: pesavano %s.", SizeText(p.SearchBytes)))
	}
	if p.Fetch > 0 {
		p.Warnings = append(p.Warnings, "I dati riscaricati si sommano a quelli già ricevuti: il rapporto di questi torrent scende, e possono restare in semina più a lungo. Quello che hanno già inviato resta contato.")
	}
	if n := countTitles(p.Titles, func(x RefillTitle) bool { return x.ByHand }); n > 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%d %s la ricerca automatica non c'è (speciali o puntate singole): %s dalla pagina del titolo.",
			n, plural(n, "volta", "volte"), plural(n, "va cercata", "vanno cercate")))
	}
}

func countTitles(l []RefillTitle, is func(RefillTitle) bool) (n int) {
	for _, x := range l {
		if is(x) {
			n++
		}
	}
	return n
}

// token is of what the plan does and asks; not the free space, which always moves.
func (p RefillPlan) token() string {
	h := sha256.New()
	for _, x := range p.Titles {
		fmt.Fprintf(h, "%d\x00%s\x00%v\x00%d\x00%v\x00%v\x00%v\x00%v\x01", x.GrabID, x.Kind, x.imports, x.Bytes, x.Choose, x.ByHand, x.Chosen, x.Waits)
	}
	for _, l := range p.Left {
		fmt.Fprintf(h, "%d\x00%s\x00%s\x02", l.RequestID, l.Title, l.Why)
	}
	for _, f := range p.Folders {
		fmt.Fprintf(h, "%s\x00%v\x00%v\x03", f.Path, f.Gone, f.Empty())
	}
	return hex.EncodeToString(h.Sum(nil))
}

// StartRefill does the plan that was shown (token): it is made again now, and
// with another one nothing is done (ErrRefillChanged). sure is the yes to
// RefillPlan.Ask. The work is of the next rounds of the monitor, which begins at
// once; what was confirmed before goes on.
func (s *Service) StartRefill(ctx context.Context, token string, sure bool) (RefillPlan, error) {
	s.refillMu.Lock()
	defer s.refillMu.Unlock()
	p, err := s.PlanRefill(ctx)
	switch {
	case err != nil:
		return p, err
	case p.Token != token:
		return p, ErrRefillChanged
	case p.Nothing():
		return p, ErrRefillNothing
	case p.Blocked != "":
		return p, ErrRefillBlocked
	case p.Ask != "" && !sure:
		return p, ErrRefillSure
	}
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		return changeRefill(ctx, tx, func(m *refillMark) {
			for _, f := range p.Folders {
				if f.Empty() && !slices.Contains(m.Sure, f.Key) {
					m.Sure = append(m.Sure, f.Key)
				}
			}
			again := map[int64]bool{}
			for _, x := range p.Titles {
				again[x.GrabID] = true
			}
			m.Entries = slices.DeleteFunc(m.Entries, func(e refillEntry) bool { return again[e.Grab] })
			for _, x := range p.Titles {
				m.Entries = append(m.Entries, refillEntry{Grab: x.GrabID, Kind: x.Kind, Imports: x.imports})
			}
		})
	})
	if err != nil {
		return p, fmt.Errorf("save what is to be downloaded again: %w", err)
	}
	s.log().Info("the person asks for the missing files", "titles_linked", p.Link, "titles_fetched", p.Fetch, "titles_searched", p.Search, "to_choose", p.Choose,
		"files", p.Files, "bytes", p.Bytes, "sure", sure)
	s.Wake()
	return p, nil
}

// refillSeen is when a torrent downloaded again was last seen to go on, by this
// process.
type refillSeen struct {
	progress float64
	at       time.Time
	round    int // the last one that could have downloaded it: after one that could not, the time starts again
}
