package integrated

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/store"
)

// TookName is the file, in the folder of the catalogs, that keeps how long
// the last search of each indexer took (message 466): a file and not a
// column, so that the schema does not change; the ids of the table, in
// milliseconds.
const TookName = "ricerche.json"

// TookFile is the path of TookName in a data folder.
func TookFile(dataDir string) string { return filepath.Join(dataDir, catalog.Dir, TookName) }

// tookMu serializes the changes of the file inside the process; another
// process (a command of the command line) writes nothing.
var tookMu sync.Mutex

// ReadTook reads how long the last search of each indexer took; no file is
// none.
func ReadTook(path string) (map[int64]time.Duration, error) {
	out := map[int64]time.Duration{}
	if path == "" {
		return out, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the durations of the searches: %w", err)
	}
	var raw map[string]int64
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("read the durations of the searches: %w", err)
	}
	for k, ms := range raw {
		if id, err := strconv.ParseInt(k, 10, 64); err == nil {
			out[id] = time.Duration(ms) * time.Millisecond
		}
	}
	return out, nil
}

// recordTook keeps d as the duration of the last search of indexer id;
// nothing without a path.
func recordTook(path string, id int64, d time.Duration) error {
	if path == "" {
		return nil
	}
	tookMu.Lock()
	defer tookMu.Unlock()
	cur, err := ReadTook(path)
	if err != nil {
		cur = map[int64]time.Duration{} // a broken file is written again
	}
	cur[id] = d
	raw := make(map[string]int64, len(cur))
	for k, v := range cur {
		raw[strconv.FormatInt(k, 10)] = v.Milliseconds()
	}
	return writeSearches(path, raw)
}

// writeSearches writes v in a file of the last searches, whole or not at all.
func writeSearches(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	tmp, err := os.CreateTemp(dir, ".ricerche-")
	if err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("write %s: %w", filepath.Base(path), werr)
	}
	return nil
}

// rowsFile is the file, beside the one of the durations, of the rows not
// whole of the last search of each indexer (message 518): only names of
// fields and counts, and only the indexers that have some. The binary of
// before does not know it.
func rowsFile(tookFile string) string { return filepath.Join(filepath.Dir(tookFile), "righe.json") }

func readRows(tookFile string) (map[int64]cardigann.RowCount, error) {
	out := map[int64]cardigann.RowCount{}
	if tookFile == "" {
		return out, nil
	}
	b, err := os.ReadFile(rowsFile(tookFile))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		return nil, fmt.Errorf("read the rows not whole of the searches: %w", err)
	}
	return out, nil
}

// recordRows keeps and logs the rows not whole of the last search of ix.
func (s *Set) recordRows(ix store.Indexer, c cardigann.RowCount) {
	if !c.Zero() {
		s.opts.Log.Info("indexer rows not whole", "indexer", ix.Name, "rows", c.String())
	}
	if s.opts.TookFile == "" {
		return
	}
	tookMu.Lock()
	defer tookMu.Unlock()
	cur, err := readRows(s.opts.TookFile)
	if err != nil {
		cur = map[int64]cardigann.RowCount{} // a broken file is written again
	}
	if _, had := cur[ix.ID]; err == nil && !had && c.Zero() {
		return
	}
	cur[ix.ID] = c
	if c.Zero() {
		delete(cur, ix.ID)
	}
	if err := writeSearches(rowsFile(s.opts.TookFile), cur); err != nil {
		s.opts.Log.Warn("rows of the search of the indexer not saved", "indexer", ix.Name, "err", err)
	}
}

// Rows are the rows not whole of the last search of each indexer that had
// some.
func (a *Admin) Rows() (map[int64]cardigann.RowCount, error) { return readRows(a.Set.opts.TookFile) }

// Took is how long the last search of each indexer took.
func (a *Admin) Took() (map[int64]time.Duration, error) { return ReadTook(a.Set.opts.TookFile) }
