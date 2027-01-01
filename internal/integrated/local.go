package integrated

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/store"
)

// LocalDir is the folder of the own definitions inside the data folder
// («Definizioni tue»: a tracker the catalog has not, or a definition
// corrected by hand), one <id>.yml each.
const LocalDir = "indexer"

// MaxLocalSize bounds an own definition (the largest of the catalog is a
// few tens of KiB).
const MaxLocalSize = 1 << 20

// ErrTooLarge is an uploaded file over MaxLocalSize.
var ErrTooLarge = fmt.Errorf("file più grande di %d KiB", MaxLocalSize>>10)

// ErrLocalInUse is the deletion of an own definition an indexer uses.
var ErrLocalInUse = errors.New("un indexer usa questa definizione: eliminalo prima")

var localName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)

// LocalFile is an own definition of the folder.
type LocalFile struct {
	ID      string
	Name    string
	SHA     string
	Verdict catalog.Verdict
	// Err is why the file does not read (then Name and Verdict are not set).
	Err string
	// UsedBy is the indexer that searches with it ("" none).
	UsedBy string
}

func (a *Admin) localDir() string { return filepath.Join(a.DataDir, LocalDir) }

func (a *Admin) localPath(id string) (string, error) {
	if !localName.MatchString(id) {
		return "", fmt.Errorf("id %q non valido per un file", id)
	}
	return filepath.Join(a.localDir(), id+".yml"), nil
}

// LocalDefinition reads an own definition by id.
func (a *Admin) LocalDefinition(id string) ([]byte, error) {
	p, err := a.localPath(id)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("definizione tua %s non trovata", id)
	}
	return b, err
}

// LocalFiles lists the own definitions, by id.
func (a *Admin) LocalFiles(ctx context.Context) ([]LocalFile, error) {
	entries, err := os.ReadDir(a.localDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read own definitions: %w", err)
	}
	rows, err := a.store().Indexers(ctx)
	if err != nil {
		return nil, err
	}
	var out []LocalFile
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".yml")
		if !ok || e.IsDir() || !localName.MatchString(id) {
			continue
		}
		lf := LocalFile{ID: id}
		data, err := os.ReadFile(filepath.Join(a.localDir(), e.Name()))
		if err != nil {
			lf.Err = err.Error()
		} else if def, err := cardigann.Parse(data); err != nil {
			lf.Err = "illeggibile: " + err.Error()
		} else {
			lf.Name, lf.SHA, lf.Verdict = def.Name, catalog.BlobSHA(data), catalog.Classify(data)
			if def.ID != id {
				lf.Err = fmt.Sprintf("il file si chiama %s ma la definizione è di %s", id, def.ID)
			}
		}
		if i := slices.IndexFunc(rows, func(ix store.Indexer) bool { return ix.Origin == "local" && ix.DefID == id }); i >= 0 {
			lf.UsedBy = rows[i].Name
		}
		out = append(out, lf)
	}
	return out, nil
}

// Uploaded is how an upload went: saved (a new id, or the same file
// again), or an update of an own definition that waits for a confirmation.
type Uploaded struct {
	ID      string
	Saved   bool
	Same    bool    // the file was there already, equal
	Pending *Update // the differences to confirm (ConfirmUpload)
}

// Upload checks a definition and keeps it among the own ones: one that
// does not read is not saved; one with the id of an own definition already
// there is an update, kept aside until it is confirmed with its
// differences (the plan shown). An id of the catalog is fine: the indexer
// says where its definition comes from.
func (a *Admin) Upload(ctx context.Context, data []byte) (Uploaded, error) {
	if len(data) > MaxLocalSize {
		return Uploaded{}, ErrTooLarge
	}
	def, err := cardigann.Parse(data)
	if err != nil {
		return Uploaded{}, fmt.Errorf("il file non si legge: %w", err)
	}
	p, err := a.localPath(def.ID)
	if err != nil {
		return Uploaded{}, err
	}
	res := Uploaded{ID: def.ID}
	old, err := os.ReadFile(p)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := writeLocal(a.localDir(), p, data); err != nil {
			return res, err
		}
		res.Saved = true
		return res, nil
	case err != nil:
		return res, err
	case bytes.Equal(old, data):
		res.Saved, res.Same = true, true
		return res, nil
	}
	u, err := a.uploadUpdate(ctx, def.ID, old, data)
	if err != nil {
		return res, err
	}
	a.pendingMu.Lock()
	if a.pending == nil {
		a.pending = map[string][]byte{}
	}
	a.pending[def.ID] = data
	a.pendingMu.Unlock()
	res.Pending = &u
	return res, nil
}

