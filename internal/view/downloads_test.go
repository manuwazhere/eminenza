package view

import (
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // Europe/Rome for the change of the hour, wherever the tests run

	"github.com/manuwazhere/eminenza/internal/download"
)

// inRome makes the local time Europe/Rome for the test.
func inRome(t *testing.T) *time.Location {
	t.Helper()
	rome, err := time.LoadLocation("Europe/Rome")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = rome
	t.Cleanup(func() { time.Local = old })
	return rome
}

// oneOfEach is a torrent in every state the list knows, with the filters it
// belongs to.
var oneOfEach = []struct {
	t       download.Torrent
	state   string
	class   string
	filters []string
}{
	{download.Torrent{Hash: "a1", Name: "Scarica", State: download.StateActive, Progress: .42}, "in download", "dl", []string{"download"}},
	{download.Torrent{Hash: "a2", Name: "Metadati", State: download.StateMeta}, "cerca i metadati", "meta", []string{"download"}},
	{download.Torrent{Hash: "a3", Name: "Fermo", State: download.StateStalled, Progress: .1}, "in stallo", "stall", []string{"download"}},
	{download.Torrent{Hash: "a4", Name: "Controllo", State: download.StateSettling, Progress: .5}, "in controllo", "check", []string{"download"}},
	{download.Torrent{Hash: "a5", Name: "Semina", State: download.StateActive, Progress: 1}, "in semina", "seed", []string{"semina", "completati"}},
	{download.Torrent{Hash: "a6", Name: "Coda", State: download.StateQueued}, "in coda", "queue", []string{"coda"}},
	{download.Torrent{Hash: "a7", Name: "Pausa", State: download.StatePaused, Progress: .3}, "in pausa", "pause", []string{"pausa"}},
	{download.Torrent{Hash: "a8", Name: "Finita", State: download.StatePaused, Detail: "seeding done", Progress: 1}, "semina conclusa", "done", []string{"completati"}},
	{download.Torrent{Hash: "a9", Name: "Mancanti", State: download.StateError, Detail: "missing files", Progress: 1}, "file mancanti", "err", []string{"errore"}},
	{download.Torrent{Hash: "a10", Name: "Disco", State: download.StateError, Detail: "write failed", Progress: .4}, "scrittura non riuscita", "err", []string{"errore"}},
	{download.Torrent{Hash: "a12", Name: "Assente", State: download.StateError, Detail: "disk missing", Progress: 0}, "disco dei download assente", "err", []string{"errore"}},
	{download.Torrent{Hash: "a11", Name: "Giudizio", State: download.StateError, Detail: "check failed", Progress: 0}, "controllo non riuscito: usa Ricontrolla", "err", []string{"errore"}},
	{download.Torrent{Hash: "b1", Name: "Guasto", State: download.StateError, Detail: "boom", Progress: .2}, "errore", "err", []string{"errore"}},
}

func items(ts ...download.Torrent) []DownloadItem {
	out := make([]DownloadItem, len(ts))
	for i, t := range ts {
		out[i] = DownloadItem{T: t}
	}
	return out
}

