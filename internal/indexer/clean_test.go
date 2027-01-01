package indexer

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const testToken = "TOKEN0123456789abcdef"

// Through Prowlarr (message 488): a GUID that is the link of the .torrent
// with the key of the user in its path, a key in the query of the GUID, of
// the page and of the download link, a GUID with "dl" in its path. None of
// them is left in what leaves the indexer: the id is the page (or the info
// hash), the GUID the page or nothing, the download link without the key.
// A page whose name has "Download" in it is not a download link.
func TestProwlarrReleasesCarryNoKey(t *testing.T) {
	f := &fakeProwlarr{t: t, feeds: map[string]string{"1": "search_keys.xml"}}
	rs, _, err := newClient(t, f, 1).Search(context.Background(), Query{Text: "film"})
	if err != nil {
		t.Fatal(err)
	}
	byTitle := map[string]Release{}
	for _, r := range rs {
		byTitle[r.Title] = r
		for name, v := range textFields(r) {
			if strings.Contains(v, testToken) || strings.Contains(v, "APIKEY0123456789") {
				t.Errorf("%s: %s has a key: %q", r.Title, name, v)
			}
		}
	}
	want := map[string]struct{ id, guid, details string }{
		"Film.Uno.2001.iTA.1080p.WEB-DL-GRP":     {"guid:https://tracker.example/torrents/1", "https://tracker.example/torrents/1", "https://tracker.example/torrents/1"},
		"Film.Due.2002.iTA.1080p.WEB-DL-GRP":     {"title:Tracker A/Film.Due.2002.iTA.1080p.WEB-DL-GRP", "", ""},
		"Film.Tre.2003.iTA.1080p.WEB-DL-GRP":     {"3333333333333333333333333333333333333333", "", ""},
		"Film.Quattro.2004.iTA.1080p.WEB-DL-GRP": {"guid:https://tracker.example/torrent/4/Film-Quattro-Download/", "https://tracker.example/torrent/4/Film-Quattro-Download/", "https://tracker.example/torrent/4/Film-Quattro-Download/"},
	}
	if len(byTitle) != len(want) {
		t.Fatalf("releases %+v", rs)
	}
	for title, w := range want {
		r := byTitle[title]
		if r.ID() != w.id || r.GUID != w.guid || r.Details != w.details {
			t.Errorf("%s: id %q guid %q details %q, want %+v", title, r.ID(), r.GUID, r.Details, w)
		}
	}
	if d := byTitle["Film.Due.2002.iTA.1080p.WEB-DL-GRP"].DownloadURL; d != "http://prowlarr.test/1/download?link=2" {
		t.Errorf("download link %q, want it without the passkey", d)
	}
}

