package integrated

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A download link in http of a site in https with a key is asked in https,
// and the log says it once for each indexer, with its name and never the link
// (message 531, part 3, 3-bis). Nobody listens at the addresses.
func TestTheLogTellsOnceOfALinkAskedInHTTPS(t *testing.T) {
	st, s := openStore(t), newSite(t)
	withKey := func(id string) []byte {
		def := strings.Replace(string(definition(t)), "id: finto\n", "id: "+id+"\n", 1)
		return []byte(strings.Replace(def, "\ncaps:\n", "\nsettings:\n  - {name: apikey, type: text, label: Chiave}\ncaps:\n", 1))
	}
	for _, id := range []string{"uno", "due"} {
		add(t, st, s, id, withKey(id), func(ix *store.Indexer) { ix.BaseURL = "https://127.77.0.1/" })
	}
	var logs bytes.Buffer
	set := New(Options{Store: st, Timeout: time.Second, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	for _, name := range []string{"uno", "due", "uno", "uno"} {
		_, err := set.Download(context.Background(), indexer.Release{Indexer: "Tracker " + name, Title: "Il Film", DownloadURL: "http://127.77.0.1/scarica/segreta"})
		if err == nil || strings.Contains(err.Error(), "refused: the domain") {
			t.Errorf("%s: %v", name, err)
		}
	}
	const line = "a link in http of a site in https is asked in https"
	if out := logs.String(); strings.Count(out, line) != 2 || strings.Count(out, `indexer="Tracker uno"`) != 1 || strings.Contains(out, "segreta") {
		t.Errorf("log:\n%s", out)
	}
}
