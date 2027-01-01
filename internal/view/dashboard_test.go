package view

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/integrated"
)

func TestSpanText(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second: "meno di 0,1 s", 0: "meno di 0,1 s", 49 * time.Millisecond: "meno di 0,1 s", 50 * time.Millisecond: "0,1 s",
		3400 * time.Millisecond: "3,4 s", 59949 * time.Millisecond: "59,9 s", 59950 * time.Millisecond: "1 min", 60 * time.Second: "1 min",
		125 * time.Second: "2 min 5 s", time.Hour - time.Second: "59 min 59 s", time.Hour + 12*time.Minute + 40*time.Second: "1 h 12 min",
		24 * time.Hour: "1 g", 52 * time.Hour: "2 g 4 h",
	} {
		if got := SpanText(d); got != want {
			t.Errorf("SpanText(%v) = %q, want %q", d, got, want)
		}
	}
}

func at(day, hour, min int) time.Time { return time.Date(2026, 12, day, hour, min, 0, 0, time.Local) }

func TestUptimeFact(t *testing.T) {
	now := at(29, 18, 40)
	for _, c := range []struct {
		start       time.Time
		value, note string
	}{
		{at(27, 14, 2), "2 g 4 h", "dal 27/12 alle 14:02"},
		{at(29, 17, 30), "1 h 10 min", "da oggi alle 17:30"},
		{now.Add(-59 * time.Second), "meno di un minuto", "da oggi alle 18:39"},
		{now.Add(-61 * time.Second), "1 min", "da oggi alle 18:38"},
		{now.Add(time.Hour), "meno di un minuto", "da oggi alle 19:40"}, // the clock went back
		{now.AddDate(-1, 0, 0), "365 g", "dal 29/12/2025 alle 18:40"},
	} {
		if f := UptimeFact(Boot{Started: c.start}, now); f.Value != c.value || f.Note != c.note {
			t.Errorf("since %v: %+v, want %q, %q", c.start, f, c.value, c.note)
		}
	}
}

func TestRestartFact(t *testing.T) {
	const s = time.Second
	for _, c := range []struct {
		name        string
		b           Boot
		engineUp    bool
		value, note string
	}{
		{"clean", Boot{Off: 2800 * time.Millisecond, OffKnown: true, Ready: 600 * time.Millisecond}, true, "3,4 s", "ferma 2,8 s, pronta in 0,6 s"},
		{"the sum of what is shown", Boot{Off: 2760 * time.Millisecond, OffKnown: true, Ready: 560 * time.Millisecond}, true, "3,4 s", "ferma 2,8 s, pronta in 0,6 s"},
		{"over the minute", Boot{Off: 123 * s, OffKnown: true, Ready: 2 * s}, true, "2 min 5 s", "ferma 2 min 3 s, pronta in 2,0 s"},
		{"another version since", Boot{Changed: true, Ready: 600 * time.Millisecond}, true, "non si sa", "i dati sono cambiati dopo l'ultima chiusura, pronta in 0,6 s"},
		{"not clean", Boot{Ready: 600 * time.Millisecond}, true, "non si sa", "l'ultima volta non si è chiusa bene, pronta in 0,6 s"},
		{"the first", Boot{First: true, Ready: 600 * time.Millisecond}, true, "non si sa", "si misura dal prossimo, pronta in 0,6 s"},
		{"the engine did not start", Boot{Off: 2 * s, OffKnown: true, Ready: 600 * time.Millisecond, EngineDown: true}, false, "2,6 s", "ferma 2,0 s, la pagina pronta in 0,6 s, il motore non è partito"},
		{"the engine came later", Boot{Off: 2 * s, OffKnown: true, Ready: 600 * time.Millisecond, EngineDown: true}, true, "2,6 s", "ferma 2,0 s, la pagina pronta in 0,6 s, il motore partito più tardi"},
		{"the engine fell after", Boot{Off: 2 * s, OffKnown: true, Ready: 600 * time.Millisecond}, false, "2,6 s", "ferma 2,0 s, pronta in 0,6 s"},
	} {
		if f := RestartFact(c.b, c.engineUp); f.Value != c.value || f.Note != c.note {
			t.Errorf("%s: %q, %q, want %q, %q", c.name, f.Value, f.Note, c.value, c.note)
		}
	}
}

