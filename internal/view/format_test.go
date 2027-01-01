package view

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

func TestSearchStartWaitsForTheReleaseAndTheDelay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	delay := 12 * time.Hour
	for name, c := range map[string]struct {
		release time.Time
		due     bool
		text    string
	}{
		"unknown date":      {time.Time{}, true, ""},
		"long ago":          {now.AddDate(-1, 0, 0), true, ""},
		"out, delay passed": {now.Add(-13 * time.Hour), true, ""},
		"out, in the delay": {now.Add(-2 * time.Hour), false, "la ricerca partirà da sola"},
		"tomorrow":          {now.Add(24 * time.Hour), false, "Uscita il 01/11/2026: la ricerca partirà da sola."},
	} {
		due, text := SearchStart("movie", c.release, now, delay)
		if due != c.due || !strings.Contains(text, c.text) {
			t.Errorf("%s: due %v %q, want %v %q", name, due, text, c.due, c.text)
		}
	}
	if _, text := SearchStart("tv", now.Add(48*time.Hour), now, delay); !strings.HasPrefix(text, "Prima puntata il 02/11/2026") {
		t.Errorf("show text = %q", text)
	}
	// The summary of the search of a request just made (R20g).
	for _, c := range []struct {
		searches, left int
		end            RoundEnd
		want           string
	}{
		{0, 0, RoundWhole, "Per ora niente da cercare: le ricerche automatiche ci pensano da sole."},
		{1, 0, RoundWhole, "Cercata 1 voce."},
		{3, 0, RoundWhole, "Cercate 3 voci."},
		{3, 1, RoundWhole, "Cercate 3 voci. L'altra si cerca da sola nei prossimi giri."},
		{3, 5, RoundWhole, "Cercate 3 voci. Le altre 5 si cercano da sole nei prossimi giri."},
		{1, 4, RoundCut, "Cercata 1 voce. Interrotta prima della fine."},
		{2, 4, RoundFailed, "Cercate 2 voci. Un indexer non ha risposto: le voci rimaste si riprovano al prossimo giro."},
	} {
		if got := KickoffSummary(c.searches, c.left, c.end); got != c.want {
			t.Errorf("KickoffSummary(%d, %d, %d) = %q, want %q", c.searches, c.left, c.end, got, c.want)
		}
	}
}

// The start of the line of the last search (R20g): the time today, the day
// and the time another day, the year when it is not this one; never the
// time zone.
func TestSearchHeading(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 14, 30, 0, 0, time.Local)
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 12, 1, 14, 5, 0, 0, time.Local), "Ricerca delle 14:05"},
		{time.Date(2026, 11, 30, 21, 55, 0, 0, time.Local), "Ricerca del 30/11 alle 21:55"},
		{time.Date(2025, 11, 30, 21, 55, 0, 0, time.Local), "Ricerca del 30/11/2025 alle 21:55"},
	} {
		if got := SearchHeading(c.at, now); got != c.want {
			t.Errorf("SearchHeading(%s) = %q, want %q", c.at, got, c.want)
		}
	}
}

func TestAdoptOutcomeSaysWhatWasNotRemoved(t *testing.T) {
	t.Parallel()
	plan := requests.AdoptPlan{Title: "Nuovo", Target: &requests.AdoptTarget{}}
	res := requests.AdoptResult{Removed: []string{"aaa"}, NotRemoved: []string{"bbb"}}
	text := strings.Join(AdoptOutcomeText(plan, res), "\n")
	for _, want := range []string{"Tolto il torrent sostituito aaa", "il torrent sostituito bbb NON è stato tolto", "toglilo a mano"} {
		if !strings.Contains(text, want) {
			t.Errorf("outcome lacks %q:\n%s", want, text)
		}
	}
}

// A replaced torrent that waits for the metadata of the new one (D38) is
// told: it stays, stopped, and the monitor removes it later.
func TestAdoptOutcomeSaysWhichTorrentWaits(t *testing.T) {
	t.Parallel()
	plan := requests.AdoptPlan{Title: "Nuovo", Target: &requests.AdoptTarget{}}
	res := requests.AdoptResult{Waiting: []string{"aaa"}}
	text := strings.Join(AdoptOutcomeText(plan, res), "\n")
	if !strings.Contains(text, "Il torrent sostituito aaa resta fermo finché il torrent nuovo riceve i metadati") {
		t.Errorf("outcome lacks the torrent that waits:\n%s", text)
	}
}

