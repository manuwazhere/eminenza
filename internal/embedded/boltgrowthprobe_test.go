//go:build spikeprobe

package embedded

import (
	"os"
	"path/filepath"
	"testing"

	g "github.com/anacrolix/generics"
)

// TestBoltGrowth: three downloads of a DVD (15,232 pieces set complete one
// at a time, as the file storage does) each followed by Forget: the size
// of the bolt file and its free pages after each.
func TestBoltGrowth(t *testing.T) {
	dir := t.TempDir()
	c := openCompletion(t, dir)
	defer c.Close()
	size := func() int64 {
		st, err := os.Stat(filepath.Join(dir, completionFile))
		if err != nil {
			t.Fatal(err)
		}
		return st.Size()
	}
	for run := 1; run <= 3; run++ {
		for i := range 15232 {
			if err := c.Set(pk(ihA, i), g.Some(true)); err != nil {
				t.Fatal(err)
			}
		}
		full := size()
		if err := c.Forget(ihA); err != nil {
			t.Fatal(err)
		}
		st := c.db.Stats()
		t.Logf("run %d: file %d KiB with the torrent, %d KiB after Forget; free pages %d, pending %d, free bytes %d KiB",
			run, full>>10, size()>>10, st.FreePageN, st.PendingPageN, st.FreeAlloc>>10)
	}
}
