package requests

import (
	"context"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
)

// asEngine is the downloader of a test named as the integrated engine,
// whose torrents that are not the app's are the ones added by hand.
type asEngine struct{ TorrentRemover }

func (asEngine) Label() string     { return "il motore integrato" }
func (asEngine) Kind() string      { return "embedded" }
func (asEngine) Elsewhere() string { return "fra i torrent aggiunti a mano del motore integrato" }

// A torrent of the request that is not the app's any more is left alone,
// and the plan says where it is in the words of the downloader: another
// category of qBittorrent, a torrent added by hand to the engine.
func TestNotOursSaysWhereInTheWordsOfTheDownloader(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		engine bool
		note   string
	}{
		{"qBittorrent", false, "in un'altra categoria di qBittorrent, non toccato"},
		{"engine", true, "fra i torrent aggiunti a mano del motore integrato, non toccato"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newDeleteEnv(t, downloadtest.Theirs(download.Torrent{Hash: hash('c'), Name: "Elsewhere", ContentPath: savePath + "/Elsewhere"}))
			if c.engine {
				e.d.Torrents = asEngine{e.d.Torrents}
			}
			id := e.request(t, 1, hash('c'))
			plan, err := e.d.Plan(context.Background(), id, DeleteAll)
			if err != nil {
				t.Fatal(err)
			}
			if tp := planFor(t, plan, hash('c')); tp.Remove || tp.Note != c.note {
				t.Errorf("plan %+v, want not removed, note %q", tp, c.note)
			}
		})
	}
}
