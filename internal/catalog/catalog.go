// Package catalog downloads the catalog of indexer definitions (the one of
// Prowlarr, schema v11) into the data folder and tells, for each definition,
// whether the engine of internal/cardigann can use it.
//
// The source serves the list at {url}/{schema} (a JSON array: id, file, name,
// type, language, links, sha...) and every definition in {url}/{schema}/package.zip.
// The sha of each entry is the git blob hash of its file: a file whose hash is
// not the one of the list is not written, and the reason is kept. Nothing of
// the catalog is in the binary or in the repository.
package catalog

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Schema is the version of the definitions used.
const Schema = 11

// DefaultURL is the source of the catalog (INDEXER_CATALOG_URL).
const DefaultURL = "https://indexers.prowlarr.com/master"

// DefaultTimeout bounds a whole download of the catalog.
const DefaultTimeout = 2 * time.Minute

const (
	maxList    = 16 << 20 // the list (1.3 MiB today)
	maxPackage = 64 << 20 // the package (1.2 MiB today)
	maxFiles   = 64 << 20 // the definitions of the package, opened
	maxEntries = 10_000   // the definitions of the list, and the files of the package (588 today)
	maxFile    = 1 << 20  // one definition (the largest is a few tens of KiB)

	// Dir is the folder of the catalogs inside the data folder.
	Dir      = "catalogo"
	listName = "elenco.json"
	badName  = "scartati.json"
)

