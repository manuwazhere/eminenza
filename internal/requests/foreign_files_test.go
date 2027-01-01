package requests

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
)

// allTorrents is a client that lists the torrents given, as the embedded
// engine does.
type allTorrents []download.Torrent

func (a allTorrents) ListAll(context.Context) ([]download.Torrent, error) { return a, nil }

// The files in the place of a torrent in conflict, or not valid, are never
// its own: the one decision says so, for every caller and every plan
// (outcome 509, finding 2).
func TestFilesVerdictOfAConflict(t *testing.T) {
	t.Parallel()
	sane := download.Torrent{Hash: strings.Repeat("a", 40), Name: "Film", ContentPath: "/downloads/Film"}
	conflict, invalid := sane, sane
	conflict.Conflict, invalid.Invalid = true, true
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, c := range []struct {
		name  string
		t     download.Torrent
		files bool
		why   string
	}{
		{"its own", sane, true, ""},
		{"in conflict", conflict, false, "non sono suoi"},
		{"not valid", invalid, false, invalidNote},
	} {
		if files, why := filesVerdict(ctx, allTorrents{c.t}, "/downloads", c.t, nil, log); files != c.files || why != c.why {
			t.Errorf("%s: %t %q, want %t %q", c.name, files, why, c.files, c.why)
		}
	}
	d := &Deleter{Torrents: conflictClient{&seedingTorrents{torrents: map[string]download.Torrent{conflict.Hash: conflict}}}, SavePath: "/downloads"}
	if files, note := d.sharedVerdict(ctx, conflict); files || note != "file tenuti: non sono suoi" {
		t.Errorf("plan of a deletion: %t %q, want the files kept", files, note)
	}
}

type conflictClient struct{ *seedingTorrents }
