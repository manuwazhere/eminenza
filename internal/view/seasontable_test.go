package view

import (
	"fmt"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

func episodes(season, n int) []store.Episode {
	out := make([]store.Episode, n)
	for i := range out {
		out[i] = store.Episode{Season: season, Episode: i + 1}
	}
	return out
}

// imported is an import of one file of the season with its name in the
// library, as the import writes it.
func imported(season int, eps string, first int) store.Import {
	return store.Import{Season: season, Episode: first, Dest: fmt.Sprintf("/series/Show/Season %02d/Show - S%02d%s.mkv", season, season, eps)}
}

func importedEach(season, from, to int) []store.Import {
	var out []store.Import
	for e := from; e <= to; e++ {
		out = append(out, imported(season, fmt.Sprintf("E%02d", e), e))
	}
	return out
}

// The column «Episodi» says, for each season, how many episodes are in the
// library and how many in download, of how many: in place of «Inviati»
// and «Importati».
func TestSeasonRowsSayWhereTheEpisodesAre(t *testing.T) {
	t.Parallel()
	sent := []store.Item{{Season: 1, State: store.StateSent}}
	pack := func(s store.GrabState) store.Grab {
		return store.Grab{Season: 1, Title: "Show.S01.ITA.1080p", State: s}
	}
	ep := func(e int, s store.GrabState) store.Grab {
		return store.Grab{Season: 1, Episode: e, Title: fmt.Sprintf("Show.S01E%02d.ITA.1080p", e), State: s}
	}
	for _, c := range []struct {
		name    string
		eps     []store.Episode
		imports []store.Import
		grabs   []store.Grab
		want    string
	}{
		{"a pack in download", episodes(1, 8), nil, []store.Grab{pack(store.GrabDownloading)}, "8 di 8 in download"},
		{"a pack complete, waiting for its import", episodes(1, 8), nil, []store.Grab{pack(store.GrabCompleted)}, "8 di 8 in download"},
		{"loose episodes", episodes(1, 8), importedEach(1, 1, 3),
			[]store.Grab{ep(4, store.GrabDownloading), ep(5, store.GrabCompleted), ep(6, store.GrabStalled), ep(7, store.GrabReplaced), ep(8, store.GrabMissing)},
			"3 di 8 in libreria, 3 in download"},
		{"an episode release holding two", episodes(1, 8), nil,
			[]store.Grab{{Season: 1, Episode: 1, Title: "Show.S01E01E02.ITA.1080p", State: store.GrabDownloading}}, "2 di 8 in download"},
		{"a file holding two episodes", episodes(1, 8), []store.Import{imported(1, "E01-E02", 1)}, nil, "2 di 8 in libreria"},
		{"a pack imported with an episode missing", episodes(1, 18), importedEach(1, 1, 17), []store.Grab{pack(store.GrabImported)}, "17 di 18 in libreria"},
		{"a replacement of a season in the library", episodes(1, 18), importedEach(1, 1, 18), []store.Grab{pack(store.GrabDownloading)}, "18 di 18 in libreria"},
		{"nothing yet", episodes(1, 10), nil, nil, "0 di 10 in libreria"},
		{"episodes not read, a pack in download", nil, nil, []store.Grab{pack(store.GrabDownloading)}, "pacchetto in download"},
		{"episodes not read, files in the library", nil, importedEach(1, 1, 8), nil, "8 in libreria"},
		{"episodes not read, nothing", nil, nil, nil, "—"},
	} {
		rows := SeasonRows(c.eps, sent, c.imports, c.grabs)
		if len(rows) != 1 || rows[0].Number != 1 || rows[0].State != StateLabel(store.StateSent) {
			t.Errorf("%s: rows = %+v", c.name, rows)
			continue
		}
		if got := rows[0].Episodes(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Every season asked for is a row, in order, with the state of its own
// item; the episodes of another season do not count, and a season 0 (the
// specials) is not shown.
func TestSeasonRowsInOrder(t *testing.T) {
	t.Parallel()
	eps := append(episodes(3, 18), append(episodes(1, 6), episodes(0, 2)...)...)
	items := []store.Item{{Season: 3, State: store.StateRequested}, {Season: 1, State: store.StateSent}}
	rows := SeasonRows(eps, items, importedEach(1, 1, 6), []store.Grab{{Season: 3, Title: "Show.S03.ITA.1080p", State: store.GrabDownloading}})
	if len(rows) != 2 || rows[0].Number != 1 || rows[1].Number != 3 {
		t.Fatalf("rows = %+v", rows)
	}
	if got := rows[0].Episodes(); got != "6 di 6 in libreria" || rows[0].State != StateLabel(store.StateSent) {
		t.Errorf("season 1: %+v %q", rows[0], got)
	}
	if got := rows[1].Episodes(); got != "18 di 18 in download" || rows[1].State != StateLabel(store.StateRequested) {
		t.Errorf("season 3: %+v %q", rows[1], got)
	}
}

// A held pack (D42) marks no episode as in download and says so in a line;
// a partial pack counts only through its imports, which are in the library.
func TestSeasonRowsHeldAndPartialPacks(t *testing.T) {
	t.Parallel()
	sent := []store.Item{{Season: 1, State: store.StateChosen}}
	pack := func(s store.GrabState) store.Grab {
		return store.Grab{Season: 1, Title: "Show.S01.ITA.1080p", State: s}
	}
	ep := store.Grab{Season: 1, Episode: 4, Title: "Show.S01E04.ITA.1080p", State: store.GrabDownloading}
	const note = "; pacchetto bloccato in sospeso, si cercano le puntate"
	for _, c := range []struct {
		name    string
		imports []store.Import
		grabs   []store.Grab
		want    string
	}{
		{"a held pack", nil, []store.Grab{pack(store.GrabHeld)}, "0 di 8 in libreria" + note},
		{"a held pack and an episode in download", importedEach(1, 1, 2), []store.Grab{pack(store.GrabHeld), ep}, "2 di 8 in libreria, 1 in download" + note},
		{"a stalled pack is a pack in download", nil, []store.Grab{pack(store.GrabStalled)}, "8 di 8 in download"},
		{"a partial pack, only its imports", importedEach(1, 1, 3), []store.Grab{pack(store.GrabPartial)}, "3 di 8 in libreria"},
		{"a partial pack and an episode in download", importedEach(1, 1, 3), []store.Grab{pack(store.GrabPartial), ep}, "3 di 8 in libreria, 1 in download"},
	} {
		rows := SeasonRows(episodes(1, 8), sent, c.imports, c.grabs)
		if len(rows) != 1 {
			t.Errorf("%s: rows = %+v", c.name, rows)
			continue
		}
		if got := rows[0].Episodes(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestHeldAndPartialPacksHaveALabel(t *testing.T) {
	t.Parallel()
	for state, want := range map[store.GrabState]string{store.GrabHeld: "pacchetto in sospeso", store.GrabPartial: "importato in parte"} {
		if got := GrabStateLabel(state); got != want {
			t.Errorf("label of %s = %q, want %q", state, got, want)
		}
	}
}
