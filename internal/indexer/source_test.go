package indexer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const singleFile = "d4:infod6:lengthi5e4:name4:file12:piece lengthi16384e6:pieces20:01234567890123456789ee"
const multiFile = "d4:infod5:filesld6:lengthi100e4:pathl3:CD15:a.mkveed6:lengthi7e4:pathl8:Sample.01:xeee4:name5:Movie12:piece lengthi16384e6:pieces20:01234567890123456789ee"

func TestReadTorrent(t *testing.T) {
	got, err := ReadTorrent([]byte(singleFile))
	if err != nil || got.Name != "file" || len(got.Files) != 1 || got.Files[0] != (TorrentFile{Path: "file", Size: 5}) {
		t.Errorf("single file: %+v, %v", got, err)
	}
	got, err = ReadTorrent([]byte(multiFile))
	want := []TorrentFile{{Path: "Movie/CD1/a.mkv", Size: 100}, {Path: "Movie/Sample.0/x", Size: 7}}
	if err != nil || got.Name != "Movie" || len(got.Files) != 2 || got.Files[0] != want[0] || got.Files[1] != want[1] {
		t.Errorf("multi file: %+v, %v", got, err)
	}
	for _, bad := range []string{"", "li1ee", "d8:announce3:fooe", "d4:infod4:name", "d4:infoi5e"} {
		if _, err := ReadTorrent([]byte(bad)); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestMagnetName(t *testing.T) {
	if got := MagnetName("magnet:?xt=urn:btih:" + strings.Repeat("a", 40) + "&dn=Il.Film.1986"); got != "Il.Film.1986" {
		t.Errorf("MagnetName = %q", got)
	}
	if MagnetName("http://x") != "" {
		t.Error("not a magnet: want empty")
	}
}

func TestFetchSource(t *testing.T) {
	ctx := context.Background()
	magnet := "magnet:?xt=urn:btih:" + strings.Repeat("b", 40)

	if pl, err := FetchSource(ctx, SourceOptions{}, magnet); err != nil || pl.Magnet != magnet {
		t.Errorf("magnet: %+v, %v", pl, err)
	}
	if _, err := FetchSource(ctx, SourceOptions{}, "magnet:?dn=x"); err == nil {
		t.Error("magnet without hash: want an error")
	}
	if _, err := FetchSource(ctx, SourceOptions{}, ""); err == nil {
		t.Error("empty: want an error")
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "a.torrent")
	os.WriteFile(file, []byte(singleFile), 0o644)
	if pl, err := FetchSource(ctx, SourceOptions{}, file); err != nil || string(pl.Torrent) != singleFile {
		t.Errorf("file: %+v, %v", pl, err)
	}
	other := filepath.Join(dir, "a.txt")
	os.WriteFile(other, []byte("hello"), 0o644)
	if _, err := FetchSource(ctx, SourceOptions{}, other); err == nil {
		t.Error("not a torrent: want an error")
	}
	if _, err := FetchSource(ctx, SourceOptions{}, dir); err == nil {
		t.Error("directory: want an error")
	}
	if _, err := FetchSource(ctx, SourceOptions{}, filepath.Join(dir, "missing.torrent")); err == nil {
		t.Error("missing file: want an error")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(singleFile)) })
	mux.HandleFunc("/magnet", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, magnet, http.StatusFound) })
	mux.HandleFunc("/html", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) })
	mux.HandleFunc("/gone", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	local := SourceOptions{Prowlarr: srv.URL} // the test server is on loopback
	if pl, err := FetchSource(ctx, local, srv.URL+"/ok?passkey=SECRET"); err != nil || string(pl.Torrent) != singleFile {
		t.Errorf("url: %+v, %v", pl, err)
	}
	if pl, err := FetchSource(ctx, local, srv.URL+"/magnet"); err != nil || pl.Magnet != magnet {
		t.Errorf("redirect to magnet: %+v, %v", pl, err)
	}
	for _, p := range []string{"/html", "/gone"} {
		if _, err := FetchSource(ctx, local, srv.URL+p+"?passkey=SECRET"); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: err = %v, want an error without the passkey", p, err)
		}
	}
	// A refused connection must not leak the passkey either.
	srv.Close()
	if _, err := FetchSource(ctx, local, srv.URL+"/ok?passkey=SECRET"); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("closed server: err = %v, want an error without the passkey", err)
	}
}

// roundTrip serves a .torrent for any address and counts the requests.
type roundTrip struct{ calls int }

func (rt *roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.calls++
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(singleFile)), Header: http.Header{}, Request: r}, nil
}

// The addresses of qBittorrent and FlareSolverr are never fetched: their
// host and port, written in any case, the default port made explicit, even
// when Prowlarr's address is the same. Before, only the machine's own
// addresses were refused, and qBittorrent lives in another container.
func TestFetchSourceRefusesTheServices(t *testing.T) {
	ctx := context.Background()
	opts := func(rt *roundTrip) SourceOptions {
		return SourceOptions{Transport: rt, Prowlarr: "http://192.168.50.30:9696",
			Services: []string{"http://192.168.50.20:8080", "", "http://flare.lan"}}
	}
	for _, link := range []string{
		"http://192.168.50.20:8080/api/v2/app/version",
		"http://192.168.50.20:8080",
		"http://FLARE.lan/v1",
		"http://flare.lan:80/v1",
	} {
		rt := &roundTrip{}
		if _, err := FetchSource(ctx, opts(rt), link); !errors.Is(err, errNotFetched) || rt.calls != 0 {
			t.Errorf("%s: err = %v, %d requests; want refused before connecting", link, err, rt.calls)
		}
	}
	for _, link := range []string{"http://192.168.50.20:8081/x.torrent", "https://flare.lan/x.torrent", "http://192.168.50.30:9696/x.torrent"} {
		rt := &roundTrip{}
		if _, err := FetchSource(ctx, opts(rt), link); err != nil || rt.calls != 1 {
			t.Errorf("%s: err = %v, %d requests; want fetched", link, err, rt.calls)
		}
	}
}

// The address really connected is checked too: another name for the address
// of a service given as an IP is refused there.
func TestServiceAddress(t *testing.T) {
	svcs := serviceAddresses([]string{"http://192.168.50.20:8080", "http://[fd00::1]:8191", "http://qbt.lan:8080", "nonsense"})
	for addr, want := range map[string]bool{
		"192.168.50.20:8080":          true,
		"[::ffff:192.168.50.20]:8080": true,
		"[fd00::1]:8191":              true,
		"192.168.50.20:8081":          false,
		"192.168.50.21:8080":          false,
	} {
		if got := isService(addr, svcs); got != want {
			t.Errorf("isService(%s) = %v, want %v", addr, got, want)
		}
	}
}
