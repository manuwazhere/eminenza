package view

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// R21d: the plan of a delete of a show is by season. «Verrà rimosso» keeps
// plain the line of the database and the litter; the files and the torrents
// go in a group per season, in the order of the seasons, with a summary and
// the folder once above the names of its files (a folder per line when they
// are in more than one). «Resta» the same; the folders left and the
// sections of the warnings stay plain. Every file is there whole: the
// folder and the name make its path. A movie is as before.
func TestDeletePlanOfAShowBySeason(t *testing.T) {
	t.Parallel()
	s1, s2 := "/tv/Serie (1998)/Season 01", "/tv/Serie (1998)/Season 02"
	plan := requests.DeletePlan{
		Request: store.Request{ID: 72, Kind: "tv", Title: "Serie", Year: 1998},
		Mode:    requests.DeleteAll,
		Library: []requests.LibraryPlan{
			{Season: 2, Path: s2 + "/Serie (1998) - S02E01.mkv", Remove: true},
			{Season: 1, Path: s1 + "/Serie (1998) - S01E01.mkv", Remove: true},
			{Season: 1, Path: s1 + "/Serie (1998) - S01E02.mkv", Remove: true},
			{Season: 2, Path: "/tv/Serie (1998)/Extra/Serie - S02 dietro le quinte.mkv", Remove: true},
			{Season: 2, Path: s2 + "/Serie (1998) - S02E02.mkv", Note: "tenuto: non è dentro TV_DIR (/tv)"},
		},
		Junk: []string{s1 + "/.DS_Store"},
		Torrents: []requests.TorrentPlan{
			{Season: 1, Name: "Serie.S01", ContentPath: "/downloads/Serie.S01", Remove: true, DeleteFiles: true},
			{Season: 2, Name: "Serie.S02", Remove: true, Note: "i file restano: li usa un altro torrent"},
			{Season: 2, Title: "Serie.S02.vecchio", Note: "non è dell'app"},
			{Season: 2, Title: "Serie.S02.sparito", Gone: true, Note: "non è più fra i download"},
		},
		Leftovers: []library.Leftover{{Dir: s1, Names: []string{"nota.txt"}}},
	}
	pt := DeletePlanText(plan)
	sec := func(title string) Section {
		t.Helper()
		for _, s := range pt.Sections {
			if s.Title == title {
				return s
			}
		}
		t.Fatalf("no section %q in %+v", title, pt.Sections)
		return Section{}
	}

	rm := sec("Verrà rimosso:")
	if want := []string{"la richiesta dal database (stati, release trovate e scartate, invii, eventi)", "verranno rimossi anche: " + s1 + "/.DS_Store"}; !slices.Equal(rm.Lines, want) {
		t.Errorf("plain lines = %q, want %q", rm.Lines, want)
	}
	if len(rm.Groups) != 2 {
		t.Fatalf("groups = %+v, want the seasons 1 and 2", rm.Groups)
	}
	g1, g2 := rm.Groups[0], rm.Groups[1]
	if g1.Summary != "Stagione 1: 2 file dalla libreria, 1 torrent con i file" || g2.Summary != "Stagione 2: 2 file dalla libreria, 1 torrent senza i file" {
		t.Errorf("summaries = %q, %q", g1.Summary, g2.Summary)
	}
	if len(g1.Dirs) != 1 || g1.Dirs[0].Head != "dalla libreria, in "+s1+":" || !slices.Equal(g1.Dirs[0].Names, []string{"Serie (1998) - S01E01.mkv", "Serie (1998) - S01E02.mkv"}) {
		t.Errorf("folder of the season 1 = %+v", g1.Dirs)
	}
	if len(g2.Dirs) != 2 || g2.Dirs[0].Dir != s2 || g2.Dirs[1].Dir != "/tv/Serie (1998)/Extra" {
		t.Errorf("folders of the season 2 = %+v, want one line per folder", g2.Dirs)
	}
	if want := []string{`il torrent "Serie.S01", con i file in /downloads/Serie.S01`}; !slices.Equal(g1.Lines, want) {
		t.Errorf("lines of the season 1 = %q", g1.Lines)
	}
	// Every file of the plan whole: its folder and its name.
	var paths []string
	for _, s := range pt.Sections {
		for _, g := range s.Groups {
			for _, d := range g.Dirs {
				for _, n := range d.Names {
					paths = append(paths, path.Join(d.Dir, strings.SplitN(n, ": ", 2)[0]))
				}
			}
		}
	}
	for _, lp := range plan.Library {
		if !slices.Contains(paths, lp.Path) {
			t.Errorf("%s is not in the plan whole (%q)", lp.Path, paths)
		}
	}

	kept := sec("Resta:")
	if want := []string{fmt.Sprintf("la cartella %s non verrà toccata, restano in cartella: nota.txt", s1)}; !slices.Equal(kept.Lines, want) {
		t.Errorf("plain lines that stay = %q", kept.Lines)
	}
	if len(kept.Groups) != 1 || kept.Groups[0].Summary != "Stagione 2: 1 file in libreria, 1 torrent" ||
		kept.Groups[0].Dirs[0].Head != "in libreria, in "+s2+":" || kept.Groups[0].Dirs[0].Names[0] != "Serie (1998) - S02E02.mkv: tenuto: non è dentro TV_DIR (/tv)" ||
		!slices.Equal(kept.Groups[0].Lines, []string{"Serie.S02.vecchio: non è dell'app"}) {
		t.Errorf("groups that stay = %+v", kept.Groups)
	}
	if gone := sec("Già rimosso in precedenza:"); len(gone.Groups) != 0 || !slices.Equal(gone.Lines, []string{"Serie.S02.sparito: non è più fra i download"}) {
		t.Errorf("«Già rimosso» = %+v, a warning stays plain", gone)
	}

	// A movie: no group, the lines of before.
	plan.Request.Kind = "movie"
	for _, s := range DeletePlanText(plan).Sections {
		if len(s.Groups) > 0 {
			t.Errorf("a movie with groups in %q", s.Title)
		}
		if s.Title == "Verrà rimosso:" && !slices.Contains(s.Lines, "dalla libreria: "+s1+"/Serie (1998) - S01E01.mkv") {
			t.Errorf("a movie without its plain lines: %q", s.Lines)
		}
	}
}

