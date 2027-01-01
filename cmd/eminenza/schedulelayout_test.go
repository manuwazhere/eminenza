package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The note of a row goes under the table, cut at a fixed width: a long one
// must not widen the VOCE column and with it the whole table.
func TestScheduleReportLongNote(t *testing.T) {
	now := time.Now()
	long := strings.Repeat("nota molto lunga ", 30)
	rep := scheduler.Report{Now: now, Entries: []scheduler.Entry{
		{Request: store.Request{ID: 1, Kind: "movie", Title: "Film"}, Row: store.Schedule{RequestID: 1, Attempts: 1, NextAt: now, LastNote: long}},
		{Request: store.Request{ID: 2, Kind: "movie", Title: "Altro"}, Row: store.Schedule{RequestID: 2, Attempts: 2, NextAt: now}},
	}}
	var b bytes.Buffer
	printScheduleReport(&b, rep, config.Config{}, true)
	text := b.String()
	for _, line := range strings.Split(text, "\n") {
		if w := len([]rune(line)); w > 140 {
			t.Errorf("line of %d characters:\n%s", w, line)
		}
	}
	if !strings.Contains(text, "\nNote:\n") || !strings.Contains(text, "nota molto lunga") || !strings.Contains(text, "…") {
		t.Errorf("the note is not under the table, cut:\n%s", text)
	}
	if strings.Contains(text, long) {
		t.Errorf("the note is not cut:\n%s", text)
	}
}

func TestShortenAndPlural(t *testing.T) {
	if got := shorten("abcdef", 4); got != "abc…" {
		t.Errorf("shorten = %q", got)
	}
	if got := shorten("àbc", 3); got != "àbc" {
		t.Errorf("shorten = %q", got)
	}
}

// "1 tentativo", "2 tentativi", and the same for the searches of a round.
func TestAttemptsSingular(t *testing.T) {
	for n, want := range map[int]string{0: "0 tentativi", 1: "1 tentativo", 2: "2 tentativi"} {
		if got := view.AttemptsText(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
	var b bytes.Buffer
	printScheduleReport(&b, scheduler.Report{Now: time.Now(), Searches: 1, Entries: []scheduler.Entry{{Request: store.Request{ID: 1, Title: "F", Kind: "movie"}}}}, config.Config{}, false)
	if !strings.Contains(b.String(), "\n1 ricerca fatta.\n") {
		t.Errorf("%s", b.String())
	}
}

// The ORA column says what happens in plain sentences, in a dry run too.
func TestTurnText(t *testing.T) {
	now := time.Date(2026, 10, 28, 10, 0, 0, 0, time.Local)
	cfg := config.Config{MonitorInterval: 5 * time.Minute}
	for _, c := range []struct {
		name                      string
		thisRound, due, suspended bool
		next                      time.Time
		want                      string
	}{
		{"searched", true, true, false, now, "cercata in questo giro"},
		{"queued", false, true, false, now, "in coda: al prossimo giro (tra 5 minuti)"},
		{"suspended", false, false, true, now.Add(time.Hour), "sospesa"},
		{"later today", false, false, false, now.Add(3*time.Hour + 30*time.Minute), "non ancora dovuta, prossima alle 13:30"},
		{"another day", false, false, false, now.Add(30 * time.Hour), "non ancora dovuta, prossima il 2026-10-29 16:00"},
	} {
		if got := turnText(c.thisRound, c.due, c.suspended, c.next, now, cfg); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := turnText(false, true, false, now, now, config.Config{MonitorInterval: time.Minute}); got != "in coda: al prossimo giro (tra 1 minuto)" {
		t.Errorf("singular: %q", got)
	}
}

// The line under the table gives the limits and how many items wait.
func TestTurnSummary(t *testing.T) {
	cfg := config.Config{SearchMaxPerTick: 3, SearchPause: 30 * time.Second}
	entries := []scheduler.Entry{
		{Due: true, Selected: true}, {Due: true, Selected: true}, {Due: true, Selected: true},
		{Due: true}, {},
	}
	rep := scheduler.Report{Entries: entries, Blocked: []scheduler.BlockedEntry{{Due: true}}}
	if got, want := turnSummary(rep, cfg), "Massimo 3 ricerche per giro, 30 secondi di pausa tra una e l'altra; 2 voci aspettano il giro successivo."; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	one := scheduler.Report{Entries: []scheduler.Entry{{Due: true}}}
	if got, want := turnSummary(one, config.Config{SearchMaxPerTick: 1, SearchPause: time.Second}), "Massimo 1 ricerca per giro, 1 secondo di pausa tra una e l'altra; 1 voce aspetta il giro successivo."; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	var b bytes.Buffer
	printScheduleReport(&b, scheduler.Report{Now: time.Now(), Entries: []scheduler.Entry{{Request: store.Request{ID: 1, Title: "F", Kind: "movie"}, Due: true}}}, cfg, true)
	if !strings.Contains(b.String(), "in coda: al prossimo giro") || !strings.Contains(b.String(), "1 voce aspetta il giro successivo.") {
		t.Errorf("%s", b.String())
	}
	for _, old := range []string{"verrebbe", "dovuta, oltre"} {
		if strings.Contains(b.String(), old) {
			t.Errorf("%q is back", old)
		}
	}
}
