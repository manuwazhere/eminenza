package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

func TestPrintMovie(t *testing.T) {
	var buf bytes.Buffer
	printMovie(&buf, tmdb.Movie{
		Details: tmdb.Details{
			Title: "Titolo minore", OriginalTitle: "Minor Title", OriginalLanguage: "en", EnglishTitle: "Minor Title",
			ReleaseDate: time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC), Year: 2024,
			Genres: []string{"Dramma", "Mistero"}, IMDbID: "tt0000007",
			AlternativeTitles: []tmdb.AlternativeTitle{{Title: "Minor", Country: "US"}},
			Overview:          "A small film.", OverviewLanguage: "en-US",
		},
		Runtime: 95,
	})
	out := buf.String()
	for _, want := range []string{
		"Titolo:            Titolo minore",
		"Titolo originale:  Minor Title",
		"Lingua originale:  en",
		"Titolo inglese:    Minor Title",
		"Anno:              2024 (2024-05-01)",
		"Durata:            95 min",
		"Generi:            Dramma, Mistero",
		"IMDb tt0000007",
		"  - Minor (US)",
		"Trama [en-US]:    A small film.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestPrintShow(t *testing.T) {
	var buf bytes.Buffer
	printShow(&buf, tmdb.Show{
		Details:         tmdb.Details{Title: "Serie", Overview: "Trama.", OverviewLanguage: "it-IT"},
		TVDBID:          354001,
		NumberOfSeasons: 2, NumberOfEpisodes: 16, EpisodeRuntime: 55,
	})
	out := buf.String()
	for _, want := range []string{
		"Anno:              sconosciuto",
		"Lingua originale:  -",
		"Stagioni:          2 (16 episodi), circa 55 min a episodio",
		"IMDb -, TVDB 354001",
		"Titoli alternativi: nessuno",
		"Trama [it-IT]:    Trama.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestPrintNoOverview(t *testing.T) {
	var buf bytes.Buffer
	printMovie(&buf, tmdb.Movie{Details: tmdb.Details{Title: "X"}})
	if !strings.Contains(buf.String(), "Trama:             nessuna") {
		t.Errorf("output:\n%s", buf.String())
	}
}

func TestTMDBDetailArgs(t *testing.T) {
	for _, args := range [][]string{{}, {"abc"}, {"-5"}, {"1", "2"}, {"-kind", "book", "1"}} {
		var out, errOut bytes.Buffer
		if err := runTMDBDetail(args, &out, &errOut); err == nil {
			t.Errorf("args %v: want error", args)
		}
	}
}
