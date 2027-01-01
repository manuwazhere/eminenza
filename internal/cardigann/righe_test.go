package cardigann

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// righeDef reads every field from a cell with its name as the class.
const righeDef = `
id: finto-righe
name: Righe finte
language: it-IT
type: public
links: [https://righe.example/]
caps:
  categorymappings:
    - {id: 1, cat: Movies, desc: Film}
  modes:
    search: [q]
search:
  paths: [{path: "cerca/"}]
  rows: {selector: tr}
  fields:
    title: {selector: .title}
    details: {selector: .details, attribute: href}
    download: {selector: .download, attribute: href}
    magnet: {selector: .magnet, attribute: href}
    infohash: {selector: .infohash}
    category: {selector: .category}
    _size_number: {selector: .size}
    size: {text: "{{ .Result._size_number }} GB"}
    date: {selector: .date, filters: [{name: dateparse, args: "yyyy-MM-dd"}]}
    seeders: {selector: .seeders}
    leechers: {selector: .leechers}
    grabs: {selector: .grabs}
    files: {selector: .files}
    downloadvolumefactor: {selector: .factor}
`

// Only the title and one way to download are needed: any other field that
// cannot be read is not known, the row stays and is counted by the name of
// the field (message 518, 2; review 508, 7).
func TestARowStaysWithoutAField(t *testing.T) {
	cells := map[string]string{
		"title": `<td class="title">Il Film 2024 1080p ITA</td>`, "details": `<td><a class="details" href="/t/1">d</a></td>`,
		"download": `<td><a class="download" href="/dl/1">s</a></td>`, "magnet": `<td><a class="magnet" href="magnet:?xt=urn:btih:00112233445566778899aabbccddeeff00112233">m</a></td>`,
		"infohash": `<td class="infohash">00112233445566778899aabbccddeeff00112233</td>`, "category": `<td class="category">1</td>`,
		"size": `<td class="size">2</td>`, "date": `<td class="date">2024-05-01</td>`, "seeders": `<td class="seeders">9</td>`,
		"leechers": `<td class="leechers">3</td>`, "grabs": `<td class="grabs">4</td>`, "files": `<td class="files">1</td>`, "factor": `<td class="factor">0</td>`,
	}
	for _, c := range []struct {
		without string // fields left out
		count   RowCount
		kept    bool
	}{
		{"", RowCount{}, true},
		{"files factor", RowCount{}, true},
		{"size", RowCount{Unread: map[string]int{"size": 1}}, true},
		{"date seeders leechers grabs category details", RowCount{Unread: map[string]int{"date": 1, "seeders": 1, "leechers": 1, "grabs": 1, "category": 1, "details": 1}}, true},
		{"download magnet", RowCount{}, true},
		{"download infohash", RowCount{}, true},
		{"magnet infohash details", RowCount{Unread: map[string]int{"details": 1}}, true},
		{"download magnet infohash", RowCount{Dropped: map[string]int{"download": 1}}, false},
		{"title", RowCount{Dropped: map[string]int{"title": 1}}, false},
	} {
		t.Run(c.without, func(t *testing.T) {
			page := ""
			for name, cell := range cells {
				if !strings.Contains(" "+c.without+" ", " "+name+" ") {
					page += cell
				}
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprintf(w, "<html><table><tr>%s</tr></table></html>", page)
			}))
			defer srv.Close()
			def, err := Parse([]byte(righeDef))
			if err != nil {
				t.Fatal(err)
			}
			e, err := New(def, Options{BaseURL: srv.URL, Now: func() time.Time { return testNow }})
			if err != nil {
				t.Fatal(err)
			}
			tr := &Trace{}
			rs, err := e.Search(WithTrace(context.Background(), tr), Query{Keywords: "film"})
			if err != nil || (len(rs) == 1) != c.kept {
				t.Fatalf("%d releases, %v; %s", len(rs), err, tr)
			}
			got := tr.RowCount()
			if len(got.Unread) == 0 {
				got.Unread = nil
			}
			if len(got.Dropped) == 0 {
				got.Dropped = nil
			}
			if !reflect.DeepEqual(got, c.count) {
				t.Errorf("count = %+v, want %+v", got, c.count)
			}
			if !c.kept {
				return
			}
			r, has := rs[0], func(f string) bool { return !strings.Contains(c.without, f) }
			if (r.Size == 2<<30) != has("size") || !has("size") && r.Size != 0 || r.Published.IsZero() == has("date") || r.NoSeeders == has("seeders") ||
				(r.Leechers != nil) != has("leechers") || (r.Grabs != nil) != has("grabs") || r.NoCategory == has("category") || (r.Details != "") != has("details") || r.GUID == "" {
				t.Errorf("release = %+v", r)
			}
		})
	}
}

// The points and the commas of the thousands: one mark alone is the decimal
// one, as before; repeated, or before the other, it separates thousands.
func TestParseSizeThousands(t *testing.T) {
	const kb, gb = 1 << 10, 1 << 30
	for in, want := range map[string]int64{
		"1.234.567 KB": 1234567 * kb, "1,234,567 KB": 1234567 * kb, "1.234.567": 1234567,
		"1.234 GB": 1324997410, "1,234 GB": 1324997410, "1,234.5 KB": 1264128, "1.234,5 KB": 1264128,
		"1.234.567,5 KB": 1234567*kb + 512, "700 MB": 700 << 20, "2 GB": 2 * gb, "0 B": 0,
	} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-", "N/A", "1.23.456 KB", "1.234.56,7 KB", "1,234.567.890 KB", "..."} {
		if n, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) = %d, want an error", in, n)
		}
	}
}