// With the values of the secret settings of an integrated indexer: one in
// the path of the page or of the GUID takes them away, and the links are
// sealed whole whatever they carry.
func TestCleanWithTheSecretsOfTheIndexer(t *testing.T) {
	s, err := LoadSealer(filepath.Join(t.TempDir(), "link.key"))
	if err != nil {
		t.Fatal(err)
	}
	r := Clean(Release{
		Indexer: "Sito · integrato", Title: "Film",
		GUID:        "https://sito.example/rss/" + testToken + "/7",
		Details:     "https://sito.example/t/7/" + testToken,
		DownloadURL: "https://sito.example/get/7/" + testToken,
		MagnetURL:   "magnet:?xt=urn:btih:7777777777777777777777777777777777777777&tr=https%3A%2F%2Fsito.example%2Fannounce%2F" + testToken,
	}, []string{testToken, "1234"}, s.Seal)
	for name, v := range textFields(r) {
		if strings.Contains(v, testToken) {
			t.Errorf("%s has the key: %q", name, v)
		}
	}
	if r.GUID != "" || r.Details != "" || r.ID() != "title:Sito · integrato/Film" || !Sealed(r.DownloadURL) || !Sealed(r.MagnetURL) {
		t.Errorf("release %+v", r)
	}
	for _, v := range []string{r.DownloadURL, r.MagnetURL} {
		if got, err := s.Open(v); err != nil || !strings.Contains(got, testToken) {
			t.Errorf("open %q = %q, %v: want the link back", v, got, err)
		}
	}
	if got, err := s.Open("https://in.chiaro.example/x"); err != nil || got != "https://in.chiaro.example/x" {
		t.Errorf("a link in clear = %q, %v: want it as it is", got, err)
	}
	if _, err := (*Sealer)(nil).Open(r.DownloadURL); !errors.Is(err, ErrSealedLink) {
		t.Errorf("open without a sealer: %v", err)
	}
	again, err := LoadSealer(filepath.Join(t.TempDir(), "link.key"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.Open(r.DownloadURL); !errors.Is(err, ErrSealedLink) {
		t.Errorf("open with another key: %v", err)
	}
}

// The net: every text of a release is one that Clean takes care of, or one
// that is not a link (message 488). A new text field fails here until it
// is put in one of the two lists, and Clean with it.
func TestEveryTextOfAReleaseGoesThroughClean(t *testing.T) {
	cleaned := []string{"GUID", "Details", "DownloadURL", "MagnetURL"}
	notLinks := []string{"Indexer", "AlsoOn", "Title", "InfoHash"}
	var texts []string
	rt := reflect.TypeOf(Release{})
	for i := range rt.NumField() {
		f := rt.Field(i)
		if f.Type.Kind() == reflect.String || f.Type.Kind() == reflect.Slice && f.Type.Elem().Kind() == reflect.String {
			texts = append(texts, f.Name)
		}
	}
	slices.Sort(texts)
	all := slices.Concat(cleaned, notLinks)
	slices.Sort(all)
	if !slices.Equal(texts, all) {
		t.Fatalf("texts of Release %v, want %v: a new one goes through Clean or is not a link", texts, all)
	}
	key := "https://sito.example/download/1." + testToken + "?passkey=" + testToken
	r := Release{Twin: &Release{DownloadURL: key}, Others: []Release{{DownloadURL: key}}}
	v := reflect.ValueOf(&r).Elem()
	for _, name := range cleaned {
		v.FieldByName(name).SetString(key)
	}
	s, err := LoadSealer(filepath.Join(t.TempDir(), "link.key"))
	if err != nil {
		t.Fatal(err)
	}
	r = Clean(r, []string{testToken}, s.Seal)
	for name, got := range textFields(r) {
		if strings.Contains(got, testToken) {
			t.Errorf("%s keeps the key: %q", name, got)
		}
	}
	// The twin is of a merge, never of an indexer.
	if r.Twin != nil {
		t.Errorf("a twin goes through Clean: %+v", *r.Twin)
	}
	if r.Others != nil {
		t.Errorf("other titles go through Clean: %+v", r.Others)
	}
}

// textFields are the texts of a release that are saved or shown.
func textFields(r Release) map[string]string {
	return map[string]string{"id": r.ID(), "guid": r.GUID, "details": r.Details, "download": r.DownloadURL, "magnet": r.MagnetURL,
		"string": r.String(), "indexers": strings.Join(r.Indexers(), ",")}
}

// A download link that is the page of the release (many definitions: the
// engine reads the magnet there), equal to the GUID and to the page, takes
// nothing away: the id stays the page (message 489).
func TestTheDownloadLinkThatIsThePageKeepsTheGUID(t *testing.T) {
	page := "https://www.sito.example/Film-2001-1080p-torrent-123.html"
	r := Clean(Release{Indexer: "Sito · integrato", Title: "Film", GUID: page, Details: page, DownloadURL: page}, nil, nil)
	if r.GUID != page || r.Details != page || r.ID() != "guid:"+page || r.DownloadURL != page {
		t.Errorf("release %+v: want GUID, page and link as they were", r)
	}
}

// A GUID that is a magnet, whose trackers can carry the key of the user, is not
// the GUID nor the id of a release: the hash in it is, else the page, else the
// title (message 558). So for a page.
func TestAMagnetIsNoGUID(t *testing.T) {
	hash := strings.Repeat("ab", 20)
	magnet := "magnet:?xt=urn:btih:" + strings.ToUpper(hash) + "&tr=http://t.example/" + testToken + "/announce"
	const page = "https://sito.example/torrent/7"
	for _, c := range []struct {
		name     string
		in       Release
		id, guid string
	}{
		{"with its hash", Release{GUID: magnet, InfoHash: "cd", Details: page}, "cd", page},
		{"the hash of the magnet", Release{GUID: magnet, Details: page}, hash, page},
		{"no page", Release{GUID: magnet}, hash, ""},
		{"no hash, a page", Release{GUID: "MAGNET:?dn=" + testToken, Details: page}, "guid:" + page, page},
		{"nothing", Release{GUID: "magnet:?dn=" + testToken, Indexer: "P", Title: "T"}, "title:P/T", ""},
		{"the page too", Release{GUID: magnet, Details: magnet}, hash, ""},
	} {
		got := Clean(c.in, nil, nil)
		if got.ID() != c.id || got.GUID != c.guid || strings.Contains(got.Details, testToken) {
			t.Errorf("%s: id %q, guid %q, page %q; want %q, %q", c.name, got.ID(), got.GUID, got.Details, c.id, c.guid)
		}
	}
}
