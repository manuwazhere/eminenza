package view

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The checks the Status page treats in a way of their own.
const (
	EngineCheck   = "Motore torrent"
	IndexersCheck = "Indexer"
	CatalogCheck  = "Catalogo" // of the definitions: shown with the indexers
)

// SearchDownText is the detail of a check that finds no service of the
// searches: the same error that keeps the rounds from running (NoRounds).
const SearchDownText = "il servizio di ricerca non è disponibile (vedi il log all'avvio)"

// Boot is the start of this process and the stop before it (app.Restart).
type Boot struct {
	Started time.Time
	// Off is from the end of the last clean stop to the start; OffKnown is
	// false when nobody knows: a stop that was not clean, a file that cannot
	// be read, a clock that went back. First: there was no file at all, so
	// this is the first start that measures.
	// Changed: the data were written after that stop, by a command or by a
	// version that does not measure.
	Off      time.Duration
	OffKnown bool
	First    bool
	Changed  bool
	// Ready is from the start to when the page answers, the start of the
	// engine included; 0: not yet. EngineDown: the engine was not up then.
	Ready      time.Duration
	EngineDown bool
}

// Fact is one of the big numbers at the top of the Status page.
type Fact struct {
	Name, Value, Note string
	// Bar is how full the bar under the value is, 0 to 100; -1: no bar.
	Bar int
}

// tenths rounds as SpanText writes, so that a sum is that of what is shown.
func tenths(d time.Duration) time.Duration {
	if d < time.Minute {
		return d.Round(100 * time.Millisecond)
	}
	return d.Round(time.Second)
}

// SpanText is a duration in Italian: "3,4 s", "2 min 5 s", "1 h 12 min",
// "2 g 4 h".
func SpanText(d time.Duration) string {
	if d = tenths(max(d, 0)); d < time.Minute {
		if d == 0 {
			return "meno di 0,1 s"
		}
		return oneDecimal(d.Seconds()) + " s"
	}
	return twoUnits(d)
}

// twoUnits is a duration from a minute up with its two largest units, the
// second one only when it is not 0, rounded down.
func twoUnits(d time.Duration) string {
	const day = 24 * time.Hour
	two := func(a time.Duration, an string, b time.Duration, bn string) string {
		text := fmt.Sprintf("%d %s", d/a, an)
		if n := d % a / b; n > 0 {
			text += fmt.Sprintf(" %d %s", n, bn)
		}
		return text
	}
	switch {
	case d < time.Hour:
		return two(time.Minute, "min", time.Second, "s")
	case d < day:
		return two(time.Hour, "h", time.Minute, "min")
	}
	return two(day, "g", time.Hour, "h")
}

// UptimeFact is how long the app has been on, and since when.
func UptimeFact(b Boot, now time.Time) Fact {
	f := Fact{Name: "Accesa da", Value: "meno di un minuto", Bar: -1}
	if up := now.Sub(b.Started).Truncate(time.Minute); up >= time.Minute {
		f.Value = twoUnits(up)
	}
	at, n := b.Started.In(time.Local), now.In(time.Local)
	switch {
	case at.Format(time.DateOnly) == n.Format(time.DateOnly):
		f.Note = "da oggi alle " + at.Format("15:04")
	case at.Year() == n.Year():
		f.Note = "dal " + at.Format("02/01") + " alle " + at.Format("15:04")
	default:
		f.Note = "dal " + at.Format("02/01/2006") + " alle " + at.Format("15:04")
	}
	return f
}

// RestartFact is how long the last restart took, and its two parts. engineUp
// is how the engine is now: one that was down at the start may have come up
// later, and no number is made of that.
func RestartFact(b Boot, engineUp bool) Fact {
	f := Fact{Name: "Ultimo riavvio", Bar: -1}
	ready := ""
	switch {
	case b.Ready <= 0:
	case b.EngineDown && engineUp:
		ready = "la pagina pronta in " + SpanText(b.Ready) + ", il motore partito più tardi"
	case b.EngineDown:
		ready = "la pagina pronta in " + SpanText(b.Ready) + ", il motore non è partito"
	default:
		ready = "pronta in " + SpanText(b.Ready)
	}
	var note string
	switch {
	case b.OffKnown:
		f.Value = SpanText(tenths(b.Off) + tenths(b.Ready))
		note = "ferma " + SpanText(b.Off)
	case b.First:
		f.Value, note = "non si sa", "si misura dal prossimo"
	case b.Changed:
		f.Value, note = "non si sa", "i dati sono cambiati dopo l'ultima chiusura"
	default:
		f.Value, note = "non si sa", "l'ultima volta non si è chiusa bene"
	}
	f.Note = JoinNonEmpty(", ", note, ready)
	return f
}

// JoinNonEmpty joins the parts that are not empty.
func JoinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

