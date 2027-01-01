package cardigann

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// unit3d is a fake API of UNIT3D: the token is needed on every request,
// the search answers testdata/api-unit3d.json.
func unit3d(t *testing.T) (*Engine, *[]string) {
	t.Helper()
	data, err := os.ReadFile("testdata/api-unit3d.json")
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer segreta" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/torrents":
			_, _ = w.Write([]byte(`{"data": []}`))
		case "/api/torrents/filter":
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	e, err := New(loadDef(t, "api-unit3d.yml"), Options{BaseURL: srv.URL + "/", Settings: map[string]string{"apikey": "segreta"},
		Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	return e, &seen
}

// The rows of an API of UNIT3D were all dropped (esito 476): a number that
// no case matches (internal 0) dropped the row, and a date of the answer
// was not the one Json.NET gives to the filters (MM/dd/yyyy HH:mm:ss).
func TestSearchUnit3DKeepsTheRows(t *testing.T) {
	e, seen := unit3d(t)
	tr := &Trace{}
	rs, err := e.Search(WithTrace(context.Background(), tr), Query{Keywords: "2024"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /api/torrents", "GET /api/torrents/filter"}; !slices.Equal(*seen, want) {
		t.Errorf("requests = %q, want %q", *seen, want)
	}
	// internal 0 matches no case and stays "0" (true for the template, as
	// in Prowlarr); false gives the template of its case, "{{ .False }}",
	// that is "".
	if got, want := titles(rs), []string{"Il Film 2024 1080p WEB-DL ITA ENG [interna]", "La Serie S01 2024 1080p ITA"}; !slices.Equal(got, want) {
		t.Fatalf("titles = %q, want %q", got, want)
	}
	cet := time.FixedZone("", 3600)
	if a, b := rs[0], rs[1]; !a.Published.Equal(time.Date(2024, 5, 1, 10, 0, 0, 0, cet)) || !b.Published.Equal(time.Date(2024, 5, 2, 22, 30, 15, 0, cet)) {
		t.Errorf("published %v and %v, want the clock of the answer at +01:00", a.Published, b.Published)
	}
	if a := rs[0]; a.Size != 1234567890 || a.Seeders != 10 || a.DownloadURL != "https://unit3d-finto.example/torrent/download/123.chiave" ||
		!slices.Contains(a.Categories, 2000) {
		t.Errorf("first: size %d seeders %d download %q categories %v", a.Size, a.Seeders, a.DownloadURL, a.Categories)
	}
	if got := tr.String(); !strings.HasSuffix(got, "; rows 2 kept 2") || strings.Count(got, "GET 127.0.0.1:") != 2 ||
		strings.Contains(got, "segreta") || strings.Contains(got, "/api") {
		t.Errorf("trace %q, want two requests by host only and rows 2 kept 2", got)
	}
}

func TestTraceSaysWhichFieldTheRowsLack(t *testing.T) {
	e, _ := unit3d(t)
	e.def.Search.Fields[slices.IndexFunc(e.def.Search.Fields, func(f Field) bool { return f.Name == "date" })].Selector.Filters[1].Args = Args{"yyyy-MM-dd"}
	tr := &Trace{}
	rs, err := e.Search(WithTrace(context.Background(), tr), Query{Keywords: "2024"})
	if err != nil || len(rs) != 2 || !rs[0].Published.IsZero() {
		t.Fatalf("%d releases, %v; want two, without a date", len(rs), err)
	}
	// The shape of what the date filter could not read (message 480).
	if got := tr.String(); !strings.HasSuffix(got, `; rows 2 kept 2 unread date=2 shapes date="99/99/9999 99:99:99"`) {
		t.Errorf("trace %q, want the two rows without a date, with the shape of the date", got)
	}
}

func TestJSONDateAsJsonNET(t *testing.T) {
	for in, want := range map[string]string{
		"2021-10-18T00:34:50.000000Z":       "10/18/2021 00:34:50",
		"2021-10-18T00:34:50Z":              "10/18/2021 00:34:50",
		"2021-10-18T00:34:50":               "10/18/2021 00:34:50",
		"2021-10-18T00:34:50.1234567":       "10/18/2021 00:34:50",
		"2021-10-18T02:34:50+02:00":         "10/18/2021 00:34:50",
		"2021-10-18T02:34:50+0200":          "10/18/2021 00:34:50",
		"2021-10-17T22:34:50-02":            "10/18/2021 00:34:50",
		"2021-10-18":                        "2021-10-18",
		"2021-10-18 00:34:50":               "2021-10-18 00:34:50",
		"2021-13-18T00:34:50Z":              "2021-13-18T00:34:50Z",
		"2021-10-18T00:34:50.12345678Z":     "2021-10-18T00:34:50.12345678Z",
		"Il Film 2021-10-18T00:34:50Z":      "Il Film 2021-10-18T00:34:50Z",
		"2021-10-18T00:34:50.000000Z altro": "2021-10-18T00:34:50.000000Z altro",
	} {
		if got := jsonDate(in); got != want {
			t.Errorf("jsonDate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestJSONCaseWithoutSelectorAndNoMatch(t *testing.T) {
	e, _ := unit3d(t)
	s := Selector{Case: Cases{{Key: "x", Value: "1"}}}
	if _, err := e.jsonValue(map[string]any{}, nil, s, vars{}); err == nil {
		t.Error("a case without a value and without a match: want an error")
	}
}