func TestDownloadStatesAndFilters(t *testing.T) {
	t.Parallel()
	var all []download.Torrent
	want := map[string][]string{"tutti": nil}
	for _, c := range oneOfEach {
		if text, class := DownloadStateText(c.t); text != c.state || class != c.class {
			t.Errorf("%s: state %q (%s), want %q (%s)", c.t.Name, text, class, c.state, c.class)
		}
		all = append(all, c.t)
		want["tutti"] = append(want["tutti"], c.t.Hash)
		for _, f := range c.filters {
			want[f] = append(want[f], c.t.Hash)
		}
	}
	now := time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC)
	for _, f := range DownloadFilters {
		p := Downloads(DownloadsInput{Items: items(all...), Filter: f.Key, Sort: "nome", Now: now})
		var got []string
		for _, r := range p.Rows {
			got = append(got, r.Hash)
		}
		slices.Sort(got)
		w := slices.Clone(want[f.Key])
		slices.Sort(w)
		if !slices.Equal(got, w) {
			t.Errorf("filter %s: rows %v, want %v", f.Key, got, w)
		}
		for _, c := range p.Counts {
			if c.N != len(want[c.Key]) {
				t.Errorf("filter %s: count of %s = %d, want %d", f.Key, c.Key, c.N, len(want[c.Key]))
			}
			if c.Current != (c.Key == f.Key) {
				t.Errorf("filter %s: %s current = %v", f.Key, c.Key, c.Current)
			}
		}
	}
	if p := Downloads(DownloadsInput{Items: items(all...), Filter: "boh", Now: now}); p.Filter != "tutti" || len(p.Rows) != len(all) {
		t.Errorf("unknown filter: %s with %d rows, want tutti with all", p.Filter, len(p.Rows))
	}
}

func TestDownloadSearchAndEmpty(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC)
	ts := items(download.Torrent{Hash: "1", Name: "Il.Nome.Della.Rosa.1986", State: download.StateActive, Progress: .5},
		download.Torrent{Hash: "2", Name: "Debian DVD", State: download.StateActive, Progress: 1})
	p := Downloads(DownloadsInput{Items: ts, Query: "  ROSA ", Now: now})
	if len(p.Rows) != 1 || p.Rows[0].Hash != "1" || p.Query != "ROSA" || p.Empty != "" {
		t.Errorf("search: %+v", p)
	}
	for _, c := range []struct {
		in   DownloadsInput
		want string
	}{
		{DownloadsInput{Now: now}, "Nessun torrent. Aggiungine uno con «Aggiungi torrent»."},
		{DownloadsInput{Items: ts, Query: "matrix", Now: now}, "Nessun torrent con «matrix» nel nome."},
		{DownloadsInput{Items: ts, Filter: "errore", Now: now}, "Nessun torrent in questo filtro."},
	} {
		if p := Downloads(c.in); len(p.Rows) != 0 || p.Empty != c.want {
			t.Errorf("empty = %q, want %q", p.Empty, c.want)
		}
	}
}

func TestDownloadSort(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC)
	ts := items(
		download.Torrent{Hash: "c", Name: "Charlie", Size: 300, State: download.StateActive, Progress: .2, ETA: 600, AddedAt: now.Add(-3 * time.Hour)},
		download.Torrent{Hash: "a", Name: "alfa", Size: 100, State: download.StateError, Progress: .5, AddedAt: now.Add(-1 * time.Hour)},
		download.Torrent{Hash: "b", Name: "Bravo", Size: 100, State: download.StateActive, Progress: 1, AddedAt: now.Add(-2 * time.Hour)},
		download.Torrent{Hash: "d", Name: "delta", Size: 200, State: download.StateStalled, Progress: .1, AddedAt: now.Add(-1 * time.Hour)},
	)
	order := func(in DownloadsInput) string {
		in.Items, in.Now = slices.Clone(ts), now
		var s string
		for _, r := range Downloads(in).Rows {
			s += r.Hash
		}
		return s
	}
	for _, c := range []struct {
		sort string
		desc bool
		want string
	}{
		{"", false, "adbc"}, // by date added, latest first; the same date by name
		{"aggiunto", false, "cbad"},
		{"nome", false, "abcd"}, // any case
		{"nome", true, "dcba"},
		{"dimensione", false, "abdc"}, // the same size by name
		{"dimensione", true, "cdab"},  // reversed, the same size still by name
		{"stato", false, "adcb"},      // error, stalled, downloading, seeding
		{"eta", false, "cbad"},        // known, complete, then unknown
	} {
		if got := order(DownloadsInput{Sort: c.sort, Desc: c.desc}); got != c.want {
			t.Errorf("sort %q desc %v = %s, want %s", c.sort, c.desc, got, c.want)
		}
	}
}

