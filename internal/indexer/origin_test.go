package indexer

import (
	"fmt"
	"slices"
	"testing"
)

// A .torrent with a passkey in its trackers, an address in its comment and
// a source: only the hosts come out (message 485, A).
func TestTorrentHostsAreOnlyHosts(t *testing.T) {
	info := "d6:lengthi1e4:name1:a12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaa" + bstr("source") + bstr("[Www.Isola.example] I") + "e"
	torrent := "d" + bstr("announce") + bstr("https://www.isola.example:8443/announce/SEGR") +
		bstr("announce-list") + "ll" + bstr("udp://tracker.altro.example:6969/annSEGR") + "el" + bstr("http://terzo.example/a") + "ee" +
		bstr("comment") + bstr("Pagina: https://commento.example/t/12?k=1") +
		bstr("info") + info + "e"
	got, err := TorrentHosts([]byte(torrent))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"isola.example", "tracker.altro.example", "terzo.example", "commento.example"}
	if !slices.Equal(got, want) {
		t.Fatalf("hosts = %q, want %q", got, want)
	}
	for _, h := range got {
		if slices.Contains([]string{"SEGR", "annSEGR", "segr"}, h) {
			t.Errorf("a passkey among the hosts: %q", got)
		}
	}
}

// bstr is s as a bencoded string.
func bstr(s string) string { return fmt.Sprintf("%d:%s", len(s), s) }

func TestMagnetHosts(t *testing.T) {
	m := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&tr=https%3A%2F%2FWWW.Isola.example%3A443%2Fannounce%2FSEGR&tr=udp%3A%2F%2Ftracker.altro.example%3A1337"
	if got := MagnetHosts(m); !slices.Equal(got, []string{"isola.example", "tracker.altro.example"}) {
		t.Errorf("hosts = %q", got)
	}
	if got := MagnetHosts("https://isola.example/"); got != nil {
		t.Errorf("not a magnet: %q", got)
	}
}

func TestHost(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.Isola.example:8443/a/b": "isola.example",
		"isola.example":                      "isola.example",
		"WWW.isola.example.":                 "isola.example",
		"":                                   "",
		"://":                                "",
	} {
		if got := Host(in); got != want {
			t.Errorf("Host(%q) = %q, want %q", in, got, want)
		}
	}
}
