package indexer

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"strings"
	"testing"
)

func TestTorrentInfoHash(t *testing.T) {
	info := "d6:lengthi5e4:name4:file12:piece lengthi16384e6:pieces20:01234567890123456789e"
	torrent := "d8:announce15:http://tracker/4:info" + info + "7:comment2:hie"
	sum := sha1.Sum([]byte(info))
	want := hex.EncodeToString(sum[:])
	got, err := TorrentInfoHash([]byte(torrent))
	if err != nil || got != want {
		t.Errorf("TorrentInfoHash = %q, %v; want %q", got, err, want)
	}
	// info as the first key.
	if got, err := TorrentInfoHash([]byte("d4:info" + info + "e")); err != nil || got != want {
		t.Errorf("info first: %q, %v", got, err)
	}

	for name, bad := range map[string]string{
		"empty":        "",
		"not a dict":   "li1ee",
		"no info":      "d8:announce3:fooe",
		"truncated":    "d4:infod4:name",
		"bad length":   "d99:announce3:fooe",
		"bad byte":     "d4:infoxe",
		"unterminated": "d4:infoi5",
	} {
		if _, err := TorrentInfoHash([]byte(bad)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := TorrentInfoHash([]byte("d4:info" + strings.Repeat("l", 100) + "e")); err == nil {
		t.Error("deeply nested info: want an error")
	}
}

func TestMagnetInfoHash(t *testing.T) {
	const hexHash = "0123456789abcdef0123456789abcdef01234567"
	raw, _ := hex.DecodeString(hexHash)
	b32 := base32.StdEncoding.EncodeToString(raw)
	for _, magnet := range []string{
		"magnet:?xt=urn:btih:" + hexHash + "&dn=Film",
		"magnet:?dn=Film&xt=urn:btih:" + strings.ToUpper(hexHash),
		"magnet:?xt=urn:btih:" + b32,
	} {
		if got, err := MagnetInfoHash(magnet); err != nil || got != hexHash {
			t.Errorf("MagnetInfoHash(%q) = %q, %v; want %q", magnet, got, err, hexHash)
		}
	}
	for _, bad := range []string{"", "http://x/y", "magnet:?dn=Film", "magnet:?xt=urn:btih:xyz", "magnet:?xt=urn:sha1:" + hexHash} {
		if _, err := MagnetInfoHash(bad); err == nil {
			t.Errorf("MagnetInfoHash(%q): want an error", bad)
		}
	}
}

func TestPayloadInfoHash(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	if got, err := (Payload{Magnet: "magnet:?xt=urn:btih:" + h}).InfoHash(); err != nil || got != h {
		t.Errorf("magnet payload = %q, %v", got, err)
	}
	if _, err := (Payload{}).InfoHash(); err == nil {
		t.Error("empty payload: want an error")
	}
}

const (
	hybridV1 = "9d6d2ac0dd454a2adc6be664fb262d96f2105150"
	hybridV2 = "39055dfbdc40fbf1eb0e3868321410b97f4c92c7dd80e5443b113eee7aeabf61"
)

func TestMagnetHashes(t *testing.T) {
	b32 := strings.ToUpper(base32.StdEncoding.EncodeToString(mustHex(t, hybridV1)))
	for _, c := range []struct {
		name   string
		magnet string
		want   Hashes
	}{
		{"btih hex", "magnet:?xt=urn:btih:" + hybridV1 + "&dn=x", Hashes{V1: hybridV1}},
		{"btih upper case", "magnet:?xt=urn:btih:" + strings.ToUpper(hybridV1), Hashes{V1: hybridV1}},
		{"btih base32", "magnet:?xt=urn:btih:" + b32, Hashes{V1: hybridV1}},
		{"btmh only", "magnet:?xt=urn:btmh:1220" + hybridV2 + "&dn=x", Hashes{V2: hybridV2}},
		{"hybrid", "magnet:?xt=urn:btih:" + hybridV1 + "&xt=urn:btmh:1220" + hybridV2, Hashes{V1: hybridV1, V2: hybridV2}},
		{"hybrid, v2 first", "magnet:?xt=urn:btmh:1220" + hybridV2 + "&xt=urn:btih:" + hybridV1, Hashes{V1: hybridV1, V2: hybridV2}},
	} {
		got, err := MagnetHashes(c.magnet)
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v; want %+v", c.name, got, err, c.want)
		}
	}
	for name, bad := range map[string]string{
		"not a magnet":    "http://x",
		"no hash":         "magnet:?dn=x",
		"short btih":      "magnet:?xt=urn:btih:abc",
		"btmh wrong code": "magnet:?xt=urn:btmh:1114" + hybridV2,
		"btmh too short":  "magnet:?xt=urn:btmh:1220abcd",
		"btmh not hex":    "magnet:?xt=urn:btmh:1220" + strings.Repeat("z", 64),
	} {
		if _, err := MagnetHashes(bad); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestHashes(t *testing.T) {
	h := Hashes{V1: hybridV1, V2: hybridV2}
	if h.Primary() != hybridV1 || h.V2Short() != hybridV2[:40] {
		t.Errorf("primary %q, short %q", h.Primary(), h.V2Short())
	}
	if got := h.All(); len(got) != 3 || got[0] != hybridV1 || got[1] != hybridV2 || got[2] != hybridV2[:40] {
		t.Errorf("All = %v", got)
	}
	// A v2-only torrent is known by its v2 hash cut to 40 digits.
	only := Hashes{V2: hybridV2}
	if only.Primary() != hybridV2[:40] || len(only.All()) != 2 {
		t.Errorf("v2 only: primary %q, all %v", only.Primary(), only.All())
	}
	if (Hashes{}).Primary() != "" || len((Hashes{}).All()) != 0 {
		t.Error("empty hashes are not empty")
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTorrentHashes(t *testing.T) {
	sha1hex := func(s string) string { sum := sha1.Sum([]byte(s)); return hex.EncodeToString(sum[:]) }
	sha256hex := func(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }

	v1Info := "d6:lengthi5e4:name4:file12:piece lengthi16384e6:pieces20:01234567890123456789e"
	hybridInfo := "d9:file treed1:xd0:d6:lengthi5eeee12:meta versioni2e4:name1:x12:piece lengthi16384e6:pieces20:01234567890123456789e"
	v2Info := "d9:file treed1:xd0:d6:lengthi5eeee12:meta versioni2e4:name1:x12:piece lengthi16384ee"

	for _, c := range []struct {
		name string
		info string
		want Hashes
	}{
		{"v1 only", v1Info, Hashes{V1: sha1hex(v1Info)}},
		{"hybrid", hybridInfo, Hashes{V1: sha1hex(hybridInfo), V2: sha256hex(hybridInfo)}},
		{"v2 only", v2Info, Hashes{V2: sha256hex(v2Info)}},
	} {
		torrent := "d8:announce15:http://tracker/4:info" + c.info + "e"
		got, err := TorrentHashes([]byte(torrent))
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v; want %+v", c.name, got, err, c.want)
		}
		// The payload tells the same, and its primary hash is what qBittorrent lists.
		pl := Payload{Torrent: []byte(torrent)}
		if h, err := pl.Hashes(); err != nil || h != c.want {
			t.Errorf("%s: payload hashes %+v, %v", c.name, h, err)
		}
		if id, err := pl.InfoHash(); err != nil || id != c.want.Primary() || len(id) != 40 {
			t.Errorf("%s: InfoHash = %q, %v", c.name, id, err)
		}
	}
	// TorrentInfoHash stays the SHA-1 of the info dictionary.
	if got, err := TorrentInfoHash([]byte("d4:info" + v1Info + "e")); err != nil || got != sha1hex(v1Info) {
		t.Errorf("TorrentInfoHash = %q, %v", got, err)
	}
	if _, err := TorrentHashes([]byte("d8:announce3:fooe")); err == nil {
		t.Error("no info dictionary: want an error")
	}
	if h, err := (Payload{Magnet: "magnet:?xt=urn:btmh:1220" + hybridV2}).Hashes(); err != nil || h.Primary() != hybridV2[:40] {
		t.Errorf("v2 magnet payload: %+v, %v", h, err)
	}
}

// A .torrent comes from a site: whatever it holds, reading it gives an error
// and never a panic, which would end the server (the searches read it in a
// goroutine of their own). A string that says to be as long as an int can be
// overflowed the check of its end.
func TestABrokenTorrentIsAnErrorNotAPanic(t *testing.T) {
	for _, b := range []string{
		"d9223372036854775807:a", "d4:infod4:name9223372036854775807:xee", "d4:info9223372036854775800:e", "9223372036854775807:",
		"d4:infod4:name99999999999999999999999:xee", "d4:info", "d", "d4:infoi1", "d4:infol", "d4:infod5:filesld4:pathl9223372036854775807:aeeeee",
	} {
		if _, err := TorrentHashes([]byte(b)); err == nil {
			t.Errorf("TorrentHashes(%q): no error", b)
		}
		if _, err := ReadTorrent([]byte(b)); err == nil {
			t.Errorf("ReadTorrent(%q): no error", b)
		}
		TorrentHosts([]byte(b))
	}
}

func FuzzReadTorrent(f *testing.F) {
	f.Add([]byte("d8:announce3:foo4:infod5:filesld6:lengthi3e4:pathl1:aeee4:name1:Nee"))
	f.Add([]byte("d9223372036854775807:a"))
	f.Fuzz(func(_ *testing.T, b []byte) {
		TorrentHashes(b)
		ReadTorrent(b)
		TorrentHosts(b)
	})
}
