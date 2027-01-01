package download

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const qbtPath = "github.com/manuwazhere/eminenza/internal/qbt"

// The application reaches qBittorrent only through the Downloader
// interface: internal/qbt (or a package under it) is imported by
// internal/app (which builds the downloader), by internal/qbt itself and by
// tests (fake qBittorrent servers), never by other code. Only .git, vendor
// and testdata at the module root are skipped: a folder with any of those
// names deeper down, or named data or starting with a dot, is checked.
func TestOnlyAppImportsQBT(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root not found at %s: %v", root, err)
	}
	app := filepath.Join(root, "internal", "app")
	qbtDir := filepath.Join(root, "internal", "qbt")
	allowed := func(dir string) bool {
		return dir == app || dir == qbtDir || strings.HasPrefix(dir, qbtDir+string(filepath.Separator))
	}
	skipped := map[string]bool{
		filepath.Join(root, ".git"):     true,
		filepath.Join(root, "vendor"):   true,
		filepath.Join(root, "testdata"): true,
	}
	fset := token.NewFileSet()
	checked := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipped[path] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || allowed(filepath.Dir(path)) {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		checked++
		for _, imp := range f.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p == qbtPath || strings.HasPrefix(p, qbtPath+"/") {
				rel, _ := filepath.Rel(root, path)
				t.Errorf("%s imports internal/qbt: use download.Downloader (only internal/app builds the qBittorrent one)", rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 50 {
		t.Fatalf("only %d files checked: the walk is not looking at the module", checked)
	}
}
