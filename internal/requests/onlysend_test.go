package requests

import (
	"bytes"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The places that may give a torrent to a downloader, or start one again. A new
// road goes through handOver, which asks who chose (message 684): a line is
// added here only for a torrent that no title has, asked for by the person.
var sendPlaces = map[string]string{
	"internal/requests handOver Add":           "the one place of the titles",
	"internal/requests resumeRevived Resume":   "after adopt, which asks mayChoose (TestByHandReviveInPlaceIsOfThePerson)",
	"internal/requests refillFetch Redownload": "the torrent of before, for the missing files the person confirmed: no release is chosen",
	"internal/requests refillFetch Resume":     "the same, paused when its files were lost",
	"internal/requests Redownload Redownload":  "the button of the page Download, after the judgement of the files changed in the library: the same torrent, asked by the person",
	"internal/web browseDownload AddManual":    "«Scarica» of the person, of no title",
	"internal/web downloadAdd AddManual":       "«Aggiungi torrent» of the person, of no title",
	"internal/web downloadAction Resume":       "a button of the page Download",
	"internal/web downloadAction Redownload":   "a button of the page Download",
	"internal/embedded Add add":                "the engine itself",
	"internal/embedded AddManual add":          "the engine itself",
	"internal/download/downloadtest Run Add":   "the tests of a downloader",
}

// The functions that may say ByPerson, each answering a person.
var personPlaces = map[string]string{
	"internal/requests -":           "the constant",
	"internal/requests mayChoose":   "it asks",
	"internal/requests adopt":       "a title made by the plan the person confirms",
	"cmd/eminenza requestAdopt":     "`request adopt`",
	"internal/web browseUse":        "«Cerca torrent», for a title",
	"internal/web chooseRelease":    "«Usa questa»",
	"internal/web failedConfirm":    "«Risolvi…»",
	"internal/web planTitleTorrent": "«Collega» of a title not asked for yet",
	"internal/web planTorrent":      "«Collega»",
	"internal/web seriesPlan":       "«Prendi la serie completa»",
}

// TestOnePlaceSendsTorrents reads, with their types, all the sources of
// internal and cmd: every use, called or not and through whatever interface, of
// a method that takes download.AddOptions or that starts a torrent again, and
// every value ByPerson.
func TestOnePlaceSendsTorrents(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	const mod = "github.com/manuwazhere/eminenza/"
	cmd := exec.Command("go", "list", "-export", "-deps", "-f", "{{.ImportPath}}\t{{.Export}}\t{{.Dir}}\t{{range .GoFiles}}{{.}} {{end}}", "./internal/...", "./cmd/...")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, stderr.String())
	}
	export, sources := map[string]string{}, map[string][]string{}
	for line := range strings.Lines(string(out)) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		export[f[0]] = f[1]
		if strings.HasPrefix(f[0], mod) && !strings.Contains(f[0], "third_party") {
			for name := range strings.FieldsSeq(f[3]) {
				sources[f[0]] = append(sources[f[0]], filepath.Join(f[2], name))
			}
		}
	}
	got, persons := map[string]bool{}, map[string]bool{}
	for path, files := range sources {
		fset := token.NewFileSet()
		imp := importer.ForCompiler(fset, "gc", func(p string) (io.ReadCloser, error) { return os.Open(export[p]) })
		var parsed []*ast.File
		for _, name := range files {
			f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			parsed = append(parsed, f)
		}
		info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}}
		if _, err := (&types.Config{Importer: imp}).Check(path, fset, parsed, info); err != nil {
			t.Fatal(err)
		}
		short := strings.TrimPrefix(path, mod)
		for _, f := range parsed {
			for _, d := range f.Decls {
				where := "-"
				if fd, ok := d.(*ast.FuncDecl); ok {
					where = fd.Name.Name
				}
				ast.Inspect(d, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok {
						if fn, ok := info.Uses[id].(*types.Func); ok && sendsTorrent(fn) {
							got[short+" "+where+" "+fn.Name()] = true
						}
					}
					if e, ok := n.(ast.Expr); ok {
						tv := info.Types[e]
						if named, ok := tv.Type.(*types.Named); ok && tv.Value != nil && named.Obj().Name() == "Chooser" && constant.Compare(tv.Value, token.EQL, constant.MakeInt64(int64(ByPerson))) {
							persons[short+" "+where] = true
						}
					}
					if makesChooser(info, n) {
						t.Errorf("%s: a Chooser made by a conversion or by arithmetic: say ByPerson or ByProgram", fset.Position(n.Pos()))
					}
					return true
				})
			}
		}
	}
	for _, where := range slices.Sorted(maps.Keys(got)) {
		if _, ok := sendPlaces[where]; !ok {
			t.Errorf("%s: it sends a torrent, or starts one again, outside the known places: a choice of the program must go through handOver", where)
		}
	}
	for where := range sendPlaces {
		if !got[where] {
			t.Errorf("%s: not there any more", where)
		}
	}
	for _, where := range slices.Sorted(maps.Keys(persons)) {
		if _, ok := personPlaces[where]; !ok {
			t.Errorf("%s: it says ByPerson outside the known places: only a page or a command of the person says it", where)
		}
	}
	for where := range personPlaces {
		if !persons[where] {
			t.Errorf("%s: it does not say ByPerson any more", where)
		}
	}
}