func TestSpaceAndTorrentsFacts(t *testing.T) {
	const gib = 1 << 30
	if f := SpaceFact(DiskSpace{Free: 212 * gib, Used: 268 * gib}); f.Value != "212,00 GiB" || f.Bar != 56 || f.Note != "56% occupato, su 480,00 GiB" {
		t.Errorf("space: %+v", f)
	}
	if f := SpaceFact(DiskSpace{}); f.Bar != -1 {
		t.Errorf("a disk of nothing has a bar: %+v", f)
	}
	item := func(p float64, st download.State) DownloadItem {
		return DownloadItem{T: download.Torrent{Progress: p, State: st}}
	}
	items := []DownloadItem{item(.2, download.StateActive), item(.5, download.StateStalled), item(1, download.StateActive), item(1, download.StatePaused), item(0, download.StateQueued)}
	if f := TorrentsFact(items); f.Value != "5" || f.Note != "2 in download, 1 in semina, 2 fermi" {
		t.Errorf("torrents: %+v", f)
	}
	if f := TorrentsFact(nil); f.Value != "0" || f.Note != "0 in download, 0 in semina" {
		t.Errorf("no torrents: %+v", f)
	}
}

func TestPortState(t *testing.T) {
	now := at(29, 18, 40)
	for want, st := range map[string]*EngineStats{
		"":                             nil,
		"porta 36001 (TCP+uTP) aperta": {Port: 36001, UTP: true, LastIncoming: now.Add(-time.Minute)},
		"porta 36001 (TCP): da fuori in IPv4 non è ancora entrato nessuno":   {Port: 36001},
		"porta 36001 (TCP): da fuori in IPv4 nessuno negli ultimi 10 minuti": {Port: 36001, LastIncoming: now.Add(-time.Hour)},
	} {
		if got := PortState(st, now); got != want {
			t.Errorf("PortState = %q, want %q", got, want)
		}
	}
}

func TestMomentText(t *testing.T) {
	now := at(30, 18, 40)
	for want, tm := range map[string]time.Time{
		"alle 21:10": at(30, 21, 10), "domani alle 09:00": at(31, 9, 0), "ieri alle 23:59": at(29, 23, 59),
		"il 28/12 alle 09:00": at(28, 9, 0), "il 01/01/2027 alle 09:00": at(32, 9, 0),
	} {
		if got := MomentText(tm, now); got != want {
			t.Errorf("MomentText = %q, want %q", got, want)
		}
	}
}

