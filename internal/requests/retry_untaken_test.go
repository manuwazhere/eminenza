package requests_test

import (
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
)

// A good release found with every indexer there, and not taken for something
// that passes, is tried again in the bands until the 14 days; the note says why,
// also after a restart (message 660, 1).
func TestAReleaseFoundAndNotTakenIsTriedAgain(t *testing.T) {
	t.Parallel()
	const in = "In libreria in 2160p, 60,0 GiB. "
	for _, c := range []struct {
		name    string
		episode int // of the release found: 0 the pack of the season
		stop    func(r *requests.RetryWorld, rel indexer.Release)
		pass    func(r *requests.RetryWorld, rel indexer.Release)
		note    string
		after   string
		rows    int
	}{
		{"no room", 1, func(r *requests.RetryWorld, _ indexer.Release) { r.Free(120) }, func(r *requests.RetryWorld, _ indexer.Release) { r.Free(900) },
			in + "Trovata una versione da 40,0 GiB, ma manca lo spazio: riprovo", "1B 2A 3A", 1},
		{"file not had", 1, func(r *requests.RetryWorld, rel indexer.Release) { r.NotHad(rel, true) }, func(r *requests.RetryWorld, rel indexer.Release) { r.NotHad(rel, false) },
			in + "Trovata una versione da 40,0 GiB, ma il suo file non si scarica: riprovo", "1B 2A 3A", 1},
		{"no room for the pack", 0, func(r *requests.RetryWorld, _ indexer.Release) { r.Free(120) }, func(r *requests.RetryWorld, _ indexer.Release) { r.Free(900) },
			in + "Trovato un pacchetto 2160p della stagione da 120,0 GiB, ma manca lo spazio: riprovo", "1B 2B 3B", 3},
	} {
		for _, passes := range []bool{true, false} {
			t.Run(c.name+map[bool]string{true: ", then it passes", false: ", to the end"}[passes], func(t *testing.T) {
				t.Parallel()
				r := inLibrary(t, "2160p", 60, true)
				r.Silent(false)
				rel := r.Finds(t, c.episode, "2160p", "B", 40, false)
				c.stop(r, rel)
				r.Forward(30 * time.Minute)
				tick(t, r)
				r.Restart()
				tick(t, r)
				rows := r.Rows(t)
				if len(rows) != c.rows || rows[1].LastNote != c.note {
					t.Fatalf("rows %+v, want %d with %q", rows, c.rows, c.note)
				}
				if at := rows[1].NextAt; !at.Equal(r.Now().Add(6 * time.Hour)) {
					t.Errorf("tried again at %s, want in 6 hours from %s", at, r.Now())
				}
				is(t, r, "not taken", "1A 2A 3A")
				if passes {
					c.pass(r, rel)
					r.Forward(6 * time.Hour)
					tick(t, r)
					r.Lands(t)
					tick(t, r)
					is(t, r, "when it passes", c.after)
					if rows := r.Rows(t); len(rows) != 0 {
						t.Errorf("still searched again: %+v", rows)
					}
					return
				}
				for range 12 {
					r.Forward(day)
					tick(t, r)
				}
				tick(t, r) // writes the note
				if rows := r.Rows(t); len(rows) != c.rows || !strings.Contains(rows[1].LastNote, "Trovat") {
					t.Fatalf("after 12 days: %+v", rows)
				}
				r.Forward(2 * day)
				c.pass(r, rel)
				n := r.Searches()
				tick(t, r)
				if len(r.Rows(t)) != 0 || r.Searches() != n {
					t.Errorf("after 14 days: %d rows, %d searches more", len(r.Rows(t)), r.Searches()-n)
				}
				is(t, r, "at the end", "1A 2A 3A")
			})
		}
	}
}

// When what stopped it is over but the release is gone, the search that finds
// nothing is the last.
func TestTheReleaseNotTakenIsGone(t *testing.T) {
	t.Parallel()
	r := inLibrary(t, "2160p", 60, true)
	r.Silent(false)
	r.Finds(t, 1, "2160p", "B", 40, false)
	r.Free(120)
	r.Forward(30 * time.Minute)
	tick(t, r)
	if len(r.Rows(t)) != 1 {
		t.Fatalf("setup: %+v", r.Rows(t))
	}
	r.Gone("B")
	r.Forward(6 * time.Hour)
	tick(t, r)
	if rows := r.Rows(t); len(rows) != 0 {
		t.Errorf("still searched again: %+v", rows)
	}
}
