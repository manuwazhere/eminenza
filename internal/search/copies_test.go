package search

import "testing"

// The final extension does not make another release (message 492), wherever
// the parser reads one; "mkv" inside a name stays, and a name written with
// the extension as a word is still a copy of the one written with the dot.
func TestSameCopyWithoutTheExtension(t *testing.T) {
	const name, size = "Film.2026.iTA-ENG.1080p.x265-CYBER", 4 << 30
	for _, other := range []string{
		name, name + ".mkv", name + "-mkv", name + ".avi", name + ".torrent", name + ".MKV",
		"Film 2026 iTA-ENG 1080p x265-CYBER", "Film 2026 iTA ENG 1080p x265 CYBER.mkv",
	} {
		if !SameCopy(name, size, other, size) || !SameCopy(other, size, name, size) {
			t.Errorf("%q is not a copy of %q", other, name)
		}
	}
	if !SameCopy("Film 2026 RECODED mkv", size, "Film.2026.RECODED.mkv", size) {
		t.Error("the extension written as a word parts two copies")
	}
	for _, other := range []string{"Film.2026.mkv.iTA-ENG.1080p.x265-CYBER", "Film.2026.iTA-ENG.1080p.x265-ALTRO.mkv"} {
		if SameCopy(name, size, other, size) {
			t.Errorf("%q is a copy of %q", other, name)
		}
	}
	if got, want := CopyName("Film.mkv.2026.mkv"), "filmmkv2026"; got != want {
		t.Errorf("CopyName = %q, want %q", got, want)
	}
	if SameCopy(".mkv", size, ".avi", size) {
		t.Error("two names of the extension only are copies")
	}
}

func TestBlockedTwinWithoutTheExtension(t *testing.T) {
	const size = 4 << 30
	with, without := "Film.2026.iTA-ENG.1080p.x265-CYBER.mkv", "Film 2026 iTA-ENG 1080p x265-CYBER"
	if !BlockedTwin(without, "", size, []Copy{{Title: with, Size: size}}) || !BlockedTwin(with, "", size, []Copy{{Title: without, Size: size}}) {
		t.Error("the extension on one side hides the twin of a blocked download")
	}
	if BlockedTwin(without, "h", size, []Copy{{Title: with, Size: size}}) {
		t.Error("a release with an info hash is a twin by name")
	}
}

// gibs is a size written in GiB as the engines turn it into bytes.
func gibs(f float64) int64 { return int64(f * (1 << 30)) }

// A size written with one decimal is a copy of the ones that round to it
// (message 494), whatever the order of the two; two exact sizes stay within
// the 1%.
func TestSameCopyOfARoundedSize(t *testing.T) {
	const a, b = "Film.2026.1080p.BluRay.x265.AAC-V3SP4EV3R.mkv", "Film 2026 1080p BluRay x265 AAC V3SP4EV3R"
	for _, c := range []struct {
		name string
		x, y int64
		want bool
	}{
		// Four copies of one release: Alfa through Prowlarr (3.2 and
		// 193 seeders), LagoTorrents and The Pirate Bay.
		{"3.2193 and LagoTorrents", 3456697054, 3403761582, true},
		{"3.2193 and the bytes", 3456697054, 3401787978, true},
		{"1.8977 and 1.7652", 2037639859, 1895349593, true},
		{"1.2680 and 1.1518", 1361504632, 1236769097, true},
		{"3.2193 and 3.2", 3456697054, gibs(3.2), true},
		{"3.2 and 3.25", gibs(3.2), gibs(3.25), true},
		{"3.2 and 3.15", gibs(3.2), gibs(3.15), true},
		{"3.2 and 3.2517", gibs(3.2), 3491486277, false},
		{"3.2 and 3.14", gibs(3.2), gibs(3.14), false},
		{"1.3 and 1.2512", gibs(1.3), 1343465734, true},
		{"1.2 and 1.29", gibs(1.2), gibs(1.29), false},
		{"1.2 and 1.35", gibs(1.2), gibs(1.35), false},
		{"3.2 and 3.3, both written", gibs(3.2), gibs(3.3), false},
		{"two exact sizes 1.5% apart", 3401787978, 3452814797, false},
		{"3.25 and 3.2 in bytes", gibs(3.25), 3435973899, false},
		{"one tenth under 1 GiB", gibs(0.9), gibs(0.94), false},
		{"1% above 5 GiB", gibs(20.1), gibs(20.25), true},
		{"unknown size", gibs(3.2), 0, false},
	} {
		if got := SameCopy(a, c.x, b, c.y); got != c.want {
			t.Errorf("%s: SameCopy = %v, want %v", c.name, got, c.want)
		}
		if got := SameCopy(b, c.y, a, c.x); got != c.want {
			t.Errorf("%s, the other way round: SameCopy = %v, want %v", c.name, got, c.want)
		}
	}
	if SameCopy(a, gibs(3.2), "Film.2026.1080p.BluRay.x265.AAC-ALTRO.mkv", gibs(3.25)) {
		t.Error("another name is a copy")
	}
}

func TestBlockedTwinOfARoundedSize(t *testing.T) {
	const name = "Film.2026.1080p.BluRay.x265.AAC-V3SP4EV3R"
	if !BlockedTwin(name, "", gibs(3.2), []Copy{{Title: name + ".mkv", Size: 3401787978}}) || !BlockedTwin(name, "", 3401787978, []Copy{{Title: name, Size: 3456697054}}) {
		t.Error("the rounded size hides the twin of a blocked download")
	}
	if BlockedTwin(name, "h", gibs(3.2), []Copy{{Title: name, Size: 3401787978}}) {
		t.Error("a release with an info hash is a twin by name")
	}
}
