package embedded

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The binaries before the database (up to 95f2202) kept the torrents of the
// engine in TORRENT_STATE_DIR: state.json, and the .torrent of each in
// torrents/HASH.torrent. At the start, once, they are imported into the
// database, and state.json becomes state.json.imported.

// stateVersion is the version of state.json this binary imports.
const stateVersion = 1

// stateFile is state.json, as the binaries before the database wrote it.
type stateFile struct {
	Version  int            `json:"version"`
	Torrents []savedTorrent `json:"torrents"`
}

type savedTorrent struct {
	V1       string     `json:"v1,omitempty"`
	V2       string     `json:"v2,omitempty"`
	Role     Role       `json:"role"`
	Paused   bool       `json:"paused,omitempty"`
	Magnet   string     `json:"magnet,omitempty"`
	Added    time.Time  `json:"added"`
	Trackers [][]string `json:"trackers,omitempty"`
	Uploaded int64      `json:"uploaded,omitempty"`
	Complete time.Time  `json:"complete,omitzero"`
}

func (e *Engine) statePath() string { return filepath.Join(e.cfg.StateDir, "state.json") }

// torrentFilePath is where the binaries before the database kept the
// .torrent of a torrent.
func (e *Engine) torrentFilePath(hash string) string {
	return filepath.Join(e.cfg.StateDir, "torrents", hash+".torrent")
}

// importState imports state.json into the database when the database has
// no torrent of the engine. All its torrents go in at once, or none (the
// engine does not start); a torrent with neither its .torrent nor a magnet
// is left out, with a warning. Only then is the file renamed: if that fails
// the engine starts anyway, and the torrents in the database stop a second
// import. With torrents in the database already (a start of this binary
// after one of a binary before it), the file is left as it is: the
// database wins.
func (e *Engine) importState(ctx context.Context) error {
	path := e.statePath()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("embedded: %s: %w", path, err)
	}
	kept, err := e.cfg.DB.EngineTorrents(ctx)
	if err != nil {
		return fmt.Errorf("embedded: the torrents of the database: %w", err)
	}
	if len(kept) > 0 {
		e.stateNotImported(path, len(kept))
		return nil
	}
	var st stateFile
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("embedded: state %s: %w", path, err)
	}
	if st.Version != stateVersion {
		return fmt.Errorf("embedded: state %s: version %d, this binary imports %d", path, st.Version, stateVersion)
	}
	rows := make([]store.EngineTorrent, 0, len(st.Torrents))
	seen := map[string]bool{}
	for _, sv := range st.Torrents {
		row, err := e.importedRow(sv)
		if err == nil && seen[row.Hash] {
			err = errors.New("twice in the state file")
		}
		if err != nil {
			e.log().Warn("embedded: torrent of the state file left out of the import", "hash", indexer.Hashes{V1: sv.V1, V2: sv.V2}.Primary(), "err", err)
			continue
		}
		seen[row.Hash] = true
		rows = append(rows, row)
	}
	if err := e.cfg.DB.ImportEngineTorrents(ctx, rows); err != nil {
		if errors.Is(err, store.ErrEngineTorrentsKept) {
			e.stateNotImported(path, -1)
			return nil
		}
		if errors.Is(err, store.ErrEngineTotalsKept) {
			e.log().Warn("embedded: the state file is not imported: the database has no torrent of the engine but its totals of all time are not at zero; "+
				"to import it, empty engine_totals too (UPDATE engine_totals SET downloaded = 0, uploaded = 0), as the procedure of the reimport in NOTES says",
				"state_file", path, "database", e.cfg.DB.Path())
			return nil
		}
		return fmt.Errorf("embedded: importing %s into the database: %w", path, err)
	}
	e.log().Info("embedded: state file imported into the database", "state_file", path, "database", e.cfg.DB.Path(),
		"torrents", len(rows), "left_out", len(st.Torrents)-len(rows))
	if err := os.Rename(path, path+".imported"); err != nil {
		e.log().Warn("embedded: the state file is imported but could not be renamed; it is not imported again while the database has torrents of the engine",
			"state_file", path, "err", err)
	}
	return nil
}

// stateNotImported tells that state.json is left as it is because the
// database has torrents already (n of them; -1: not known).
func (e *Engine) stateNotImported(path string, n int) {
	e.log().Warn("embedded: the state file is not imported: the database has torrents of the engine already, and the database wins; "+
		"to use the state file instead, remove by hand the torrents of the engine from the database, or to keep the database, remove the state file (see NOTES)",
		"state_file", path, "database", e.cfg.DB.Path(), "torrents_in_database", n)
}

// importedRow is the row of a torrent of state.json: with its .torrent from
// torrents/, or else with its magnet.
func (e *Engine) importedRow(sv savedTorrent) (store.EngineTorrent, error) {
	h := indexer.Hashes{V1: sv.V1, V2: sv.V2}
	if h.Primary() == "" {
		return store.EngineTorrent{}, errors.New("no hash")
	}
	switch sv.Role {
	case Managed, Manual:
	default:
		return store.EngineTorrent{}, fmt.Errorf("role %q", sv.Role)
	}
	row := store.EngineTorrent{Hash: h.Primary(), V1: sv.V1, V2: sv.V2, Role: string(sv.Role), Magnet: sv.Magnet, Trackers: sv.Trackers,
		AddedAt: sv.Added, CompleteAt: sv.Complete, Uploaded: sv.Uploaded, Paused: sv.Paused}
	data, err := os.ReadFile(e.torrentFilePath(h.Primary()))
	switch {
	case err == nil:
		row.Metainfo = data
		if s, err := fileSpec(data); err == nil {
			if info := specInfo(s); info != nil {
				row.ContentPath = filepath.Join(e.cfg.DownloadDir, info.BestName())
			}
		}
	case !errors.Is(err, fs.ErrNotExist):
		return store.EngineTorrent{}, err
	case sv.Magnet == "":
		return store.EngineTorrent{}, errors.New("no .torrent and no magnet")
	}
	return row, nil
}
