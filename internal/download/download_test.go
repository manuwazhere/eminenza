package download

import (
	"fmt"
	"strings"
	"testing"
)

const (
	hybV1 = "9d6d2ac0dd454a2adc6be664fb262d96f2105150"
	hybV2 = "39055dfbdc40fbf1eb0e3868321410b97f4c92c7dd80e5443b113eee7aeabf61"
)

// A hybrid torrent (v1 and v2) is listed under its v2 hash cut to 40 digits
// by some versions of qBittorrent, with both hashes known. Every one of its
// identifiers finds it.
func TestHybridTorrentIdentity(t *testing.T) {
	tor := Torrent{Hash: hybV2[:40], InfoHashV1: hybV1, InfoHashV2: hybV2, Name: "Ibrido"}
	if got := tor.IDs(); len(got) != 3 || got[0] != hybV2[:40] || got[1] != hybV1 || got[2] != hybV2 {
		t.Errorf("IDs = %v", got)
	}
	for name, id := range map[string]string{"v1": hybV1, "v2": hybV2, "v2 cut": hybV2[:40], "upper case": strings.ToUpper(hybV1)} {
		if !tor.Has(id) {
			t.Errorf("Has(%s) = false", name)
		}
	}
	if tor.Has(strings.Repeat("a", 40)) || tor.Has("") || tor.Has(strings.Repeat("a", 64)) {
		t.Error("Has matches a hash that is not the torrent's")
	}
	// Only the hash it is listed under is known; a v2 id still matches by its first 40.
	old := Torrent{Hash: hybV2[:40]}
	if !old.Has(hybV2) || old.Has(hybV1) {
		t.Errorf("hash only: Has(v2) = %v, Has(v1) = %v", old.Has(hybV2), old.Has(hybV1))
	}
	// A v2 hash as the id is known by its first 40 digits too.
	if got := (Torrent{Hash: hybV2}).IDs(); len(got) != 2 || got[1] != hybV2[:40] {
		t.Errorf("v2 id: IDs = %v", got)
	}
	// A torrent with a v1 hash only.
	plain := Torrent{Hash: hybV1}
	if !plain.Has(hybV1) || plain.Has(hybV2) || len(plain.IDs()) != 1 {
		t.Errorf("plain torrent: IDs = %v", plain.IDs())
	}
}

func TestValidHash(t *testing.T) {
	for h, want := range map[string]bool{
		hybV1:                   true,
		hybV2:                   true,
		strings.ToUpper(hybV1):  true,
		"":                      false,
		"all":                   false,
		hybV1 + "|" + hybV1:     false,
		strings.Repeat("z", 40): false,
		hybV1[:39]:              false,
		hybV2 + "0":             false,
		" " + hybV1[:39]:        false,
		strings.Repeat("a", 40): true,
	} {
		if got := ValidHash(h); got != want {
			t.Errorf("ValidHash(%q) = %v, want %v", h, got, want)
		}
	}
}

func TestFilesRemovable(t *testing.T) {
	for _, c := range []struct {
		root, content string
		want          bool
	}{
		{"/downloads", "/downloads/Film.2024.1080p", true},
		{"/downloads", "/downloads/Serie/S01/e01.mkv", true},
		{"/downloads/", "/downloads/Film", true},
		{"", "/downloads/Film", false},                // no root: never
		{"/downloads", "", false},                     // no metadata yet
		{"/downloads", "  ", false},                   // no metadata yet
		{"/downloads", "/downloads", false},           // the root itself
		{"/downloads", "/downloads/../movies", false}, // escapes the root
		{"/downloads", "/movies/Film", false},
		{"/downloads", "/downloads-other/Film", false},
		{"downloads", "downloads/Film", false}, // relative paths: never
	} {
		if got := FilesRemovable(c.root, c.content); got != c.want {
			t.Errorf("FilesRemovable(%q, %q) = %v, want %v", c.root, c.content, got, c.want)
		}
	}
}

// A state prints as a word in messages (the contract's, for one), not as a
// number.
func TestStateString(t *testing.T) {
	for st, want := range map[State]string{StateActive: "active", StateMeta: "meta", StateStalled: "stalled",
		StatePaused: "paused", StateSettling: "settling", StateError: "error", State(42): "State(42)"} {
		if got := fmt.Sprint(st); got != want {
			t.Errorf("State %d prints %q, want %q", int(st), got, want)
		}
	}
}

// The free space of a folder on this machine is read, and a folder that is
// not there is an error, not 0 bytes free.
func TestFreeSpace(t *testing.T) {
	free, err := FreeSpace(t.TempDir())
	if err != nil || free <= 0 {
		t.Errorf("FreeSpace = %d, %v; want some bytes", free, err)
	}
	if _, err := FreeSpace(t.TempDir() + "/not-there"); err == nil {
		t.Error("no error for a folder that is not there")
	}
}