// uploadUpdate is the update of the own definition id to data: from the
// definition of the indexer that uses it, the one confirmed, when there is
// one, or else from old, the file on the disk. A file changed on the disk and
// not confirmed is no definition anybody agreed to: what it says of the hosts
// that get the credentials counts for nothing.
func (a *Admin) uploadUpdate(ctx context.Context, id string, old, data []byte) (Update, error) {
	disk := catalog.BlobSHA(old)
	ix := store.Indexer{DefID: id, DefSHA: disk, DefYAML: old}
	rows, err := a.store().Indexers(ctx)
	if err != nil {
		return Update{}, err
	}
	if i := slices.IndexFunc(rows, func(r store.Indexer) bool { return r.Origin == "local" && r.DefID == id }); i >= 0 {
		ix = rows[i]
	}
	u := compare(UpdateUpload, ix, data, catalog.BlobSHA(data))
	if ix.DefSHA != disk {
		u.From += "+" + disk
	}
	return u, nil
}

// PendingUpload is the update of an upload of id waiting for a
// confirmation (ErrUpdateChanged when there is none).
func (a *Admin) PendingUpload(ctx context.Context, id string) (Update, error) {
	a.pendingMu.Lock()
	data, ok := a.pending[id]
	a.pendingMu.Unlock()
	if !ok {
		return Update{}, ErrUpdateChanged
	}
	old, err := a.LocalDefinition(id)
	if err != nil {
		return Update{}, err
	}
	return a.uploadUpdate(ctx, id, old, data)
}

// ConfirmUpload writes the upload of id waiting, when it still starts from
// fromSHA (Update.From) and is toSHA (the plan shown); the indexer that
// uses it takes it at once. A definition the engine does not support does
// not replace the one of an indexer.
func (a *Admin) ConfirmUpload(ctx context.Context, id, fromSHA, toSHA string) error {
	u, err := a.PendingUpload(ctx, id)
	if err != nil {
		return err
	}
	if u.From != fromSHA || u.NewSHA != toSHA {
		return ErrUpdateChanged
	}
	inUse := u.Indexer.ID != 0
	if inUse && u.Unsupported != "" {
		return fmt.Errorf("la nuova definizione non si può usare (%s): l'indexer tiene quella che ha", u.Unsupported)
	}
	p, err := a.localPath(id)
	if err != nil {
		return err
	}
	if inUse {
		row, err := a.store().FindIndexer(ctx, fmt.Sprint(u.Indexer.ID))
		if err != nil {
			return err
		}
		if err := a.store().ReplaceIndexerDefinition(ctx, row.ID, row.DefSHA, toSHA, u.NewYAML, u.NewName, u.NewBaseURL); err != nil {
			if errors.Is(err, store.ErrDefinitionChanged) {
				return ErrUpdateChanged
			}
			return err
		}
		if u.DomainChanged() {
			if err := a.forgetSession(ctx, row.ID); err != nil {
				a.Set.opts.Log.Warn("session of the old domain not forgotten", "indexer", row.Name, "err", err)
			}
		}
	}
	if err := writeLocal(a.localDir(), p, u.NewYAML); err != nil {
		return err
	}
	a.pendingMu.Lock()
	delete(a.pending, id)
	a.pendingMu.Unlock()
	a.Set.opts.Log.Info("own definition updated", "def", id, "from", fromSHA, "to", toSHA, "indexer", u.Indexer.Name)
	return nil
}

// DeleteLocal removes an own definition no indexer uses.
func (a *Admin) DeleteLocal(ctx context.Context, id string) error {
	p, err := a.localPath(id)
	if err != nil {
		return err
	}
	rows, err := a.store().Indexers(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(rows, func(ix store.Indexer) bool { return ix.Origin == "local" && ix.DefID == id }) {
		return ErrLocalInUse
	}
	if err := os.Remove(p); err != nil {
		return fmt.Errorf("delete own definition %s: %w", id, err)
	}
	a.pendingMu.Lock()
	delete(a.pending, id)
	a.pendingMu.Unlock()
	return nil
}

// localUpdate is the update of an indexer of an own definition whose file
// is not the one confirmed (changed or removed from outside): the indexer
// stays stopped until it is confirmed. ok false when the file is the one.
func (a *Admin) localUpdate(ix store.Indexer) (Update, bool) {
	data, err := a.LocalDefinition(ix.DefID)
	if err != nil {
		u := compare(UpdateDisk, ix, nil, "")
		u.Unsupported = "file tolto dalla cartella delle definizioni tue"
		return u, true
	}
	sha := catalog.BlobSHA(data)
	if sha == ix.DefSHA {
		return Update{}, false
	}
	return compare(UpdateDisk, ix, data, sha), true
}

// writeLocal writes an own definition through a temporary file.
func writeLocal(dir, p string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("own definitions folder: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".nuova-")
	if err != nil {
		return fmt.Errorf("write own definition: %w", err)
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("write own definition: %w", errors.Join(werr, cerr))
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("write own definition: %w", err)
	}
	return nil
}

// LocalChanged reports why an indexer of an own definition is stopped:
// its file is not the one confirmed. "" when it is (or for the catalog).
func LocalChanged(localDir string, ix store.Indexer) string {
	if ix.Origin != "local" || localDir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(localDir, ix.DefID+".yml"))
	switch {
	case err != nil:
		return "file della definizione tua non trovato: guarda la pagina Indexers"
	case catalog.BlobSHA(data) != ix.DefSHA:
		return "file della definizione tua cambiato sul disco: conferma le differenze nella pagina Indexers"
	}
	return ""
}
