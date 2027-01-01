package search

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// A copy with no info hash of a blocked download (the same name as letters
// and digits, the size within 1%) is left out with its reason; with an info
// hash, or another name or size, it is not (message 477).
func TestBlockedTwinIsLeftOut(t *testing.T) {
	const size = 4 << 30
	blocked := []Copy{{Title: "Il.Film.2003.1080p.BluRay.x264.ITA-GRP", Size: size}}
	for _, c := range []struct {
		name  string
		rel   indexer.Release
		twin  bool
		cause string
	}{
		{"twin", indexer.Release{Title: "Il Film 2003 1080p BluRay x264 ITA-GRP", Size: size + size/200}, true, ""},
		{"with an info hash", indexer.Release{Title: "Il Film 2003 1080p BluRay x264 ITA-GRP", InfoHash: "h", Size: size}, false, "another hash is another torrent"},
		{"size over 1%", indexer.Release{Title: "Il Film 2003 1080p BluRay x264 ITA-GRP", Size: size + size/50}, false, ""},
		{"another name", indexer.Release{Title: "Il Film 2003 1080p BluRay x264 ITA-ALTRO", Size: size}, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.rel.GUID = "https://altro.example/" + c.name
			r := Evaluate([]indexer.Release{c.rel}, []string{"Il Film"}, "it", indexer.Query{Year: 2003}, profile(t), Options{Blocked: blocked})
			left := len(r.Unmatched) == 1 && r.Unmatched[0].Code == CodeBlockedTwin && r.Unmatched[0].Reason == BlockedTwinReason
			if left != c.twin || (!c.twin && len(r.Decisions) != 1) {
				t.Errorf("unmatched %+v, decisions %d; want left out %v %s", r.Unmatched, len(r.Decisions), c.twin, c.cause)
			}
		})
	}
}
