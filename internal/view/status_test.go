package view

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
)

func TestConfigGroupsNeverShowASecret(t *testing.T) {
	t.Parallel()
	cfg, err := config.Load(func(k string) string {
		return map[string]string{
			"TMDB_READ_TOKEN":   "tmdb-token-SECRET",
			"QBT_URL":           "http://admin:qbt-pass-SECRET@10.0.0.5:8080/?apikey=url-SECRET#frag",
			"QBT_USER":          "admin",
			"QBT_PASS":          "qbt-pass-SECRET",
			"PROWLARR_URL":      "http://10.0.0.6:9696/?apikey=prowlarr-url-SECRET",
			"PROWLARR_API_KEY":  "prowlarr-key-SECRET",
			"FLARESOLVERR_URL":  "http://127.0.0.1:8191",
			"QBT_SAVE_PATH":     "/downloads",
			"STALL_HOURS":       "6",
			"MONITOR_INTERVAL":  "5",
			"SEARCH_PAUSE":      "30",
			"PROWLARR_INDEXERS": "1, 2",
		}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, g := range ConfigGroups(cfg) {
		all.WriteString(g.Title + "\n")
		for _, r := range g.Rows {
			fmt.Fprintf(&all, "%s=%s\n", r.Name, r.Value)
		}
	}
	text := all.String()
	if strings.Contains(text, "SECRET") {
		t.Errorf("a secret is in the settings:\n%s", text)
	}
	for _, want := range []string{"TMDB_READ_TOKEN=impostato", "QBT_PASS=impostato", "PROWLARR_API_KEY=impostato", "QBT_URL=http://10.0.0.5:8080/",
		"QBT_USER=admin", "PROWLARR_URL=http://10.0.0.6:9696/", "PROWLARR_INDEXERS=1, 2", "STALL_HOURS=6 ore", "MONITOR_INTERVAL=5 minuti", "SEARCH_PAUSE=30 secondi", "QBT_SAVE_PATH=/downloads"} {
		if !strings.Contains(text, want) {
			t.Errorf("settings lack %q:\n%s", want, text)
		}
	}
	// Unset secrets say so.
	empty, _ := config.Load(func(string) string { return "" })
	for _, g := range ConfigGroups(empty) {
		for _, r := range g.Rows {
			if r.Name == "TMDB_READ_TOKEN" && r.Value != "non impostato" {
				t.Errorf("unset token says %q", r.Value)
			}
		}
	}
}

func TestSafeURLAndDurationText(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"":                                     "",
		"http://u:p@host:8080/path?apikey=k#f": "http://host:8080/path",
		"not a url":                            "(indirizzo non valido)",
	} {
		if got := SafeURL(in); got != want {
			t.Errorf("SafeURL(%q) = %q, want %q", in, got, want)
		}
	}
	for d, want := range map[time.Duration]string{0: "0", time.Hour: "1 ora", 6 * time.Hour: "6 ore", 72 * time.Hour: "3 giorni", 24 * time.Hour: "1 giorno",
		5 * time.Minute: "5 minuti", 90 * time.Second: "90 secondi", time.Second: "1 secondo", 30 * time.Minute: "30 minuti"} {
		if got := DurationText(d); got != want {
			t.Errorf("DurationText(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestRunChecksRunTogetherAndSayWhatFailed(t *testing.T) {
	checks := []Check{
		{Name: "A", Configured: true, Run: func(context.Context) ([]string, error) { return []string{"versione 5"}, nil }},
		{Name: "B", Configured: true, Run: func(context.Context) ([]string, error) { return nil, errors.New("dial tcp 10.0.0.5: refused") }},
		{Name: "C"},
		{Name: "D", Configured: true, Run: func(ctx context.Context) ([]string, error) { <-ctx.Done(); return nil, ctx.Err() }},
	}
	checkTimeout = 200 * time.Millisecond
	t.Cleanup(func() { checkTimeout = 5 * time.Second })
	start := time.Now()
	got := RunChecks(context.Background(), checks, func(error) string { return "non risponde" })
	if took := time.Since(start); took > checkTimeout+2*time.Second {
		t.Errorf("took %s: the checks must not wait for each other", took)
	}
	want := []Connection{{"A", "ok", "", []string{"versione 5"}}, {"B", "bad", "non risponde", nil}, {"C", "off", "non configurato", nil}, {"D", "bad", "non risponde", nil}}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("check %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestRoundsAreNilSafe(t *testing.T) {
	t.Parallel()
	var r *Rounds
	r.RecordMonitor(Round{})
	if m, s := r.Last(); m != nil || s != nil {
		t.Error("a nil Rounds has rounds")
	}
	r = &Rounds{}
	if m, s := r.Last(); m != nil || s != nil {
		t.Error("an empty Rounds has rounds")
	}
	r.RecordScheduler(Round{Summary: "x"})
	if _, s := r.Last(); s == nil || s.Summary != "x" {
		t.Errorf("scheduler round = %+v", s)
	}
}