// DiskSpace is the disk of the downloads.
type DiskSpace struct{ Free, Used int64 }

// SpaceFact is the free space of the disk of the downloads, with a bar of how
// much is in use.
func SpaceFact(d DiskSpace) Fact {
	f := Fact{Name: "Spazio libero", Value: BytesText(d.Free), Note: "nel disco dei download", Bar: -1}
	if all := d.Free + d.Used; all > 0 {
		f.Bar = int(math.Round(100 * float64(d.Used) / float64(all)))
		f.Note = fmt.Sprintf("%d%% occupato, su %s", f.Bar, BytesText(all))
	}
	return f
}

// MemoryUse is the memory of the app and of what it runs (ffmpeg), and its
// limit; Limit 0: none.
type MemoryUse struct{ Used, Limit int64 }

// MemoryFact is the memory in use, with a bar of how much of the limit it is.
func MemoryFact(m MemoryUse) Fact {
	f := Fact{Name: "Memoria", Value: BytesText(m.Used), Note: "nessun limite", Bar: -1}
	if m.Limit > 0 {
		part := int(math.Round(100 * float64(m.Used) / float64(m.Limit)))
		f.Bar = min(part, 100)
		f.Note = fmt.Sprintf("%d%% di %s", part, BytesText(m.Limit))
	}
	return f
}

// numberUnit is a number and the unit after it.
var numberUnit = regexp.MustCompile(`(\d) ((?:[KMGT]i?)?B(?:/s)?|ms|s|min|h|g|secondi|secondo|minuti|minuto|ore|ora|giorni|giorno)\b`)

// KeepUnits is a text where a number never goes to the end of a line without
// its unit: the space between the two does not break.
func KeepUnits(s string) string { return numberUnit.ReplaceAllString(s, "$1\u00a0$2") }

// workingTorrents counts the torrents that download and those that seed.
func workingTorrents(items []DownloadItem) (down, seed int) {
	for _, it := range items {
		switch {
		case downloadFilter("download", it.T):
			down++
		case downloadFilter("semina", it.T):
			seed++
		}
	}
	return down, seed
}

// TorrentsFact counts the torrents of the engine as the filters of the
// Download page do.
func TorrentsFact(items []DownloadItem) Fact {
	down, seed := workingTorrents(items)
	f := Fact{Name: "Torrent", Value: fmt.Sprint(len(items)), Note: fmt.Sprintf("%d in download, %d in semina", down, seed), Bar: -1}
	if rest := len(items) - down - seed; rest > 0 {
		f.Note += fmt.Sprintf(", %d %s", rest, Plural(rest, "fermo", "fermi"))
	}
	return f
}

// PortState is the port of the engine and whether someone came in through it,
// in a few words: the Download page says the rest.
func PortState(st *EngineStats, now time.Time) string {
	if st == nil || st.Port <= 0 {
		return ""
	}
	return PortLabel(st.Port, st.UTP) + portLamp(st, now).Short
}

// ConnectionTile is a connection as the page draws it.
type ConnectionTile struct {
	Name   string
	Status string   // "ok", "bad" or "off"
	State  string   // the status in a word: never the color alone
	Lines  []string // what it said, a fact each, or why it does not answer
}

// engineIs are the first facts of the engine, what it is and how many torrents
// it has: its port comes after them, and what the brake does after the port.
const engineIs = 2

// ConnectionTiles are the connections as the page draws them: the catalog of
// the definitions goes with the indexers, and port (PortState) with the engine.
func ConnectionTiles(conns []Connection, port string) []ConnectionTile {
	var out []ConnectionTile
	for _, c := range conns {
		if c.Name == CatalogCheck && len(out) > 0 && out[len(out)-1].Name == IndexersCheck {
			t := &out[len(out)-1]
			if c.Status == "off" {
				continue
			}
			t.Lines = append(t.Lines, c.Facts...)
			if c.Detail != "" {
				t.Lines = append(t.Lines, "catalogo: "+c.Detail)
			}
			if c.Status == "bad" && t.Status == "ok" {
				t.Status, t.State = "bad", "da guardare"
			}
			continue
		}
		t := ConnectionTile{Name: c.Name, Status: c.Status}
		switch c.Status {
		case "ok":
			t.State = map[string]string{EngineCheck: "acceso", IndexersCheck: "in uso"}[c.Name]
			if t.State == "" {
				t.State = "risponde"
			}
		case "look":
			t.Status, t.State = "bad", "da guardare"
		case "bad":
			t.State = "non risponde"
			if c.Name == EngineCheck {
				t.State = "fermo"
			}
		default:
			t.State = c.Detail
			out = append(out, t)
			continue
		}
		t.Lines = append(t.Lines, c.Facts...)
		if c.Status != "bad" && c.Name == EngineCheck && port != "" {
			t.Lines = slices.Insert(t.Lines, min(engineIs, len(t.Lines)), port)
		}
		if c.Detail != "" {
			t.Lines = append(t.Lines, c.Detail)
		}
		out = append(out, t)
	}
	return out
}

