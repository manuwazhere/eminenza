package web

import (
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The columns of the Download table: every column has a minimum and a part
// of what is left (--cmin, --cgrow on its <col>); the table fills the box;
// where the minima of all the columns no longer fit, the stylesheet moves
// four of them under the name (the compact view); what a person chooses is
// kept as proportions, not pixels.

const (
	dlSelRem       = 2.5 // the box of the selection
	dlScrollBarRem = 1.1 // room kept for the bar of the scroll in the threshold
)

// remValue reads "13rem" or "6.75rem" as a number.
func remValue(t *testing.T, s string) float64 {
	t.Helper()
	m := regexp.MustCompile(`^(\d*\.?\d+)rem$`).FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		t.Fatalf("%q is not a length in rem", s)
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func dlCSS(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	return regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(b), "")
}

// dlMinima is the --cmin and --cgrow of every column of the table, by key.
func dlMinima(t *testing.T, css string) (min, grow map[string]float64) {
	t.Helper()
	min, grow = map[string]float64{}, map[string]float64{}
	re := regexp.MustCompile(`\.dltable col\.c-([a-z]+) \{([^}]*)\}`)
	for _, m := range re.FindAllStringSubmatch(css, -1) {
		if v := regexp.MustCompile(`--cmin:\s*([^;]+);`).FindStringSubmatch(m[2]); v != nil {
			min[m[1]] = remValue(t, v[1])
		}
		if v := regexp.MustCompile(`--cgrow:\s*([\d.]+);`).FindStringSubmatch(m[2]); v != nil {
			f, _ := strconv.ParseFloat(v[1], 64)
			grow[m[1]] = f
		}
	}
	return min, grow
}

func TestDownloadColumnsHaveAMinimumAndAShare(t *testing.T) {
	css := dlCSS(t)
	min, grow := dlMinima(t, css)
	for _, s := range view.DownloadSorts {
		if min[s.Key] <= 0 {
			t.Errorf("column %q has no --cmin", s.Key)
		}
		if grow[s.Key] <= 0 {
			t.Errorf("column %q has no --cgrow", s.Key)
		}
	}
	if len(min) != len(view.DownloadSorts) {
		t.Errorf("--cmin is set on %d columns, the table has %d", len(min), len(view.DownloadSorts))
	}
	// A column never starts under its minimum: the width before the script is not smaller.
	for _, s := range view.DownloadSorts {
		if s.Key == "nome" {
			continue // the name has no width of its own: it takes what is left
		}
		m := regexp.MustCompile(`\.dltable col\.c-` + s.Key + ` \{ width: ([\d.]+rem);`).FindStringSubmatch(css)
		if m == nil || remValue(t, m[1]) < min[s.Key] {
			t.Errorf("column %q starts under its minimum: %v", s.Key, m)
		}
	}
	// The table fills the box at every width: no minimum width of its own, no width in pixels from the script.
	if !regexp.MustCompile(`\.dltable \{ width: 100%; min-width: 0;`).MatchString(css) {
		t.Error("the Download table is not 100% wide with no minimum width")
	}
	for _, old := range []string{"colsfixed", "--dl-table-w", "min-width: 78rem"} {
		if strings.Contains(css, old) {
			t.Errorf("app.css still has %q: the table is no longer as wide as the sum of its columns", old)
		}
	}
}

// The compact view starts where the minima end: the threshold of the rule
// is the sum of the minima of every column, the box of the selection and
// the room of the bar of the scroll; the columns it keeps fit in the
// narrowest wide screen (900px), and the ones it hides are the ones that
// the markup repeats in the grey line under the name.
func TestDownloadCompactStartsWhereTheMinimaEnd(t *testing.T) {
	css := dlCSS(t)
	min, _ := dlMinima(t, css)
	rule := regexp.MustCompile(`@media \(min-width: (\d+)px\) \{\s*@container dltable \(width < ([\d.]+)rem\) \{\s*\.dltable :is\(col, th, td\):is\(([^)]*)\) \{ display: none; \}`).FindStringSubmatch(css)
	if rule == nil {
		t.Fatal("no container rule hides columns of the Download table in the compact view")
	}
	if rule[1] != "900" {
		t.Errorf("the compact view is in a media query from %spx, the phone ends at 899px", rule[1])
	}
	sum := dlSelRem
	for _, v := range min {
		sum += v
	}
	if got := remValue(t, rule[2]+"rem"); got != sum+dlScrollBarRem {
		t.Errorf("the compact view starts under %vrem, the minima of the columns sum to %vrem plus the bar of the scroll %vrem", got, sum, dlScrollBarRem)
	}
	hidden := map[string]bool{}
	shown := dlSelRem
	for _, c := range strings.Split(rule[3], ",") {
		hidden[strings.TrimPrefix(strings.TrimSpace(c), ".c-")] = true
	}
	for k, v := range min {
		if !hidden[k] {
			shown += v
		}
	}
	// the box of the list at a viewport of 900px: less the page margin (3vw each side) and the border
	room := (900 - 2*0.03*900 - 2) / 16
	if shown+dlScrollBarRem > room {
		t.Errorf("the columns kept in the compact view need %vrem, a screen of 900px gives %.2frem", shown+dlScrollBarRem, room)
	}
	// every hidden column is written in the grey line under the name, with its own value
	parts, err := os.ReadFile("templates/dlparts.html")
	if err != nil {
		t.Fatal(err)
	}
	extra := regexp.MustCompile(`(?s)<small class="dlextra">(.*?)</small>`).FindStringSubmatch(string(parts))
	if extra == nil {
		t.Fatal("the row has no grey line for the compact view")
	}
	cells := map[string]string{"eta": "eta", "peer": "peers", "rapporto": "ratio", "aggiunto": "added"}
	if len(hidden) != len(cells) {
		t.Errorf("the compact view hides %v, the grey line carries %v", hidden, cells)
	}
	for col, data := range cells {
		if !hidden[col] {
			t.Errorf("column %q is not hidden in the compact view but has its place in the grey line", col)
		}
		cell := regexp.MustCompile(`<td class="c-` + col + `[^"]*"(?: data-k="` + data + `"|[^>]*>\{\{template "dlcut" cut "` + data + `" )`)
		if !strings.Contains(extra[1], `data-k="`+data+`"`) || !cell.MatchString(string(parts)) {
			t.Errorf("the grey line and the cell of %q do not carry the same value (data-k %q)", col, data)
		}
	}
	// the grey line is for the compact view only
	if !strings.Contains(css, ".dltable .dlextra { display: none; }") {
		t.Error("the grey line is not hidden outside the compact view")
	}
	// The head and the rows go with the columns: the <col> are in the rule, so the fixed layout drops them too.
	if !strings.Contains(rule[0], ":is(col, th, td)") {
		t.Error("the rule does not hide the <col> of the hidden columns")
	}
}

// What a person chooses is kept as proportions of the whole under a key of
// its own; the pixels of the older version are not read (and are removed).
func TestDownloadWidthsAreKeptAsProportions(t *testing.T) {
	src, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(src)
	for what, re := range map[string]string{
		"a new key":                        `var COLS_KEY = "eminenza\.download\.cols\.v2"`,
		"the old key only to remove it":    `localStorage\.removeItem\(OLD_COLS_KEY\)`,
		"a version and the parts":          `JSON\.stringify\(\{ v: 1, w: share \}\)`,
		"the parts divided by their total": `share\[k\] = Math\.round\(next\[k\] / total \* 1e6\) / 1e6`,
		"the minimum from the stylesheet":  `getPropertyValue\("--cmin"\)`,
		"the share from the stylesheet":    `getPropertyValue\("--cgrow"\)`,
		"the layout again on a new width":  `new ResizeObserver`,
	} {
		if !regexp.MustCompile(re).MatchString(js) {
			t.Errorf("downloads.js: %s not found (%s)", what, re)
		}
	}
	if regexp.MustCompile(`getItem\(OLD_COLS_KEY\)`).MatchString(js) || strings.Contains(js, `getItem("eminenza.download.columns")`) {
		t.Error("downloads.js still reads the widths in pixels of the older version")
	}
	if strings.Contains(js, "colsfixed") || strings.Contains(js, "--dl-table-w") {
		t.Error("downloads.js still makes the table as wide as the sum of the columns")
	}
	// The widths are for the columns the compact view shows: the script asks the page which ones.
	if !strings.Contains(js, `getComputedStyle(th).display !== "none"`) {
		t.Error("downloads.js does not lay out only the columns that are shown")
	}
}

// «Cerca torrent»: the table fills the box and, where its columns no longer
// fit, everything but the name, the points and the button goes in the grey
// line under the name (the one of the phone).
func TestCercaTorrentCompactView(t *testing.T) {
	css := dlCSS(t)
	rule := regexp.MustCompile(`@media \(min-width: (\d+)px\) \{\s*@container cttable \(width < ([\d.]+)rem\) \{\s*\.cttable :is\(th, td\):is\(([^)]*)\) \{ display: none; \}\s*\.cttable \.ctline, \.cttable \.ctmore \{ display: block; \}`).FindStringSubmatch(css)
	if rule == nil {
		t.Fatal("no container rule puts the columns of Cerca torrent in the grey line")
	}
	if rule[1] != "701" {
		t.Errorf("the compact view of Cerca torrent is from %spx, the phone ends at 700px", rule[1])
	}
	// the measured width of the columns with every one present is 73.3rem
	if got := remValue(t, rule[2]+"rem"); got < 73.3 {
		t.Errorf("the threshold %vrem is under the 73.3rem the columns need", got)
	}
	hidden := map[string]bool{}
	for _, c := range strings.Split(rule[3], ",") {
		hidden[strings.TrimPrefix(strings.TrimSpace(c), ".c-")] = true
	}
	for _, k := range []string{"seeder", "leecher", "grabs", "dim", "eta", "cat", "indexer"} {
		if !hidden[k] {
			t.Errorf("column %q stays in the compact view of Cerca torrent", k)
		}
	}
	for _, k := range []string{"nome", "punti", "azione"} {
		if hidden[k] {
			t.Errorf("column %q is hidden in the compact view of Cerca torrent", k)
		}
	}
	if !regexp.MustCompile(`\.ctwrap \{ container: cttable / inline-size; \}`).MatchString(css) {
		t.Error("the box of the table is not the container the rule asks")
	}
	tpl, err := os.ReadFile("templates/cercatorrent.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tpl), `<div class="tablewrap ctwrap">`) {
		t.Error("the box of the table of Cerca torrent is not the container")
	}
}

// dlDetailWideRem is where the panel of a torrent is wide enough for the
// columns in more (Scaricato and Restante of the files): one number, in the
// stylesheet and here.
const dlDetailWideRem = 80

// The table of the files in the panel takes the columns of the list: the
// same <col> classes, the widths the script gives the list (as variables on
// the box of the page, which no refresh of the panel replaces) and the
// minima of the list when there is no list; the columns in more only in a
// wide panel.
func TestDetailFilesTakeTheColumnsOfTheList(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	f.detail = map[string]view.DownloadDetailInput{hashOf('a'): {
		Files: []download.File{{Name: "Rosa/rosa.mkv", Size: 4 << 30, Progress: .25, Wanted: true}, {Name: "Rosa/rosa.nfo", Size: 1 << 10}},
	}}
	w := e.do(http.MethodGet, "/download/t/"+hashOf('a')+"?scheda=file", nil, htmx)
	mustStatus(t, w, http.StatusOK)
	b := body(w)
	cols := regexp.MustCompile(`(?s)<table class="dlfiles dlfilestab">.*?<colgroup>(.*?)</colgroup>`).FindStringSubmatch(b)
	if cols == nil {
		t.Fatalf("the table of the files has no <colgroup>:\n%s", b)
	}
	css := dlCSS(t)
	min, _ := dlMinima(t, css)
	for _, k := range []string{"dimensione", "avanzamento"} {
		if !strings.Contains(cols[1], `<col class="c-`+k+`">`) {
			t.Errorf("the table of the files has no <col> of the column %q of the list: %s", k, cols[1])
		}
	}
	if m := regexp.MustCompile(`\.dlfilestab col\.c-dimensione \{ width: var\(--dl-w-dimensione, ([\d.]+rem)\); \}`).FindStringSubmatch(css); m == nil {
		t.Error("the width of Dimensione in the files does not come from the list (--dl-w-dimensione)")
	} else if remValue(t, m[1]) != min["dimensione"] {
		t.Errorf("with no list the files give Dimensione %s, the minimum of the list is %vrem", m[1], min["dimensione"])
	}
	// Avanzamento on one line: the column of the list plus the room of the
	// percentage, the bar as wide as the bar of the list (message 449)
	panelAvanzamento(t, css, min["avanzamento"])
	if !strings.Contains(css, ".dlfilestab col.c-avanzamento { width: calc(var(--pw-av) + var(--pw-prog)); }") {
		t.Error("Avanzamento of the files is not the column of the list plus the room of the percentage")
	}
	src, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(src)
	if !strings.Contains(js, `var detailCols = ["dimensione", "avanzamento", "giu", "su"];`) || !strings.Contains(js, `app.style.setProperty("--dl-w-" + k, curW[k] + "px")`) {
		t.Error("downloads.js does not give the widths of the list to the files of the panel")
	}
	if !regexp.MustCompile(`\.dlfilestab \{ width: 100%; max-width: none; table-layout: fixed; \}`).MatchString(css) {
		t.Error("the table of the files is not as wide as the panel")
	}
	// the columns in more: in the markup with their values, hidden but in a wide panel
	mustContain(t, w, `<th scope="col" class="c-fatto">Scaricato</th><th scope="col" class="c-restante">Restante</th>`,
		`<td>4,00 GiB</td><td class="c-fatto">1,00 GiB</td><td class="c-restante">3,00 GiB</td>`, `<td class="c-fatto">0 B</td><td class="c-restante">—</td>`)
	if !strings.Contains(css, ".dlfiles :is(col, th, td):is(.c-fatto, .c-restante, .c-origine, .c-rete, .c-ricevuti, .c-inviati) { display: none; }") {
		t.Error("the columns in more of the files are not hidden in a narrow panel")
	}
	wide := regexp.MustCompile(`@container dlpanel \(width >= ([\d.]+)rem\) \{\s*\.dlfilestab :is\(col, th, td\):is\(\.c-fatto, \.c-restante\) \{ display: revert; \}`).FindStringSubmatch(css)
	if wide == nil {
		t.Fatal("no rule shows the columns in more of the files in a wide panel")
	}
	if got := remValue(t, wide[1]+"rem"); got != dlDetailWideRem {
		t.Errorf("the columns in more start from %vrem, want %vrem", got, dlDetailWideRem)
	}
	if !strings.Contains(css, ".dlpanelbody { container: dlpanel / inline-size; }") {
		t.Error("the body of the panel is not the container of the rule")
	}
}

// panelAvanzamento checks the Avanzamento of the files and the peers: the
// width of the list (or its minimum with no list) as --pw-av, the room of
// the gap and the percentage of the list as --pw-prog, the bar as wide as
// the bar of the list (its column less the padding of the cells, the same
// in the list and in the panel).
func panelAvanzamento(t *testing.T, css string, minimum float64) {
	t.Helper()
	m := regexp.MustCompile(`\.dlfilestab, \.dlpeerstab \{ --pw-av: var\(--dl-w-avanzamento, ([\d.]+rem)\); --pw-prog: ([\d.]+rem); \}`).FindStringSubmatch(css)
	if m == nil {
		t.Fatal("the width of Avanzamento in the panel does not come from the list (--dl-w-avanzamento)")
	}
	if remValue(t, m[1]) != minimum {
		t.Errorf("with no list the panel gives Avanzamento %s, the minimum of the list is %vrem", m[1], minimum)
	}
	prog := regexp.MustCompile(`\.c-avanzamento \.prog \{ flex: none; min-width: ([\d.]+rem);`).FindStringSubmatch(css)
	gap := regexp.MustCompile(`\.c-avanzamento \.pw \{ display: flex; align-items: center; gap: var\(--s2\);`).MatchString(css)
	if prog == nil || !gap || remValue(t, m[2]) != remValue(t, prog[1])+0.5 {
		t.Errorf("--pw-prog is %s: want the gap (--s2, .5rem) and the room of the percentage %v", m[2], prog)
	}
	if !strings.Contains(css, ":is(.dlfilestab, .dlpeerstab) .c-avanzamento .bar { flex: none; width: calc(var(--pw-av) - 2 * var(--s3)); }") ||
		!strings.Contains(css, ".dltable th, .dltable td { padding: var(--s1) var(--s3);") || !strings.Contains(css, ".dlfiles th, .dlfiles td { text-align: left; padding: var(--s1) var(--s3);") {
		t.Error("the bar of the panel is not as wide as the bar of the list")
	}
}

// In the list of a wide screen under 80rem (a split screen) Avanzamento takes
// two lines, the percentage on top, centered, and the bar under it as wide as
// the column, so that the column can be narrower (message 449; the percentage
// on top, message 454); from 80rem (a whole screen) bar and percentage on one
// line as before, the column at least 7.5rem, and the panel follows the list
// (data-avline from the script: the bar of the files and the peers as wide as
// the one of the list). On a phone the card as before.
func TestDownloadProgressOnTwoLines(t *testing.T) {
	css := dlCSS(t)
	if !regexp.MustCompile(`@media \(min-width: 900px\) \{\s*\.dltable \.c-avanzamento \.pw \{ flex-direction: column-reverse; align-items: stretch; gap: 2px; \}\s*\.dltable \.c-avanzamento \.bar \{ flex: none; width: 100%; \}\s*\.dltable \.c-avanzamento \.prog \{ min-width: 0; text-align: center; \}`).MatchString(css) {
		t.Error("the list of a split screen does not put the percentage over the bar")
	}
	if !regexp.MustCompile(`@container dltable \(width >= 80rem\) \{\s*\.dltablewrap col\.c-avanzamento \{ width: 7\.5rem; --cmin: 7\.5rem; \}[^\n]*\s*\.dltable \.c-avanzamento \.pw \{ flex-direction: row; align-items: center; gap: var\(--s2\); \}\s*\.dltable \.c-avanzamento \.bar \{ flex: 1 1 auto; width: auto; \}\s*\.dltable \.c-avanzamento \.prog \{ min-width: 3\.4rem; text-align: right; \}`).MatchString(css) {
		t.Error("the list of a whole screen does not put bar and percentage on one line")
	}
	if !strings.Contains(css, `[data-avline] :is(.dlfilestab, .dlpeerstab) { --pw-prog: 0px; }`) ||
		!strings.Contains(css, `[data-avline] :is(.dlfilestab, .dlpeerstab) .c-avanzamento .bar { width: calc(var(--pw-av) - 2 * var(--s3) - var(--s2) - 3.4rem); }`) {
		t.Error("the panel does not follow the list on one line")
	}
	js, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), `if (pw && getComputedStyle(pw).flexDirection === "row") { app.setAttribute("data-avline", ""); } else { app.removeAttribute("data-avline"); }`) {
		t.Error("the script does not mark the page when the list is on one line")
	}
	min, _ := dlMinima(t, css)
	if min["avanzamento"] != 5 {
		t.Errorf("the minimum of Avanzamento is %vrem, want 5rem: the percentage no longer takes room beside the bar", min["avanzamento"])
	}
}

