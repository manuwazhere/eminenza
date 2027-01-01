package view

import (
	"reflect"
	"slices"
	"strconv"
	"testing"
)

// Copies are the same name in letters and digits and sizes within 1% of
// the larger, both known (message 470); a group is measured on its first
// release, so no chain of 1% steps grows it.
func TestGroupCopies(t *testing.T) {
	rels := []struct {
		title string
		size  int64
	}{
		{"Wake Up Dead Man A Knives Out Mystery 2025 2160p iTA EnG-MONCrew", 9_250_607_936},
		{"Wake Up Dead Man  A Knives Out Mystery (2025) 2160p iTA EnG MONCrew", 9_287_866_777},
		{"Rosa 1986 ITA", 4_000_000_000},
		{"Rosa.1986.ITA", 4_100_000_000},                                        // 2.4% more: another release
		{"Rosa 1986 ITA", 4_039_000_000},                                        // within 1% of the first Rosa
		{"Rosa 1986 ITA", 4_079_000_000},                                        // within 1% of the one before, not of the first
		{"wake up dead man a knives out mystery 2025 2160p ita eng moncrew", 0}, // size not known
	}
	got := GroupCopies(len(rels), func(i int) string { return rels[i].title }, func(i int) int64 { return rels[i].size }, noHash)
	want := [][]int{{0, 1}, {2, 4}, {3, 5}, {6}}
	if !slices.EqualFunc(got, want, slices.Equal[[]int]) {
		t.Errorf("groups %v, want %v", got, want)
	}
	for _, c := range []struct {
		n, torrents int
		want        string
	}{{1, 0, ""}, {3, 1, "3 copie"}, {3, 0, "3 copie"}, {2, 2, "2 copie, 2 torrent diversi"}} {
		if got := CopiesNote(c.n, c.torrents); got != c.want {
			t.Errorf("CopiesNote(%d, %d) = %q, want %q", c.n, c.torrents, got, c.want)
		}
	}
	if n := CopyTorrents([]string{"", "0E087E5C", "0e087e5c", ""}); n != 1 {
		t.Errorf("CopyTorrents = %d, want 1 (the case does not count, nor a missing hash)", n)
	}
}

// A copy with the file extension in its name is in the group of the ones
// without it (message 492).
func TestGroupCopiesWithoutTheExtension(t *testing.T) {
	names := []string{"Film.2026.iTA-ENG.1080p.x265-CYBER.mkv", "Film 2026 iTA ENG 1080p x265 CYBER", "Film.2026.iTA-ENG.1080p.x265-ALTRO.mkv", "Film 2026 iTA-ENG 1080p x265 CYBER-mkv"}
	got := GroupCopies(len(names), func(i int) string { return names[i] }, func(int) int64 { return 4_000_000_000 }, noHash)
	if want := [][]int{{0, 1, 3}, {2}}; !slices.EqualFunc(got, want, slices.Equal[[]int]) {
		t.Errorf("groups %v, want %v", got, want)
	}
}

// The sizes written with one decimal (message 494) join the group of the
// copies that round to them, in the order of
// the page. They part no group of the 1%: the 2.70 of LagoTorrents, a
// tenth by chance, stays with the 2.701 of its torrent and not with the 2.73
// of another one before them.
func TestGroupCopiesOfRoundedSizes(t *testing.T) {
	for _, c := range []struct {
		name  string
		sizes []int64
		want  [][]int
	}{
		{"115", []int64{3456697054, 5_000_000_000, 3403761582, 3401787978}, [][]int{{0, 2, 3}, {1}}},
		{"115, the rounded one last", []int64{3403761582, 5_000_000_000, 3401787978, 3456697054}, [][]int{{0, 2, 3}, {1}}},
		{"105", []int64{2931315179, 2899102924, 2900183349, 2899102924}, [][]int{{0}, {1, 2, 3}}},
		// 3.16 and 3.24 both round to 3.2 and are 2.5% apart: 3.2193 is with the one within 1%.
		{"one rounded size between two exact ones", []int64{3393024164, 3478923510, 3456697054}, [][]int{{0}, {1, 2}}},
	} {
		got := GroupCopies(len(c.sizes), func(int) string { return "Film 2026 1080p" }, func(i int) int64 { return c.sizes[i] }, noHash)
		if !slices.EqualFunc(got, c.want, slices.Equal[[]int]) {
			t.Errorf("%s: groups %v, want %v", c.name, got, c.want)
		}
	}
}

// The names are read once for each release, not once for each comparison: a
// regular expression for each pair took seconds on the 1000 rows of «Cerca
// torrent» (message 498).
func TestGroupCopiesReadsEachNameOnce(t *testing.T) {
	const n = 300
	reads := 0
	got := GroupCopies(n, func(i int) string { reads++; return "Film ITA " + strconv.Itoa(i) }, func(int) int64 { return 4_000_000_000 }, noHash)
	if len(got) != n || reads != n {
		t.Errorf("%d groups and %d names read, want %d and %d", len(got), reads, n, n)
	}
}

func noHash(int) string { return "" }

// Two groups with an info hash in common are one whatever the names; two
// hashes under one name stay together, as before; a group that has the
// hashes of two others joins them (message 500).
func TestGroupCopiesByHash(t *testing.T) {
	names := []string{"Film A", "Film B", "Film C", "Film A", "Film D", "Film E", "Film E"}
	hashes := []string{"aa", "", "bb", "", "AA", "bb", "cc"}
	got := GroupCopies(len(names), func(i int) string { return names[i] }, func(int) int64 { return 4_000_000_000 }, func(i int) string { return hashes[i] })
	if want := [][]int{{0, 3, 4}, {1}, {2, 5, 6}}; !reflect.DeepEqual(got, want) {
		t.Errorf("groups %v, want %v", got, want)
	}
	bridge := []string{"aa", "bb", "bb", "aa"}
	names = []string{"Film A", "Film B", "Film C", "Film C"}
	got = GroupCopies(4, func(i int) string { return names[i] }, func(int) int64 { return 4_000_000_000 }, func(i int) string { return bridge[i] })
	if want := [][]int{{0, 1, 2, 3}}; !reflect.DeepEqual(got, want) {
		t.Errorf("groups %v, want %v", got, want)
	}
}