// Problem is one of the things to look at.
// Link is the page where something can be done about it, with the words of Go;
// "" for none.
type Problem struct{ What, Why, Link, Go string }

// Health is what the Status page says first: one judgment, and why.
type Health struct {
	OK       bool
	Title    string
	Line     string // what is there and answers
	Problems []Problem
}

// HealthInput is what the judgment is made from.
type HealthInput struct {
	Connections        []Connection
	Disk               string // what is wrong with the disk of the downloads, "" for nothing
	Monitor, Scheduler *Round // the last rounds, nil: none since the start
	Rounds             NoRounds
	Copy               string // why there is no copy of the data, "" for nothing
	Restored           bool   // the data come from a copy, and nothing runs until the person says so
	Now                time.Time
}

// JudgeHealth says whether there is something to look at: a connection that is
// set up and does not answer, the engine down, the disk of the downloads not
// there, the rounds that could not start, a last round that failed. What is not
// set up is no problem, nor is a round not made yet. A round that failed for what a connection says already
// is the same thing, told once.
func JudgeHealth(in HealthInput) Health {
	var h Health
	told := map[string]bool{}
	add := func(what, why string) {
		why = strings.TrimSpace(why)
		if len(why) >= len(what) && strings.EqualFold(why[:len(what)], what) {
			what = "" // «Motore torrent non avviato: …» says it already
		}
		h.Problems = append(h.Problems, Problem{What: what, Why: why})
	}
	key := func(why string) string { return strings.ToLower(strings.TrimRight(strings.TrimSpace(why), ".")) }
	for _, c := range in.Connections {
		if in.Rounds.Failed && c.Detail == SearchDownText {
			continue // told below, once
		}
		if c.Status == "bad" || c.Status == "look" {
			told[key(c.Detail)] = true
			add(c.Name, c.Detail)
		}
	}
	if in.Disk != "" {
		add("Disco dei download", in.Disk)
	}
	if in.Restored {
		add("Dopo il ripristino", "ricerche e controlli sono fermi finché non premi «Riprendi».")
	}
	if in.Copy != "" {
		add("Copia di sicurezza", in.Copy)
		h.Problems[len(h.Problems)-1].Link, h.Problems[len(h.Problems)-1].Go = "impostazioni/copia", "Guarda le copie"
	}
	if in.Rounds.Failed {
		add("Controllo dei download fermo", in.Rounds.Why)
	}
	round := func(what string, r *Round) {
		if r != nil && r.Failed && !told[key(r.Summary)] {
			add(what+", "+MomentText(r.At, in.Now), r.Summary)
		}
	}
	round("Ultimo giro dei download", in.Monitor)
	round("Ultimo giro delle ricerche", in.Scheduler)

	h.OK = len(h.Problems) == 0
	switch n := len(h.Problems); n {
	case 0:
		h.Title = "Tutto a posto"
	case 1:
		h.Title = "Una cosa da guardare"
	default:
		h.Title = fmt.Sprintf("%d cose da guardare", n)
	}
	h.Line = answersText(in.Connections)
	return h
}

// answersText counts the connections set up, one for each tile of the page.
func answersText(conns []Connection) string {
	all, ok, engine := 0, 0, ""
	up := map[string]bool{}
	for _, c := range conns {
		up[c.Name] = c.Status == "look"
	}
	for _, t := range ConnectionTiles(conns, "") {
		if t.Status == "off" {
			continue
		}
		all++
		if t.Status == "ok" || up[t.Name] {
			ok++
			if t.Name == EngineCheck {
				engine = ", motore acceso"
			}
		}
	}
	switch {
	case all == 0:
		return "Nessuna connessione configurata."
	case ok == 0 && all > 1:
		return fmt.Sprintf("Nessuna delle %d connessioni risponde.", all)
	}
	return fmt.Sprintf("%d %s su %d %s%s.", ok, Plural(ok, "connessione", "connessioni"), all, Plural(ok, "risponde", "rispondono"), engine)
}

// MomentText is a time near now, the way it is said: "alle 18:38", "domani
// alle 09:00", "il 30/12 alle 09:00".
func MomentText(t, now time.Time) string {
	t, now = t.In(time.Local), now.In(time.Local)
	at := "alle " + t.Format("15:04")
	is := func(days int) bool {
		return t.Format(time.DateOnly) == now.AddDate(0, 0, days).Format(time.DateOnly)
	}
	switch {
	case is(0):
		return at
	case is(1):
		return "domani " + at
	case is(-1):
		return "ieri " + at
	case t.Year() == now.Year():
		return "il " + t.Format("02/01") + " " + at
	}
	return "il " + t.Format("02/01/2006") + " " + at
}