// makesChooser reports whether n makes a Chooser out of a value that is not one
// of its constants: a conversion, an increment or an operation.
func makesChooser(info *types.Info, n ast.Node) bool {
	chooser := func(e ast.Expr) bool {
		named, ok := info.TypeOf(e).(*types.Named)
		return ok && named.Obj().Name() == "Chooser"
	}
	switch n := n.(type) {
	case *ast.CallExpr:
		return info.Types[n.Fun].IsType() && chooser(n.Fun)
	case *ast.IncDecStmt:
		return chooser(n.X)
	case *ast.AssignStmt:
		return n.Tok != token.ASSIGN && n.Tok != token.DEFINE && chooser(n.Lhs[0])
	case *ast.BinaryExpr:
		return chooser(n)
	case *ast.UnaryExpr:
		return n.Op != token.AND && chooser(n)
	}
	return false
}

// TestMakesChooser: what the test above would not see as the value ByPerson.
func TestMakesChooser(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]bool{
		"by := ByProgram; _ = by":         false,
		"by := ByPerson; _ = by == other": false,
		"n := 1; _ = Chooser(n)":          true,
		"_ = Chooser(1)":                  true,
		"by := other; by++":               true,
		"by := other; by += 1":            true,
		"by := other; _ = by + 1":         true,
		"by := other; _ = ^by":            true,
	} {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "x.go", "package x\ntype Chooser int\nconst (ByProgram Chooser = iota; ByPerson)\nvar other Chooser\nfunc f() {"+body+"}", 0)
		if err != nil {
			t.Fatal(err)
		}
		info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}}
		if _, err := (&types.Config{}).Check("x", fset, []*ast.File{f}, info); err != nil {
			t.Fatal(err)
		}
		got := false
		ast.Inspect(f, func(n ast.Node) bool { got = got || n != nil && makesChooser(info, n); return true })
		if got != want {
			t.Errorf("%s: %v, want %v", body, got, want)
		}
	}
}

// sendsTorrent reports whether fn gives torrents to a downloader, or starts one.
func sendsTorrent(fn *types.Func) bool {
	sig := fn.Signature()
	if sig.Recv() == nil {
		return false
	}
	switch fn.Name() {
	case "Resume", "Redownload":
		return sig.Params().Len() == 2 && sig.Params().At(1).Type().String() == "string"
	case "handOver":
		return false
	}
	for v := range sig.Params().Variables() {
		if strings.HasSuffix(v.Type().String(), "internal/download.AddOptions") {
			return true
		}
	}
	return false
}