// The judgment, case by case.
func TestJudgeHealth(t *testing.T) {
	now := at(29, 18, 40)
	ok := func(name string) Connection { return Connection{Name: name, Status: "ok", Facts: []string{"x"}} }
	off := func(name string) Connection { return Connection{Name: name, Status: "off", Detail: "non usato"} }
	bad := func(name, why string) Connection { return Connection{Name: name, Status: "bad", Detail: why} }
	good, failed := &Round{At: now, Summary: "2 download seguiti"}, func(why string) *Round { return &Round{At: now, Summary: why, Failed: true} }
	all := []Connection{ok("TMDB"), ok(EngineCheck), ok("Solver"), ok(IndexersCheck), ok(CatalogCheck), off("Prowlarr"), off("qBittorrent")}
	with := func(c Connection) []Connection {
		out := append([]Connection(nil), all...)
		for i := range out {
			if out[i].Name == c.Name {
				out[i] = c
			}
		}
		return out
	}
	for _, c := range []struct {
		name  string
		in    HealthInput
		title string
		line  string
		want  []Problem
	}{
		{"all well", HealthInput{Connections: all, Monitor: good, Scheduler: good}, "Tutto a posto", "4 connessioni su 4 rispondono, motore acceso.", nil},
		{"no round yet", HealthInput{Connections: all}, "Tutto a posto", "4 connessioni su 4 rispondono, motore acceso.", nil},
		{"nothing set up", HealthInput{Connections: []Connection{off("TMDB"), off("qBittorrent")}}, "Tutto a posto", "Nessuna connessione configurata.", nil},
		{"one of the services", HealthInput{Connections: with(bad("TMDB", "TMDB non risponde")), Monitor: good}, "Una cosa da guardare", "3 connessioni su 4 rispondono, motore acceso.",
			[]Problem{{What: "", Why: "TMDB non risponde"}}},
		{"the engine down", HealthInput{Connections: with(bad(EngineCheck, "Motore torrent non avviato: serve un riavvio del servizio"))}, "Una cosa da guardare", "3 connessioni su 4 rispondono.",
			[]Problem{{What: "", Why: "Motore torrent non avviato: serve un riavvio del servizio"}}},
		{"the same thing said by the round too", HealthInput{Connections: with(bad("TMDB", "TMDB non risponde.")), Scheduler: failed("TMDB non risponde")}, "Una cosa da guardare",
			"3 connessioni su 4 rispondono, motore acceso.", []Problem{{What: "", Why: "TMDB non risponde."}}},
		{"the catalog", HealthInput{Connections: with(bad(CatalogCheck, "controllato ieri: non riuscito"))}, "Una cosa da guardare", "3 connessioni su 4 rispondono, motore acceso.",
			[]Problem{{What: CatalogCheck, Why: "controllato ieri: non riuscito"}}},
		{"the disk", HealthInput{Connections: all, Disk: "non risponde"}, "Una cosa da guardare", "4 connessioni su 4 rispondono, motore acceso.", []Problem{{What: "Disco dei download", Why: "non risponde"}}},
		{"three", HealthInput{Connections: with(bad("Solver", "Solver non risponde")), Disk: "non risponde", Monitor: failed("Il database è occupato"), Scheduler: good}, "3 cose da guardare",
			"3 connessioni su 4 rispondono, motore acceso.", []Problem{{What: "", Why: "Solver non risponde"}, {What: "Disco dei download", Why: "non risponde"}, {What: "Ultimo giro dei download, alle 18:40", Why: "Il database è occupato"}}},
		{"one answers", HealthInput{Connections: []Connection{ok("TMDB"), bad("qBittorrent", "qBittorrent non risponde")}}, "Una cosa da guardare", "1 connessione su 2 risponde.", []Problem{{What: "", Why: "qBittorrent non risponde"}}},
		{"none answers", HealthInput{Connections: []Connection{bad("TMDB", "a"), bad("qBittorrent", "b")}}, "2 cose da guardare", "Nessuna delle 2 connessioni risponde.", []Problem{{What: "TMDB", Why: "a"}, {What: "qBittorrent", Why: "b"}}},
	} {
		c.in.Now = now
		h := JudgeHealth(c.in)
		if h.Title != c.title || h.Line != c.line || !reflect.DeepEqual(h.Problems, c.want) || h.OK != (len(c.want) == 0) {
			t.Errorf("%s: %+v, want %q, %q, %+v", c.name, h, c.title, c.line, c.want)
		}
	}
}