func TestDownloadRowWords(t *testing.T) {
	rome := inRome(t)
	now := time.Date(2026, 11, 15, 18, 30, 0, 0, rome)
	for _, c := range []struct {
		name string
		it   DownloadItem
		want DownloadRow
	}{
		{"downloading, of a request", DownloadItem{T: download.Torrent{Hash: "h", Name: "Film", Size: 3_990_000_000, Progress: .4237, State: download.StateActive,
			DLSpeed: 12_400_000, UpSpeed: 0, ETA: 8040, NumSeeds: 3, NumPeers: 12, Ratio: .123, Role: download.RoleManaged, AddedAt: now.Add(-time.Hour)}, RequestTitle: "Il nome della rosa (1986)"},
			DownloadRow{Hash: "h", Name: "Film", Size: "3,71 GiB", Pct: 42, Progress: "42,3%", State: "in download", Class: "dl", Down: "11,8 MiB/s", ETA: "2 h 14 min",
				Peers: "3 / 12", Ratio: "0,12", Added: "oggi 17:30", Note: "richiesta: Il nome della rosa (1986)", Line: "↓ 11,8 MiB/s · 2 h 14 min · 3,71 GiB", Acts: "pausa ricontrolla"}},
		{"seeding, by hand", DownloadItem{T: download.Torrent{Hash: "h", Name: "Debian", Size: 420_000_000, Progress: 1, State: download.StateActive, UpSpeed: 812_000,
			Ratio: 1.5, Role: download.RoleManual, AddedAt: time.Date(2026, 11, 14, 9, 5, 0, 0, rome)}},
			DownloadRow{Hash: "h", Name: "Debian", Size: "400 MiB", Pct: 100, Progress: "100%", State: "in semina", Class: "seed", Up: "792 KiB/s",
				Peers: "0 / 0", Ratio: "1,5", Added: "ieri 09:05", Note: "aggiunto a mano", Line: "↑ 792 KiB/s · rapporto 1,5 · 400 MiB", Acts: "pausa ricontrolla"}},
		{"retiring", DownloadItem{T: download.Torrent{Hash: "h", Name: "Vecchio", Size: 64_500_000, Progress: 1, State: download.StateActive, Ratio: .4,
			Role: download.RoleRetiring, AddedAt: time.Date(2026, 3, 3, 8, 0, 0, 0, rome)}},
			DownloadRow{Hash: "h", Name: "Vecchio", Size: "61,5 MiB", Pct: 100, Progress: "100%", State: "in condivisione", StateNote: "in semina fino al minimo", Class: "seed",
				Peers: "0 / 0", Ratio: "0,4", Added: "3 mar 2026", Note: "semina fino al minimo di rapporto, poi si toglie da solo con i file",
				Line: "↑ 0 B/s · rapporto 0,4 · 61,5 MiB", Acts: "pausa ricontrolla"}},
		{"metadata", DownloadItem{T: download.Torrent{Hash: "h", Name: "Magnet", State: download.StateMeta, NumPeers: 1, AddedAt: time.Date(2025, 12, 31, 23, 0, 0, 0, rome)}},
			DownloadRow{Hash: "h", Name: "Magnet", Size: "—", Progress: "0%", State: "cerca i metadati", Class: "meta", ETA: "",
				Peers: "0 / 1", Ratio: "0", Added: "31 dic 2025", Line: "1 peer collegato", Acts: "pausa"}},
		{"paused", DownloadItem{T: download.Torrent{Hash: "h", Name: "P", Size: 1000, Progress: .9999, State: download.StatePaused}},
			DownloadRow{Hash: "h", Name: "P", Size: "1000 B", Pct: 99, Progress: "99,9%", State: "in pausa", Class: "pause",
				Peers: "0 / 0", Ratio: "0", Added: "—", Line: "99,9% · 1000 B", Acts: "riprendi ricontrolla"}},
		{"stalled, no time left known", DownloadItem{T: download.Torrent{Hash: "h", Name: "S", Size: 999, Progress: .5, State: download.StateStalled}},
			DownloadRow{Hash: "h", Name: "S", Size: "999 B", Pct: 50, Progress: "50,0%", State: "in stallo", Class: "stall", ETA: "∞",
				Peers: "0 / 0", Ratio: "0", Added: "—", Line: "↓ 0 B/s · ∞ · 999 B", Acts: "pausa ricontrolla"}},
		{"missing files", DownloadItem{T: download.Torrent{Hash: "h", Name: "M", Size: 2e6, Progress: 1, State: download.StateError, Detail: "missing files"}},
			DownloadRow{Hash: "h", Name: "M", Size: "1,9 MiB", Pct: 100, Progress: "100%", State: "file mancanti", Class: "err",
				Peers: "0 / 0", Ratio: "0", Added: "—", Line: "100% · 1,9 MiB", Acts: "ricontrolla riscarica"}},
		{"retiring, missing files", DownloadItem{T: download.Torrent{Hash: "h", Name: "M", Size: 2e6, Progress: 1, State: download.StateError, Detail: "missing files", Role: download.RoleRetiring}},
			DownloadRow{Hash: "h", Name: "M", Size: "1,9 MiB", Pct: 100, Progress: "100%", State: "file mancanti", Class: "err", Note: "di una richiesta eliminata: è fermo e non semina",
				Peers: "0 / 0", Ratio: "0", Added: "—", Line: "100% · 1,9 MiB", Acts: "ricontrolla riscarica"}},
		{"disk missing", DownloadItem{T: download.Torrent{Hash: "h", Name: "D", Size: 2e6, State: download.StateError, Detail: "disk missing"}},
			DownloadRow{Hash: "h", Name: "D", Size: "1,9 MiB", Progress: "0%", State: "disco dei download assente", Class: "err",
				Peers: "0 / 0", Ratio: "0", Added: "—", Line: "0% · 1,9 MiB"}},
		{"write failed", DownloadItem{T: download.Torrent{Hash: "h", Name: "W", Size: 2e6, Progress: .5, State: download.StateError, Detail: "write failed"}},
			DownloadRow{Hash: "h", Name: "W", Size: "1,9 MiB", Pct: 50, Progress: "50,0%", State: "scrittura non riuscita", Class: "err",
				Peers: "0 / 0", Ratio: "0", Added: "—", Line: "50,0% · 1,9 MiB", Acts: "ricontrolla riscarica"}},
		{"seeding done", DownloadItem{T: download.Torrent{Hash: "h", Name: "D", Size: 5e6, Progress: 1, State: download.StatePaused, Detail: "seeding done", Ratio: 2}},
			DownloadRow{Hash: "h", Name: "D", Size: "4,7 MiB", Pct: 100, Progress: "100%", State: "semina conclusa", Class: "done",
				Peers: "0 / 0", Ratio: "2", Added: "—", Line: "rapporto 2 · 4,7 MiB", Acts: "pausa riprendi ricontrolla"}},
	} {
		if got := downloadRow(c.it, now); got != c.want {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

func TestThousands(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1.000", 1248: "1.248", 1234567: "1.234.567"} {
		if got := thousands(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

func TestDownloadTotals(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC)
	ts := items(
		download.Torrent{Hash: "1", State: download.StateActive, Progress: .5, DLSpeed: 12_400_000, UpSpeed: 200_000, NumPeers: 30},
		download.Torrent{Hash: "2", State: download.StateStalled, Progress: .5, NumPeers: 1},
		download.Torrent{Hash: "3", State: download.StateQueued},
		download.Torrent{Hash: "4", State: download.StateActive, Progress: 1, UpSpeed: 1_000_000, NumPeers: 27},
	)
	p := Downloads(DownloadsInput{Items: ts, MaxActive: 2, Now: now})
	want := DownloadTotals{Down: "11,8 MiB/s", Up: "1,1 MiB/s", Conns: "58 connessioni", Active: "2 in download · 1 in coda (al massimo 2)", ConnCount: "58", Load: "2 attivi, 1 in coda"}
	if p.Totals != want {
		t.Errorf("totals = %+v\nwant     %+v", p.Totals, want)
	}
	if p.Next != DownloadsFast {
		t.Errorf("with data moving: next %d, want %d", p.Next, DownloadsFast)
	}

	p = Downloads(DownloadsInput{Items: items(download.Torrent{Hash: "1", State: download.StatePaused, NumPeers: 1}), Now: now})
	want = DownloadTotals{Down: "0 B/s", Up: "0 B/s", Conns: "1 connessione", Active: "0 in download · nessuna coda", ConnCount: "1", Load: "0 attivi, nessuna coda"}
	if p.Totals != want || p.Next != DownloadsSlow {
		t.Errorf("still: totals %+v next %d\nwant          %+v next %d", p.Totals, p.Next, want, DownloadsSlow)
	}

	// The brake: shown for 45 s after it was last on, with how many times in
	// the last minute (at least the one that put it on).
	for _, c := range []struct {
		ago    time.Duration
		times  int
		braked bool
		text   string
	}{
		{10 * time.Second, 7, true, "Il freno ha stretto 7 volte nell'ultimo minuto"},
		{BrakeShownFor - time.Second, 0, true, "Il freno ha stretto 1 volta nell'ultimo minuto"},
		{BrakeShownFor, 3, false, ""},
	} {
		p := Downloads(DownloadsInput{Brake: Brake{LastOn: now.Add(-c.ago), LastMinute: c.times}, Now: now})
		if p.Totals.Braked != c.braked || !strings.HasPrefix(p.Totals.BrakeText, c.text) || (c.text == "" && p.Totals.BrakeText != "") {
			t.Errorf("brake %v ago, %d times: %v %q, want %v %q…", c.ago, c.times, p.Totals.Braked, p.Totals.BrakeText, c.braked, c.text)
		}
	}
	if p := Downloads(DownloadsInput{Now: now}); p.Totals.Braked {
		t.Error("brake never on: shown")
	}
	// The second half says why: the disk (also for a reason not known), the
	// memory, the checks.
	for reason, want := range map[string]string{
		"":       "il disco scrive più lentamente di quanto arriva dalla rete, e i download rallentano finché non recupera.",
		"disk":   "il disco scrive più lentamente di quanto arriva dalla rete, e i download rallentano finché non recupera.",
		"other":  "il disco scrive più lentamente di quanto arriva dalla rete, e i download rallentano finché non recupera.",
		"memory": "la memoria è vicina al tetto, e i download rallentano finché non scende.",
		"checks": "i controlli dei pezzi sono indietro rispetto a quanto arriva dalla rete, e i download rallentano finché non recuperano.",
	} {
		p := Downloads(DownloadsInput{Brake: Brake{LastOn: now.Add(-time.Second), LastMinute: 2, Reason: reason}, Now: now})
		if got := p.Totals.BrakeText; got != "Il freno ha stretto 2 volte nell'ultimo minuto: "+want {
			t.Errorf("brake for %q: %q", reason, got)
		}
	}
}

// Sizes and progress keep their decimal ("2,0 MiB", "50,0%"): the columns
// keep their width while the numbers change.
func TestDownloadNumbersInItalian(t *testing.T) {
	t.Parallel()
	for n, want := range map[int64]string{0: "0 B", -5: "0 B", 999: "999 B", 1000: "1000 B", 1023: "1023 B", 1024: "1 KiB", 812_345: "793 KiB", 1_000_000: "976 KiB", 1 << 20: "1,0 MiB",
		64_590_000: "61,5 MiB", 99_999_999: "95,3 MiB", 100_000_000: "95,3 MiB", 420_900_000: "401 MiB", 3_999_999_999: "3,72 GiB", 1 << 30: "1,00 GiB", 4_510_000_000_000: "4,10 TiB"} {
		if got := BytesText(n); got != want {
			t.Errorf("BytesText(%d) = %q, want %q", n, got, want)
		}
	}
	for p, want := range map[float64]string{0: "0%", -1: "0%", .0001: "0,0%", .5: "50,0%", .4237: "42,3%", .9999: "99,9%", .99999: "99,9%", 1: "100%", 1.2: "100%"} {
		if got := ProgressText(p); got != want {
			t.Errorf("ProgressText(%v) = %q, want %q", p, got, want)
		}
	}
	for _, c := range []struct {
		sec    int64
		wanted bool
		want   string
	}{
		{0, true, "∞"}, {-1, false, ""}, {45, true, "45 s"}, {89, true, "1 min"}, {90, true, "2 min"}, {3599, true, "60 min"},
		{3600, true, "1 h"}, {8040, true, "2 h 14 min"}, {7199, true, "2 h"}, {86399, true, "24 h"}, {3 * 86400, true, "3 g"},
		{100 * 86400, true, "∞"},
	} {
		if got := ETAShort(c.sec, c.wanted); got != c.want {
			t.Errorf("ETAShort(%d, %v) = %q, want %q", c.sec, c.wanted, got, c.want)
		}
	}
}

// The dates of the list in Italian, by the local day, also across the
// change of the hour (25 October 2026 has 25 hours in Rome).
func TestDownloadDates(t *testing.T) {
	rome := inRome(t)
	for _, c := range []struct {
		t, now time.Time
		want   string
	}{
		{time.Time{}, time.Date(2026, 11, 15, 18, 0, 0, 0, rome), "—"},
		{time.Date(2026, 11, 15, 0, 1, 0, 0, rome), time.Date(2026, 11, 15, 23, 59, 0, 0, rome), "oggi 00:01"},
		{time.Date(2026, 11, 14, 23, 59, 0, 0, rome), time.Date(2026, 11, 15, 0, 1, 0, 0, rome), "ieri 23:59"},
		{time.Date(2026, 11, 13, 23, 59, 0, 0, rome), time.Date(2026, 11, 15, 0, 1, 0, 0, rome), "13 nov 23:59"},
		{time.Date(2026, 10, 25, 0, 10, 0, 0, rome), time.Date(2026, 10, 26, 0, 30, 0, 0, rome), "ieri 00:10"},
		{time.Date(2026, 3, 28, 23, 30, 0, 0, rome), time.Date(2026, 3, 29, 23, 30, 0, 0, rome), "ieri 23:30"},
		{time.Date(2025, 12, 31, 23, 0, 0, 0, rome), time.Date(2026, 1, 1, 10, 0, 0, 0, rome), "ieri 23:00"},
		// The year in the place of the hour only more than six months away (message 616).
		{time.Date(2025, 12, 30, 23, 0, 0, 0, rome), time.Date(2026, 1, 1, 10, 0, 0, 0, rome), "30 dic 23:00"},
		{time.Date(2026, 5, 15, 18, 0, 0, 0, rome), time.Date(2026, 11, 15, 18, 0, 0, 0, rome), "15 mag 18:00"},
		{time.Date(2026, 5, 15, 17, 59, 0, 0, rome), time.Date(2026, 11, 15, 18, 0, 0, 0, rome), "15 mag 2026"},
		{time.Date(2025, 9, 10, 8, 5, 0, 0, rome), time.Date(2026, 3, 1, 10, 0, 0, 0, rome), "10 set 08:05"},
		{time.Date(2025, 8, 10, 8, 5, 0, 0, rome), time.Date(2026, 3, 1, 10, 0, 0, 0, rome), "10 ago 2025"},
		{time.Date(2026, 11, 15, 17, 0, 0, 0, time.UTC), time.Date(2026, 11, 15, 23, 30, 0, 0, rome), "oggi 18:00"}, // in the local zone
	} {
		if got := DateText(c.t, c.now); got != c.want {
			t.Errorf("DateText(%v, %v) = %q, want %q", c.t, c.now, got, c.want)
		}
	}
}
