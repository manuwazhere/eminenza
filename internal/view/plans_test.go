package view

import (
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A torrent left to seed to the minimum is told with the minimum, the files
// that stay meanwhile and the ratio now. The ratio is a Live line: a plan
// whose ratio changed, with the same decision, has the same Lines, so a
// confirmation still stands for it (the web hashes the Lines only).
func TestDeletePlanTextSeeding(t *testing.T) {
	t.Parallel()
	plan := func(ratio float64) requests.DeletePlan {
		return requests.DeletePlan{
			Request: store.Request{ID: 3, Kind: "movie", Title: "Film"},
			Mode:    requests.DeleteAll,
			Torrents: []requests.TorrentPlan{
				{Hash: "a", Name: "Film A", ContentPath: "/dl/Film A", DeleteFiles: true, Seeding: true, Complete: true, Ratio: ratio, MinRatio: 1.5, Retire: true},
				{Hash: "b", Name: "Film B", ContentPath: "/dl/Film B", DeleteFiles: true, Remove: true, Seeding: true, Complete: false, MinRatio: 1.5},
			},
		}
	}
	a, b := DeletePlanText(plan(0.35)), DeletePlanText(plan(0.42))
	var seeding *Section
	for i, sec := range a.Sections {
		if strings.HasPrefix(sec.Title, "Condivisione") {
			seeding = &a.Sections[i]
		}
		if sec.Title == "Verrà rimosso:" && slices.ContainsFunc(sec.Lines, func(l string) bool { return strings.Contains(l, "Film A") }) {
			t.Errorf("the torrent left to seed is among the ones removed: %q", sec.Lines)
		}
	}
	if seeding == nil {
		t.Fatalf("no seeding section in %+v", a.Sections)
	}
	text := strings.Join(seeding.Lines, "\n")
	for _, want := range []string{"rapporto minimo 1,5", "\"Film A\" è sotto il minimo", "con i file in /dl/Film A", "unica copia", "può restare a lungo", "\"Film B\" non è completo: si toglie subito"} {
		if !strings.Contains(seeding.Title+"\n"+text, want) {
			t.Errorf("seeding section lacks %q:\n%s\n%s", want, seeding.Title, text)
		}
	}
	if !slices.Contains(seeding.Live, "\"Film A\": rapporto attuale 0,35, minimo 1,5") {
		t.Errorf("Live = %q, want the ratio of Film A now", seeding.Live)
	}
	for i := range a.Sections {
		if a.Sections[i].Title != b.Sections[i].Title || !slices.Equal(a.Sections[i].Lines, b.Sections[i].Lines) {
			t.Errorf("section %q changes with the ratio alone: %q / %q", a.Sections[i].Title, a.Sections[i].Lines, b.Sections[i].Lines)
		}
	}
}

// -keep-files says plainly that the torrent goes at once below the minimum,
// with the ratio and the minimum.
func TestDeletePlanTextKeepFilesBelowTheMinimum(t *testing.T) {
	t.Parallel()
	pt := DeletePlanText(requests.DeletePlan{
		Request:  store.Request{ID: 3, Kind: "movie", Title: "Film"},
		Mode:     requests.KeepFiles,
		Torrents: []requests.TorrentPlan{{Hash: "a", Name: "Film A", Remove: true, Note: "file tenuti (-keep-files)", Seeding: true, Complete: true, Ratio: 0.5, MinRatio: 1}},
	})
	var all []string
	for _, sec := range pt.Sections {
		all = append(append(append(all, sec.Title), sec.Lines...), sec.Live...)
	}
	text := strings.Join(all, "\n")
	for _, want := range []string{"rapporto minimo 1", "con «Tieni i file» il torrent si toglie subito e smette di condividere", "rapporto attuale 0,5, minimo 1"} {
		if !strings.Contains(text, want) {
			t.Errorf("plan lacks %q:\n%s", want, text)
		}
	}
}

func TestRatioText(t *testing.T) {
	t.Parallel()
	for r, want := range map[float64]string{0: "0", 1: "1", 1.5: "1,5", 0.354: "0,35", 0.999: "0,99", 2.5: "2,5"} {
		if got := RatioText(r); got != want {
			t.Errorf("RatioText(%v) = %q, want %q", r, got, want)
		}
	}
}