// Files kept on disk after a replacement get the same warning as a torrent
// not removed: which torrent, where the files are, why, and to remove them
// by hand. Before, the outcome said nothing of them.
func TestAdoptOutcomeSaysWhichFilesWereKept(t *testing.T) {
	t.Parallel()
	plan := requests.AdoptPlan{Title: "Nuovo", Target: &requests.AdoptTarget{}}
	res := requests.AdoptResult{Removed: []string{"aaa", "ccc"}, FilesKept: []requests.KeptFiles{
		{Hash: "aaa", Path: "/downloads/Rosa", Shared: true}, {Hash: "ccc", Path: "/downloads/Altro"}}}
	lines := AdoptOutcomeText(plan, res)
	for _, want := range []string{
		"ATTENZIONE: il torrent sostituito aaa è stato tolto, ma i suoi file sono conservati in /downloads/Rosa perché coincidono con quelli del torrent nuovo: toglili a mano se non servono.",
		"ATTENZIONE: il torrent sostituito ccc è stato tolto, ma i suoi file sono conservati in /downloads/Altro perché il torrent nuovo non ha ancora un percorso",
	} {
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, want) }) {
			t.Errorf("outcome lacks %q:\n%s", want, strings.Join(lines, "\n"))
		}
	}
}

// The plan of a season says which season and that the rest of the request
// stays; the plan of a request is as before.
func TestDeletePlanTextOfASeason(t *testing.T) {
	t.Parallel()
	req := store.Request{ID: 72, Kind: "tv", Title: "Sex and the City", Year: 1998}
	pt := DeletePlanText(requests.DeletePlan{Request: req, Season: 3})
	if !strings.HasPrefix(pt.Heading, "Stagione 3 di ") || !strings.HasSuffix(pt.Heading, "(richiesta 72)") {
		t.Errorf("heading = %q", pt.Heading)
	}
	if len(pt.Sections) == 0 || pt.Sections[0].Lines[0] != "la stagione 3 dal database (stato, puntate, release trovate, invii); il resto della richiesta resta com'è" {
		t.Errorf("sections = %+v", pt.Sections)
	}
	whole := DeletePlanText(requests.DeletePlan{Request: req})
	if !strings.HasPrefix(whole.Heading, "Richiesta 72: ") || whole.Sections[0].Lines[0] != "la richiesta dal database (stati, release trovate e scartate, invii, eventi)" {
		t.Errorf("whole request: %+v", whole)
	}
}

// The section «Seguire la serie:» of the delete of the last season asked for
// of a followed show says the choice made, and is not there before the choice
// (the question is at the top of the page). «Continua» says the seasons to
// come arrive; «Smetti di seguire» says what is still searched: in the seasons
// left, the episodes missing that aired before the request.
func TestDeletePlanTextOfAFollowedShow(t *testing.T) {
	t.Parallel()
	req := store.Request{ID: 9, Kind: "tv", Title: "Serie", Followed: true, SeenSeason: 4}
	section := func(after requests.AfterSeason) ([]string, bool) {
		pt := DeletePlanText(requests.DeletePlan{Request: req, Season: 4, AskFollow: true, After: after})
		for _, sec := range pt.Sections {
			if sec.Title == "Seguire la serie:" {
				return sec.Lines, true
			}
		}
		return nil, false
	}
	follow := func(after requests.AfterSeason) []string { lines, _ := section(after); return lines }
	if got, ok := section(requests.AfterNotChosen); ok {
		t.Errorf("no choice: a section %q, want none", got)
	}
	if got := follow(requests.AfterContinue); len(got) != 1 || got[0] != "continua a seguirla: le stagioni che usciranno dopo la 4 si aggiungono da sole, questa non torna" {
		t.Errorf("«Sì, continua»: %q", got)
	}
	want := "smette di seguirla: niente più stagioni nuove né puntate uscite dopo la richiesta; nelle stagioni rimaste si cercano ancora le puntate che mancano uscite prima della richiesta"
	if got := follow(requests.AfterStop); len(got) != 1 || got[0] != want {
		t.Errorf("«Smetti di seguire»: %q", got)
	}
}