// The tab of the peers: Indirizzo, Client, Avanzamento, ↓ and ↑, and in a
// wide panel Origine, Rete, Ricevuti and Inviati; no more the line that said
// that client, speeds and progress were not there. Every column as wide as
// what it shows, the table as wide as its columns (message 438): Avanzamento
// as wide as the one of the list, ↓ and ↑ the same width, Indirizzo and
// Client measured by the script inside a minimum and a cap, with the whole
// value in the title; the minima of the narrow table fit the narrowest panel.
func TestDetailPeersColumns(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	var qb [20]byte
	copy(qb[:], "-qB4630-abcdefghijkl")
	long := "github.com/webtor-io/torrent-web-seeder (devel) (anacrolix/torrent v1.61.1-0.20260101)"
	f.detail = map[string]view.DownloadDetailInput{hashOf('a'): {
		Peers: []view.PeerInput{{Addr: "203.0.113.7:51413", Source: "Tr", PeerID: qb, Network: "tcp", Progress: .82, Down: 3.1 * (1 << 20), Received: 7 << 20},
			{Addr: "198.51.100.9:6881", Source: "I", Client: long, Network: "udp4", Progress: .1}},
	}}
	w := e.do(http.MethodGet, "/download/t/"+hashOf('a')+"?scheda=peer", nil, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `<table class="dlfiles dlpeerstab">`,
		`<thead><tr><th scope="col">Indirizzo</th><th scope="col">Client</th><th scope="col">Avanzamento</th><th scope="col">↓</th><th scope="col">↑</th><th scope="col" class="c-origine">Origine</th><th scope="col" class="c-rete">Rete</th><th scope="col" class="c-ricevuti">Ricevuti</th><th scope="col" class="c-inviati">Inviati</th></tr></thead>`,
		`<th scope="row" class="c-indirizzo" title="203.0.113.7:51413"><code>203.0.113.7:51413</code></th><td class="c-client" title="qBittorrent 4.6.3">qBittorrent 4.6.3</td>`, `<rect class="fill" width="82" height="4"/></svg><span class="prog">82,0%</span>`,
		`<td class="c-giu">3,1 MiB/s</td><td class="c-su">0 B/s</td><td class="c-origine">tracker</td><td class="c-rete">TCP</td><td class="c-ricevuti">7,0 MiB</td><td class="c-inviati">0 B</td>`,
		`<td class="c-client" title="`+long+`">`+long+`</td>`,
		`<td class="c-origine">connessione in entrata</td><td class="c-rete">uTP</td>`)
	if strings.Contains(body(w), "non sono ancora disponibili") {
		t.Error("the panel still says that client, speeds and progress of the peers are not there")
	}
	css := dlCSS(t)
	min, _ := dlMinima(t, css)
	panelAvanzamento(t, css, min["avanzamento"])
	if !strings.Contains(css, ".dlpeerstab col.c-avanzamento { width: calc(var(--pw-av) + var(--pw-prog)); }") {
		t.Error("Avanzamento of the peers is not the column of the list plus the room of the percentage")
	}
	if !strings.Contains(css, ".dlpeerstab col:is(.c-giu, .c-su) { width: var(--pw-rate); }") || strings.Contains(css, ".dlpeerstab col.c-giu") || strings.Contains(css, ".dlpeerstab col.c-su") {
		t.Error("↓ and ↑ of the peers do not have one width")
	}
	vars := regexp.MustCompile(`\.dlpeerstab \{ --pw-rate: ([\d.]+rem); --pw-origine: ([\d.]+rem); --pw-rete: ([\d.]+rem); --pw-bytes: ([\d.]+rem);`).FindStringSubmatch(css)
	if vars == nil {
		t.Fatal("the widths of the peers are not in the stylesheet")
	}
	rate, origine, rete, bytes := remValue(t, vars[1]), remValue(t, vars[2]), remValue(t, vars[3]), remValue(t, vars[4])
	// the widest values, measured in Chromium on the page with the padding of
	// the cell: «15,0 MiB/s» 5.7rem (so «999,9 MiB/s» about 6.1),
	// «connessione in entrata» 10.33rem, «TCP» 3.13rem
	if rate < min["giu"] || rate < min["su"] || rate < 6.1 {
		t.Errorf("↓ and ↑ of the peers are %vrem: less than Giù and Su of the list (%v and %vrem) or than «999,9 MiB/s»", rate, min["giu"], min["su"])
	}
	if origine < 10.4 || rete < 3.2 {
		t.Errorf("Origine is %vrem and Rete %vrem, their widest values want 10.4 and 3.2rem", origine, rete)
	}
	if bytes < rate {
		t.Errorf("Ricevuti and Inviati are %vrem, less than a speed (%vrem): «999,9 GiB» does not fit", bytes, rate)
	}
	// without the script the table is as wide as its columns, never the width of the panel
	if !regexp.MustCompile(`\.dlpeerstab \{ --pw-rate: [^}]*width: calc\(var\(--pw-indirizzo, [\d.]+rem\) \+ var\(--pw-client, [\d.]+rem\) \+ var\(--pw-av\) \+ var\(--pw-prog\) \+ 2 \* var\(--pw-rate\)\);\s*max-width: none; table-layout: fixed; \}`).MatchString(css) {
		t.Error("the table of the peers is not as wide as its columns")
	}
	if !strings.Contains(css, ".dlpeerstab col.c-indirizzo { width: var(--pw-indirizzo, 11rem); }") || !strings.Contains(css, ".dlpeerstab col.c-client { width: var(--pw-client, 10rem); }") {
		t.Error("Indirizzo and Client of the peers do not take the widths of the script")
	}
	src, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(src)
	lim := regexp.MustCompile(`var PEER_ADDR = \[(\d+), (\d+)\], PEER_CLIENT = \[(\d+), (\d+)\], PEER_CLIENT_KEEP = (\d+);`).FindStringSubmatch(js)
	if lim == nil {
		t.Fatal("downloads.js has no minimum and cap of Indirizzo and Client")
	}
	num := func(s string) float64 { f, _ := strconv.ParseFloat(s, 64); return f }
	addrMin, clientMin, clientCap := num(lim[1]), num(lim[3]), num(lim[4])
	// «Transmission 2.0.4», measured in Chromium on the page, wants 9.41rem (with the padding and the slack of needed)
	if keep := num(lim[5]); keep < 9.41 || keep > clientCap {
		t.Errorf("the alignment narrows the client down to %vrem: the usual names are cut", keep)
	}
	if clientCap > 20 || clientCap < 12 {
		t.Errorf("the cap of the client is %vrem: the long names must end with an ellipsis, the usual ones fit", clientCap)
	}
	fit := js[strings.Index(js, "function fitPeers() {"):]
	fit = fit[:strings.Index(fit, "\n  }\n")]
	// message 449: Avanzamento lined up with the list also in a split screen,
	// the columns in more where they fit by priority, the room left over in
	// equal parts at every width; no more a full screen apart
	if strings.Contains(fit, "full") {
		t.Error("fitPeers still tells full screen from a split screen")
	}
	if !strings.Contains(js, `var PEER_MORE = [["rete"], ["ricevuti", "inviati"], ["origine"]];`) {
		t.Error("the columns in more of the peers are not given the room in the order Rete, Ricevuti and Inviati, Origine")
	}
	order := []string{`table.style.removeProperty("--pw-extra");`, "if (!wide()) {", `table.removeAttribute("data-fit");`,
		`document.querySelector(".dlheadtable thead th.c-avanzamento")`,
		"if (t - addr >= keep && t + after <= whole) { target = t; }", // lined up only where the client keeps the usual names and nothing passes the panel
		"if (target < 0) { client = keep; }",
		"if (used + w <= whole) { used += w; fit = fit.concat(g); }",     // a group of columns in more only where it fits
		"extra = Math.max(0, Math.floor((whole - used) / (shown - 2)));", // lined up: the columns after the client an equal part
		"var give = Math.max(0, Math.min(extra, target - addr - keep));",
		"client = target - addr - 2 * extra;",
		"extra = Math.max(0, Math.floor((whole - used) / shown));", // not lined up: all an equal part
		`table.style.setProperty("--pw-indirizzo", addr + "px");`, `table.style.setProperty("--pw-client", client + "px");`,
		`if (extra > 0) { table.style.setProperty("--pw-extra", extra + "px"); }`, `table.style.setProperty("--pw-width", width + "px");`,
		`table.setAttribute("data-fit", fit.join(" "));`}
	at := 0
	for _, x := range order {
		i := strings.Index(fit[at:], x)
		if i < 0 {
			t.Errorf("fitPeers lacks %q (or has it out of order)", x)
			continue
		}
		at += i + len(x)
	}
	if !strings.Contains(js, "inner.innerHTML = html;\n        fitPeers();") {
		t.Error("the panel does not fit the peers at every refresh")
	}
	// the narrowest panel: a window of 900px less two gutters (3vw, 27px) and
	// the padding of the panel (1rem a side), less a bar of the scroll
	prog := remValue(t, regexp.MustCompile(`--pw-prog: ([\d.]+rem);`).FindStringSubmatch(css)[1])
	panelMin := (900.0-2*27)/16 - 2 - dlScrollBarRem
	if narrow := addrMin + clientMin + min["avanzamento"] + prog + 2*rate; narrow > panelMin {
		t.Errorf("the minima of the narrow table of the peers are %vrem, the narrowest panel is %.1frem", narrow, panelMin)
	}
	if wideSum := addrMin + clientMin + min["avanzamento"] + prog + 2*rate + origine + rete + 2*bytes; wideSum > dlDetailWideRem {
		t.Errorf("the minima of the wide table of the peers are %vrem, without the script they all come at %vrem", wideSum, dlDetailWideRem)
	}
	wide := regexp.MustCompile(`@container dlpanel \(width >= ([\d.]+)rem\) \{[^}]*\}\s*\.dlpeerstab :is\(col, th, td\):is\(\.c-origine, \.c-rete, \.c-ricevuti, \.c-inviati\) \{ display: revert; \}`).FindStringSubmatch(css)
	if wide == nil || remValue(t, wide[1]+"rem") != dlDetailWideRem {
		t.Errorf("without the script the columns in more of the peers are not shown from %vrem of panel: %v", dlDetailWideRem, wide)
	}
	// with the script: data-fit hides the columns in more but the ones it
	// names, the table takes --pw-width, every column of the markup gets the
	// part of the room; nothing else uses it
	for _, x := range []string{".dlpeerstab[data-fit] { width: var(--pw-width); }",
		".dlpeerstab[data-fit] :is(col, th, td):is(.c-origine, .c-rete, .c-ricevuti, .c-inviati) { display: none; }"} {
		if !strings.Contains(css, x) {
			t.Errorf("app.css lacks %q", x)
		}
	}
	for _, k := range []string{"origine", "rete", "ricevuti", "inviati"} {
		if !strings.Contains(css, `.dlpeerstab[data-fit~="`+k+`"] :is(col, th, td).c-`+k) {
			t.Errorf("data-fit does not show the column %s", k)
		}
	}
	cols := regexp.MustCompile(`<col class="(c-[a-z]+)">`).FindAllStringSubmatch(body(w)[strings.Index(body(w), `dlpeerstab`):], -1)
	if len(cols) != 9 {
		t.Fatalf("the peers have %d columns in the markup", len(cols))
	}
	for _, c := range cols {
		if !regexp.MustCompile(`\.dlpeerstab\[data-fit\] col(\.` + c[1] + `|:is\([^)]*\.` + c[1] + `[,)][^{]*) \{ width: calc\([^{}]+ \+ var\(--pw-extra, 0px\)\); \}`).MatchString(css) {
			t.Errorf("with the script the column %s of the peers gets no part of the room", c[1])
		}
	}
	inFit := 0
	for _, l := range strings.Split(css, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), ".dlpeerstab[data-fit] col") {
			inFit += strings.Count(l, "--pw-extra")
		}
	}
	if n := strings.Count(css, "--pw-extra"); n != inFit {
		t.Errorf("the part of the room of the peers is used %d times, %d of them outside the columns of the script", n, n-inFit)
	}
}