// Entry is one definition of the list.
type Entry struct {
	ID          string          `json:"id"`
	File        string          `json:"file"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Type        string          `json:"type"` // public, semi-private, private
	Language    string          `json:"language"`
	Protocol    string          `json:"protocol"`
	Links       []string        `json:"links"`
	SHA         string          `json:"sha"`
	Login       json.RawMessage `json:"login"`
}

// fileName is the name of the definition file of e, "" when the list names
// it with characters a file name of ours does not take.
func (e Entry) fileName() string {
	name := e.File
	if name == "" {
		name = e.ID
	}
	if !safeName.MatchString(name) {
		return ""
	}
	return name + ".yml"
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// BlobSHA is the git blob hash of data: the sha of the list.
func BlobSHA(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// Folder is where the catalog of the schema lives in the data folder.
func Folder(dataDir string) string {
	return filepath.Join(dataDir, Dir, fmt.Sprintf("v%d", Schema))
}

// FetchOptions configure a download.
type FetchOptions struct {
	URL     string        // DefaultURL when empty
	Timeout time.Duration // DefaultTimeout when 0
	Client  *http.Client  // nil is a plain client; its redirects are limited to the host of URL either way
}

// FetchResult tells how a download went.
type FetchResult struct {
	Entries  int               // definitions in the list
	Written  int               // definitions written, with the sha of the list
	Rejected map[string]string // id -> why its file was not written
}

// Fetch downloads the list and the package and replaces the catalog in the
// data folder. It writes into a new folder next to it and renames it only
// when everything is in place: a failed download leaves the catalog as it was.
func Fetch(ctx context.Context, opts FetchOptions, dataDir string) (FetchResult, error) {
	src := strings.TrimRight(opts.URL, "/")
	if src == "" {
		src = DefaultURL
	}
	base, err := url.Parse(src)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return FetchResult{}, fmt.Errorf("catalog address %q not http or https", src)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	hc := &http.Client{}
	if opts.Client != nil {
		c := *opts.Client
		hc = &c
	}
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.URL.Host != base.Host || (base.Scheme == "https" && req.URL.Scheme != "https") {
			return fmt.Errorf("redirect to %s refused: only %s", req.URL.Host, base.Host)
		}
		return nil
	}
	prefix := fmt.Sprintf("%s/%d", src, Schema)
	listData, err := get(ctx, hc, prefix, maxList)
	if err != nil {
		return FetchResult{}, fmt.Errorf("catalog list: %w", err)
	}
	var entries []Entry
	if err := json.Unmarshal(listData, &entries); err != nil {
		return FetchResult{}, fmt.Errorf("catalog list: %w", err)
	}
	if len(entries) == 0 {
		return FetchResult{}, errors.New("catalog list: empty")
	}
	if len(entries) > maxEntries {
		return FetchResult{}, fmt.Errorf("catalog list: %d definitions, more than %d", len(entries), maxEntries)
	}
	pkg, err := get(ctx, hc, prefix+"/package.zip", maxPackage)
	if err != nil {
		return FetchResult{}, fmt.Errorf("catalog package: %w", err)
	}
	files, err := unzip(pkg, entries)
	if err != nil {
		return FetchResult{}, fmt.Errorf("catalog package: %w", err)
	}
	return install(dataDir, listData, entries, files)
}

// get reads an address, at most limit bytes.
func get(ctx context.Context, hc *http.Client, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d", req.URL.Host, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("answer larger than %d bytes", limit)
	}
	return b, nil
}

// unzip reads the files of the package the list names, one at a time and
// each once, at most maxFiles bytes in all; the others are not opened.
func unzip(pkg []byte, entries []Entry) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(pkg), int64(len(pkg)))
	if err != nil {
		return nil, err
	}
	if len(zr.File) > maxEntries {
		return nil, fmt.Errorf("%d files, more than %d", len(zr.File), maxEntries)
	}
	wanted := map[string]bool{}
	for _, e := range entries {
		wanted[e.fileName()] = true
	}
	out := map[string][]byte{}
	left := maxFiles
	for _, f := range zr.File {
		name := f.Name
		if !strings.HasSuffix(name, ".yml") || !wanted[name] || f.FileInfo().IsDir() {
			continue
		}
		wanted[name] = false
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		b, err := io.ReadAll(io.LimitReader(rc, maxFile+1))
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if len(b) > maxFile {
			return nil, fmt.Errorf("%s: larger than %d bytes", name, maxFile)
		}
		if left -= len(b); left < 0 {
			return nil, fmt.Errorf("files larger than %d bytes in all", maxFiles)
		}
		out[name] = b
	}
	return out, nil
}

// install writes the verified files into a new folder and puts it in place
// of the old catalog.
func install(dataDir string, listData []byte, entries []Entry, files map[string][]byte) (FetchResult, error) {
	res := FetchResult{Entries: len(entries), Rejected: map[string]string{}}
	parent := filepath.Join(dataDir, Dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return res, fmt.Errorf("catalog folder: %w", err)
	}
	tmp, err := os.MkdirTemp(parent, fmt.Sprintf(".v%d-new-", Schema))
	if err != nil {
		return res, fmt.Errorf("catalog folder: %w", err)
	}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(tmp)
		}
	}()
	for _, e := range entries {
		name := e.fileName()
		switch data, ok := files[name]; {
		case name == "":
			res.Rejected[e.ID] = "nome del file non valido nell'elenco"
		case !ok:
			res.Rejected[e.ID] = "file assente nel pacchetto"
		case BlobSHA(data) != strings.ToLower(e.SHA):
			res.Rejected[e.ID] = "sha diverso da quello dell'elenco"
		default:
			if err := os.WriteFile(filepath.Join(tmp, name), data, 0o600); err != nil {
				return res, fmt.Errorf("write %s: %w", name, err)
			}
			res.Written++
		}
	}
	bad, err := json.MarshalIndent(res.Rejected, "", " ")
	if err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(tmp, badName), bad, 0o600); err != nil {
		return res, fmt.Errorf("write %s: %w", badName, err)
	}
	// The list last: a folder with it is complete.
	if err := os.WriteFile(filepath.Join(tmp, listName), listData, 0o600); err != nil {
		return res, fmt.Errorf("write %s: %w", listName, err)
	}
	final := Folder(dataDir)
	old := ""
	if _, err := os.Stat(final); err == nil {
		old = tmp + "-old"
		if err := os.Rename(final, old); err != nil {
			return res, fmt.Errorf("replace catalog: %w", err)
		}
	}
	if err := os.Rename(tmp, final); err != nil {
		if old != "" {
			os.Rename(old, final)
		}
		return res, fmt.Errorf("replace catalog: %w", err)
	}
	done = true
	if old != "" {
		if err := os.RemoveAll(old); err != nil {
			return res, fmt.Errorf("remove old catalog: %w", err)
		}
	}
	return res, nil
}

// Exists reports whether a catalog was downloaded into the data folder.
func Exists(dataDir string) bool {
	_, err := os.Stat(filepath.Join(Folder(dataDir), listName))
	return err == nil
}

// ErrNoCatalog is a data folder with no catalog downloaded.
var ErrNoCatalog = errors.New("catalogo non scaricato")

// Item is a definition of the catalog with what the engine can do with it.
type Item struct {
	Entry
	Verdict
	// Unusable, when set, is why the file cannot be used at all (not
	// written at the download, missing, or changed since): then Verdict
	// is not set.
	Unusable string
}

// Usable reports whether the definition can be added: its file is there
// with the sha of the list and the engine supports it.
func (it Item) Usable() bool { return it.Unusable == "" && it.Supported() }

// Load reads the catalog of the data folder and classifies each definition.
// Every file is hashed again: one changed on the disk is not used.
func Load(dataDir string) ([]Item, error) {
	dir := Folder(dataDir)
	listData, err := os.ReadFile(filepath.Join(dir, listName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoCatalog
	}
	if err != nil {
		return nil, fmt.Errorf("read catalog: %w", err)
	}
	var entries []Entry
	if err := json.Unmarshal(listData, &entries); err != nil {
		return nil, fmt.Errorf("read catalog: %w", err)
	}
	rejected := map[string]string{}
	if b, err := os.ReadFile(filepath.Join(dir, badName)); err == nil {
		if err := json.Unmarshal(b, &rejected); err != nil {
			return nil, fmt.Errorf("read catalog: %s: %w", badName, err)
		}
	}
	items := make([]Item, 0, len(entries))
	for _, e := range entries {
		it := Item{Entry: e}
		if why := rejected[e.ID]; why != "" {
			it.Unusable = why
		} else if data, err := readVerified(dir, e); err != nil {
			it.Unusable = err.Error()
		} else {
			it.Verdict = Classify(data)
		}
		items = append(items, it)
	}
	slices.SortStableFunc(items, func(a, b Item) int { return strings.Compare(a.ID, b.ID) })
	return items, nil
}

// Definition gives the file of a definition of the catalog, by id, with its
// entry: only when its hash is the one of the list.
func Definition(dataDir, id string) ([]byte, Entry, error) {
	dir := Folder(dataDir)
	listData, err := os.ReadFile(filepath.Join(dir, listName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, Entry{}, ErrNoCatalog
	}
	if err != nil {
		return nil, Entry{}, fmt.Errorf("read catalog: %w", err)
	}
	var entries []Entry
	if err := json.Unmarshal(listData, &entries); err != nil {
		return nil, Entry{}, fmt.Errorf("read catalog: %w", err)
	}
	for _, e := range entries {
		if e.ID == id {
			data, err := readVerified(dir, e)
			if err != nil {
				return nil, e, fmt.Errorf("definizione %s: %w", id, err)
			}
			return data, e, nil
		}
	}
	return nil, Entry{}, fmt.Errorf("definizione %s non presente nel catalogo", id)
}

func readVerified(dir string, e Entry) ([]byte, error) {
	name := e.fileName()
	if name == "" {
		return nil, errors.New("nome del file non valido nell'elenco")
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("file assente")
	}
	if err != nil {
		return nil, err
	}
	if BlobSHA(data) != strings.ToLower(e.SHA) {
		return nil, errors.New("file cambiato sul disco (sha diverso da quello dell'elenco)")
	}
	return data, nil
}
