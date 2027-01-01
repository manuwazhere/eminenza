//go:build spikeprobe

package embedded

import (
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/storage"
)

// TestCompletionCost: the pattern of allFilePiecesComplete (after every
// piece complete, read from the first piece up to the first incomplete),
// pieces completed in order, with the library's bolt and with ours.
func TestCompletionCost(t *testing.T) {
	const n = 2000
	run := func(name string, pc storage.PieceCompletion) {
		start := time.Now()
		for k := range n {
			pc.Set(pk(ihA, k), g.Some(true))
			for c := range storage.GetPieceCompletionRange(pc, ihA, 0, n) {
				if !c.Ok || !c.Complete {
					break
				}
			}
		}
		t.Logf("%s: %d pieces in %s", name, n, time.Since(start).Round(time.Millisecond))
	}
	lib, err := storage.NewBoltPieceCompletion(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run("library's bolt", lib)
	lib.Close()
	ours := openCompletion(t, t.TempDir())
	run("ours", ours)
	ours.Close()
}
