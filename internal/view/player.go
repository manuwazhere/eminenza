package view

import (
	"fmt"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/tools"
)

// PlayerStatus is how the player in the browser is.
type PlayerStatus struct {
	On        bool // the setting
	Searching bool // looking for ffmpeg, in the first moments
	Works     bool
	Report    tools.Report
	Problem   string      // why it does not work, when it is not for a program missing
	Watching  []time.Time // the films open now: since when each is in pause, zero when it goes
	Working   int         // ffmpeg running
	Bytes     int64       // of the pieces on the disk
}

// openFilms says how many films are open and whether they go or are in pause,
// never which ones: "1, in pausa da 12 minuti", "2: uno va, uno in pausa da un minuto".
func openFilms(paused []time.Time, now time.Time) string {
	if len(paused) == 0 {
		return "nessuno"
	}
	var each []string
	going := 0
	for _, since := range paused {
		if since.IsZero() {
			going++
			continue
		}
		text := "in pausa da meno di un minuto"
		if m := int(now.Sub(since).Minutes()); m == 1 {
			text = "in pausa da un minuto"
		} else if m > 1 {
			text = fmt.Sprintf("in pausa da %d minuti", m)
		}
		each = append(each, text)
	}
	switch {
	case going == 1 && len(paused) == 1:
		each = append(each, "sta andando")
	case going == 1:
		each = append(each, "uno sta andando")
	case going > 1:
		each = append(each, fmt.Sprintf("%d stanno andando", going))
	}
	return fmt.Sprintf("%d, %s", len(paused), strings.Join(each, ", "))
}

// PlayerRows is the section «Player» of the Stato page: the rows, and the
// sentences on what does not work. Never a path: those of ffmpeg and ffprobe, when set, are in the configuration.
func PlayerRows(s PlayerStatus) (rows []ConfigRow, notes []string) {
	add := func(name, value string) { rows = append(rows, ConfigRow{name, value}) }
	switch {
	case !s.On:
		add("Stato", "spento nelle Impostazioni")
		return rows, nil
	case s.Searching:
		add("Stato", "cerco ffmpeg: ricarica fra qualche secondo")
		return rows, nil
	case s.Problem != "":
		add("Stato", "spento: "+s.Problem)
	case !s.Works:
		add("Stato", "spento: manca un programma")
	default:
		add("Stato", "acceso")
	}
	program := func(name string, p tools.Program) {
		if p.Found() {
			add(name, p.Version)
		} else {
			add(name, "non trovato")
		}
	}
	program("ffmpeg", s.Report.FFmpeg)
	program("ffprobe", s.Report.FFprobe)
	if s.Works {
		add("Film aperti", openFilms(s.Watching, time.Now()))
		working := "nessuno"
		if s.Working > 0 {
			working = fmt.Sprint(s.Working)
		}
		add("ffmpeg al lavoro", working)
		add("Pezzi sul disco", BytesText(s.Bytes))
	}
	for _, n := range s.Report.Notes {
		notes = append(notes, n.Text)
	}
	return rows, notes
}
