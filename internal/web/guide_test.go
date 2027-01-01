package web

import (
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestTheGuideNamesWhatThePagesSay: every name between «» in docs/guida.md is
// written somewhere in the program, so that a button renamed here is renamed
// there too. It looks in the sources and not in a rendered page: it proves the
// words exist, not where they are.
func TestTheGuideNamesWhatThePagesSay(t *testing.T) {
	guide, err := os.ReadFile("../../docs/guida.md")
	if err != nil {
		t.Fatal(err)
	}
	// Words of the guide itself, and a name a page puts together (regionWords).
	own := map[string]bool{"virgolette": true, "di base": true, "sei un essere umano?": true, "In streaming in Italia": true}
	tags := regexp.MustCompile(`<[^>]*>`)
	quoted := regexp.MustCompile("\"(?:[^\"\\\\\n]|\\\\.)*\"")
	var all strings.Builder
	err = filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") {
			return err
		}
		ext := filepath.Ext(path)
		if ext != ".go" && ext != ".html" && ext != ".js" {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if ext == ".html" {
			all.WriteString(html.UnescapeString(tags.ReplaceAllString(string(b), "\n") + "\n" + string(b)))
			all.WriteByte('\n')
			return nil
		}
		for _, q := range quoted.FindAllString(string(b), -1) { // the texts, not the comments
			if s, err := strconv.Unquote(q); err == nil {
				q = s
			}
			all.WriteString(q + "\n")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	said, n := all.String(), 0
	for _, m := range regexp.MustCompile(`«([^«»]+)»`).FindAllStringSubmatch(string(guide), -1) {
		n++
		if !own[m[1]] && !strings.Contains(said, m[1]) {
			t.Errorf("the guide says «%s», no page does", m[1])
		}
	}
	if n < 100 {
		t.Errorf("only %d names found in the guide", n)
	}
}