// A fact a line: the port of the engine after what it is and its torrents, before
// the brake; the catalog with the indexers.
func TestConnectionTiles(t *testing.T) {
	ok := func(name string, facts ...string) Connection {
		return Connection{Name: name, Status: "ok", Facts: facts}
	}
	bad := func(name, why string) Connection { return Connection{Name: name, Status: "bad", Detail: why} }
	const port = "porta 36001 (TCP) aperta"
	got := ConnectionTiles([]Connection{ok("TMDB", "token valido"), ok(EngineCheck, "motore integrato", "3 torrent", "download frenati", "freno scattato 2 volte"), ok("Solver"),
		ok(IndexersCheck, "6 attivi su 6", "2 in errore"), ok(CatalogCheck, "catalogo aggiornato", "controllato alle 10:00"), bad("Prowlarr", "Prowlarr non risponde"), {Name: "qBittorrent", Status: "off", Detail: "non usato"}}, port)
	want := []ConnectionTile{
		{"TMDB", "ok", "risponde", []string{"token valido"}},
		{EngineCheck, "ok", "acceso", []string{"motore integrato", "3 torrent", port, "download frenati", "freno scattato 2 volte"}},
		{"Solver", "ok", "risponde", nil},
		{IndexersCheck, "ok", "in uso", []string{"6 attivi su 6", "2 in errore", "catalogo aggiornato", "controllato alle 10:00"}},
		{"Prowlarr", "bad", "non risponde", []string{"Prowlarr non risponde"}},
		{"qBittorrent", "off", "non usato", nil},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tiles = %+v", got)
	}
	if ix := ConnectionTiles([]Connection{ok(IndexersCheck, "6 attivi su 6"), bad(CatalogCheck, "non riuscito")}, "")[0]; ix.Status != "bad" || ix.State != "da guardare" || strings.Join(ix.Lines, "|") != "6 attivi su 6|catalogo: non riuscito" {
		t.Errorf("the check of the catalog failed: %+v", ix)
	}
	if down := ConnectionTiles([]Connection{bad(EngineCheck, "giù")}, port)[0]; down.State != "fermo" || strings.Contains(strings.Join(down.Lines, ""), "porta") {
		t.Errorf("the engine down: %+v", down)
	}
}

// The memory in use: a bar and a part of the limit, no bar without a limit,
// never over the end of the bar.
func TestMemoryFact(t *testing.T) {
	const mib = 1 << 20
	for _, c := range []struct {
		m     MemoryUse
		value string
		note  string
		bar   int
	}{
		{MemoryUse{412 * mib, 1024 * mib}, "412 MiB", "40% di 1,00 GiB", 40},
		{MemoryUse{412 * mib, 0}, "412 MiB", "nessun limite", -1},
		{MemoryUse{600 * mib, 512 * mib}, "600 MiB", "117% di 512 MiB", 100},
	} {
		if got := MemoryFact(c.m); got != (Fact{"Memoria", c.value, c.note, c.bar}) {
			t.Errorf("%+v: %+v", c.m, got)
		}
	}
}

// Only the space between a number and its unit does not break.
func TestKeepUnits(t *testing.T) {
	for in, want := range map[string]string{
		"0 B": "0~B", "58% occupato, su 461,19 GiB": "58% occupato, su 461,19~GiB", "11 h 49 min": "11~h 49~min", "ferma 0,6 s, pronta in 0,8 s": "ferma 0,6~s, pronta in 0,8~s",
		"40000 KiB/s": "40000~KiB/s", "ogni 5 minuti": "ogni 5~minuti", "2 g 4 h": "2~g 4~h", "36 torrent": "36 torrent", "7 su 7": "7 su 7", "3 stagioni": "3 stagioni", "2 minigonne": "2 minigonne",
	} {
		if got := strings.ReplaceAll(KeepUnits(in), "\u00a0", "~"); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// Stato says of the catalog a fact a line, with the time as it is said.
func TestCatalogFacts(t *testing.T) {
	now := at(29, 18, 40)
	checked := integrated.CatalogState{CheckedAt: at(28, 21, 57)}
	for _, c := range []struct {
		st      integrated.CatalogState
		waiting int
		want    string
	}{
		{checked, 0, "catalogo aggiornato|controllato ieri alle 21:57"},
		{checked, 1, "1 aggiornamento in attesa|controllato ieri alle 21:57"},
		{checked, 3, "3 aggiornamenti in attesa|controllato ieri alle 21:57"},
		{integrated.CatalogState{}, 0, "catalogo non ancora controllato"},
	} {
		if got, failed := CatalogFacts(c.st, c.waiting, now); failed || strings.Join(got, "|") != c.want {
			t.Errorf("%+v, %d: %v (failed %v), want %s", c.st, c.waiting, got, failed, c.want)
		}
	}
	bad := checked
	bad.Error = "Get http://utente:gettone@192.0.2.1: giù"
	if got, failed := CatalogFacts(bad, 0, now); !failed || len(got) != 1 || got[0] != CatalogFailedText(bad) {
		t.Errorf("failed: %v, %v", got, failed)
	}
}
