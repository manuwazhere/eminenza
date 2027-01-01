package requests

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

const dialErr = "check qbittorrent: list torrents: request /api/v2/torrents/info: Get http://127.0.0.1:9/api/v2/torrents/info?category=eminenza: dial tcp 127.0.0.1:9: connect: connection refused"

// The note saved when a send fails is a sentence in Italian: no URL, no
// English error text. Whether qBittorrent does not answer or refuses the
// torrent, the person reads which one.
func TestSendNote(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"unreachable", fmt.Errorf("%s: %w", "x", svcerr.New("qBittorrent", svcerr.Unreachable, errors.New(dialErr))), "qBittorrent non risponde: riprova più tardi."},
		{"access denied", svcerr.New("qBittorrent", svcerr.Rejected, errors.New("access denied")), "qBittorrent rifiuta l'accesso: controlla le credenziali e che l'indirizzo della app sia ammesso."},
		{"torrent rejected", fmt.Errorf("add torrent: %w", download.ErrRejected), "invio rifiutato: il torrent non è stato accettato"},
		{"file not fetched", &fetchError{errors.New("GET http://prowlarr/dl?apikey=SECRET: 404")}, "invio non riuscito: il file della release non è scaricabile"},
		{"anything else", errors.New("boom at /some/path"), "invio non riuscito: errore imprevisto (vedi il log)"},
	} {
		if got := sendNote(c.err); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The notes of the item and of the result, by the scheduler or by hand, say it
// in Italian; the technical error stays in ItemResult.Err for the log.
func TestSendFailureNotesInItalian(t *testing.T) {
	t.Parallel()
	down := svcerr.New("qBittorrent", svcerr.Unreachable, errors.New(dialErr))
	e := newEnv(t)
	e.ix.search = func(q indexer.Query) []indexer.Release { return []indexer.Release{goodEpisode(q.Episode)} }
	e.qbt.addErr = down
	r := e.episodeRequest(t)
	res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false)
	if err != nil || res.Status != ItemChosen || res.Err == nil {
		t.Fatalf("%+v, %v", res, err)
	}
	want := "qBittorrent non risponde: riprova più tardi."
	if res.Note != want {
		t.Errorf("note = %q", res.Note)
	}

	m := newEnv(t)
	m.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-GRP", gibs(8), 9)}
	}
	m.qbt.addErr = down
	req := m.movieRequest(t)
	if _, err := m.svc.Process(ctx, req.ID, false); err == nil {
		t.Fatal("no error")
	}
	for _, text := range []string{m.item(t, req.ID, 0, 0).Note} {
		if text != want {
			t.Errorf("item note = %q", text)
		}
		for _, bad := range []string{"http", "127.0.0.1", "dial", "api/v2"} {
			if strings.Contains(text, bad) {
				t.Errorf("%q in %q", bad, text)
			}
		}
	}
}
