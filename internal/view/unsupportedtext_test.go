package view

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/integrated"
)

// An own definition stopped says why: the file is gone, or it is of another
// id. It said what the engine thinks of the definition instead, which is not
// the reason ("non si usa (libero)", review of message 548, 6).
func TestWhyAnOwnDefinitionIsStopped(t *testing.T) {
	free, broken := catalog.Verdict{Tier: catalog.TierG1}, catalog.Classify(nil)
	if !free.Supported() || broken.Supported() {
		t.Fatalf("setup: %+v, %+v", free, broken)
	}
	for name, u := range map[string]integrated.Update{
		"file tolto dalla cartella": {Kind: integrated.UpdateDisk, Verdict: broken, Unsupported: "file tolto dalla cartella"},
		"è di mio2, non di mio":     {Kind: integrated.UpdateDisk, Verdict: free, NewYAML: []byte("id: mio2"), Unsupported: "la definizione è di mio2, non di mio"},
	} {
		if n := IndexerUpdateNote(u); !strings.Contains(n.Text, name) || n.Tone != "bad" {
			t.Errorf("note = %+v, want it to say %q", n, name)
		}
		if p := IndexerUpdatePage(u); !strings.Contains(p.Unsupported, name) {
			t.Errorf("page = %q, want it to say %q", p.Unsupported, name)
		}
	}
	// What the engine cannot use still says what the engine says.
	u := integrated.Update{Kind: integrated.UpdateDisk, Verdict: broken, NewYAML: []byte("rotto"), Unsupported: "definizione illeggibile: …"}
	if n := IndexerUpdateNote(u); strings.Contains(n.Text, "illeggibile: …") {
		t.Errorf("note = %q", n.Text)
	}
}
