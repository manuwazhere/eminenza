package requests

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

// logLine returns the line of the log with msg, "" when there is none.
func logLine(logs, msg string) string {
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, `msg="`+msg+`"`) {
			return l
		}
	}
	return ""
}

// The end of a replacement that waited for the metadata of the new torrent
// (D38) is the normal end: an INFO line. A replacement cut halfway by a
// crash, completed at the next start, stays a WARN.
func TestTheLevelOfTheEndOfAReplacement(t *testing.T) {
	t.Parallel()
	w := newWaitEnv(t)
	w.setNewPath(savePath + "/Altro")
	w.round(t)
	line := logLine(w.logs.String(), "replacement completed after the metadata of the new torrent")
	if !strings.Contains(line, "level=INFO") {
		t.Errorf("after the wait: %q, want an INFO line\n%s", line, w.logs.String())
	}

	e := newAdoptEnv(t)
	var logs bytes.Buffer
	e.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))
	cutReplacement(t, e)
	if _, err := e.svc.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if line := logLine(logs.String(), "replacement cut halfway completed"); !strings.Contains(line, "level=WARN") {
		t.Errorf("cut halfway: %q, want a WARN line\n%s", line, logs.String())
	}

	// The normal ends of D36 (the new torrent imported) and D42 (the pack
	// imported): an INFO line and a note that says so, never the note of an
	// interruption nor a WARN.
	for _, c := range []struct{ name, note, how string }{
		{"D36", "sostituito a mano da un torrent; " + keptInLibraryNote, "dopo l'import del torrent nuovo"},
		{"D36 retried", "sostituzione riprovata: " + keptInLibraryNote, "dopo l'import del torrent nuovo"},
		{"D42", packReplacedNote, "dopo l'import del pacchetto"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newAdoptEnv(t)
			var logs bytes.Buffer
			e.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))
			old, _ := cutReplacement(t, e)
			old.Note = c.note
			if err := e.st.UpdateGrab(context.Background(), old); err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.Check(context.Background(), false); err != nil {
				t.Fatal(err)
			}
			if line := logLine(logs.String(), "replacement completed after the import of the new one"); !strings.Contains(line, "level=INFO") {
				t.Errorf("%q, want an INFO line\n%s", line, logs.String())
			}
			if line := logLine(logs.String(), "replacement cut halfway completed"); line != "" {
				t.Errorf("a WARN in the normal case: %q", line)
			}
			gs, err := e.st.Grabs(context.Background(), e.movie.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range gs {
				if g.ID == old.ID && (!strings.Contains(g.Note, c.how) || strings.Contains(g.Note, "ripreso")) {
					t.Errorf("note = %q, want «%s» and no «ripreso»", g.Note, c.how)
				}
			}
		})
	}

	// A mark with a note of nobody's is an interruption, whatever the note.
	t.Run("any other note", func(t *testing.T) {
		e := newAdoptEnv(t)
		var logs bytes.Buffer
		e.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))
		old, _ := cutReplacement(t, e)
		old.Note = "una nota qualunque"
		if err := e.st.UpdateGrab(context.Background(), old); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Check(context.Background(), false); err != nil {
			t.Fatal(err)
		}
		if line := logLine(logs.String(), "replacement cut halfway completed"); !strings.Contains(line, "level=WARN") {
			t.Errorf("%q, want a WARN line\n%s", line, logs.String())
		}
		if logLine(logs.String(), "replacement completed after the import of the new one") != "" {
			t.Error("an interruption told as a normal end")
		}
	})
}
