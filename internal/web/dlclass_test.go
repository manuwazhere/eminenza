package web

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The class dl is the box of the Download section: its rules (the room for
// the status bar below, 80 px on a phone) are general, so a template
// outside the section that used it took them too (the line of the
// downloads of a request, until it became dlline). Only the pages of the
// section use it; the panel of a request and the cards of the grid have
// their line dlline.
func TestOnlyTheDownloadSectionUsesTheClassDl(t *testing.T) {
	class := regexp.MustCompile(`class="([^"]*)"`)
	section := []string{"templates/downloads.html", "templates/dldetail.html"}
	var users []string
	err := fs.WalkDir(assets, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(assets, path)
		if err != nil {
			return err
		}
		for _, m := range class.FindAllStringSubmatch(string(b), -1) {
			if slices.Contains(strings.Fields(m[1]), "dl") {
				users = append(users, path)
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range users {
		if !slices.Contains(section, p) {
			t.Errorf("%s uses the class dl of the Download section", p)
		}
	}
	if len(users) == 0 {
		t.Error("no template uses the class dl: the test looks in the wrong place")
	}

	e := newEnv(t)
	e.addShow()
	mustContain(t, e.get("/richieste"), `title="Ricerca sospesa">Ricerca sospesa</span>`)
}