// R21d: «Usa questa» and a replacement fold «Sostituisce» by season from 7
// downloads or from two seasons, and the files to import by folder from 7;
// fewer stay plain.
func TestAdoptPlanFoldsWhatIsLong(t *testing.T) {
	t.Parallel()
	base := requests.AdoptPlan{Request: store.Request{ID: 72, Kind: "tv", Title: "Serie"}, Name: "Serie.S01", InfoHash: "abc", InQBT: true, Target: &requests.AdoptTarget{Season: 1}, Title: "Serie.S01", Quality: "1080p"}
	section := func(pt PlanText, prefix string) Section {
		for _, s := range pt.Sections {
			if strings.HasPrefix(s.Title, prefix) {
				return s
			}
		}
		return Section{}
	}
	few := base
	for e := 1; e <= 3; e++ {
		few.Replaces = append(few.Replaces, requests.ReplacePlan{Grab: store.Grab{Season: 1, Episode: e, Title: fmt.Sprintf("Serie.S01E%02d", e), State: store.GrabImported}, Note: "tolto"})
		few.Imports = append(few.Imports, fmt.Sprintf("/tv/Serie/Season 01/Serie - S01E%02d.mkv", e))
	}
	pt := AdoptPlanText(few)
	if rep := section(pt, "Sostituisce"); len(rep.Lines) != 3 || len(rep.Groups) != 0 {
		t.Errorf("three downloads of one season: %+v, want plain", rep)
	}
	if imp := section(pt, "A download finito"); len(imp.Lines) != 3 || len(imp.Groups) != 0 {
		t.Errorf("three files: %+v, want plain", imp)
	}

	many := base
	for e := 1; e <= 8; e++ {
		many.Replaces = append(many.Replaces, requests.ReplacePlan{Grab: store.Grab{Season: 1, Episode: e, Title: fmt.Sprintf("Serie.S01E%02d", e), State: store.GrabImported}, Note: "tolto"})
		many.Imports = append(many.Imports, fmt.Sprintf("/tv/Serie/Season 01/Serie - S01E%02d.mkv", e))
	}
	pt = AdoptPlanText(many)
	if rep := section(pt, "Sostituisce"); len(rep.Lines) != 0 || len(rep.Groups) != 1 || rep.Groups[0].Summary != "Stagione 1: 8 download" || len(rep.Groups[0].Lines) != 8 {
		t.Errorf("eight downloads: %+v", rep)
	}
	if imp := section(pt, "A download finito"); len(imp.Lines) != 0 || len(imp.Groups) != 1 || imp.Groups[0].Summary != "8 file in /tv/Serie/Season 01" || len(imp.Groups[0].Dirs[0].Names) != 8 {
		t.Errorf("eight files: %+v", imp)
	}

	two := base
	two.Replaces = []requests.ReplacePlan{{Grab: store.Grab{Season: 1, Title: "A"}}, {Grab: store.Grab{Season: 2, Title: "B"}}}
	if rep := section(AdoptPlanText(two), "Sostituisce"); len(rep.Groups) != 2 || rep.Groups[0].Summary != "Stagione 1: 1 download" {
		t.Errorf("two seasons: %+v", rep)
	}
}
