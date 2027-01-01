package requests

import (
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A held pack that is complete and cannot be imported does not send to
// «Risolvi…», which is only for failed imports (message 562, 3).
func TestAHeldPackThatCannotBeImportedDoesNotSayResolve(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, file, want string }{
		{"numbers and titles", "Serie.Finta.S01E%02d.%s.mkv", "il titolo è"},
		{"numbers with no season", "%02d - %s.mkv", "i file sono numerati 01-03 senza stagione"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHeldEnv(t, "it")
			titles := map[int][2]string{1: {"Il pilota", ""}, 2: {"Le nozze", ""}, 3: {"La lettera rubata", ""}}
			if err := h.st.SetTitles(ctx, h.req.ID, 1, titles); err != nil {
				t.Fatal(err)
			}
			var files []string
			for e := 1; e <= 3; e++ {
				files = append(files, fmt.Sprintf(c.file, e, titles[e%3+1][0]))
			}
			h.complete(t, files...)
			h.check(t)
			g := h.grabNow(t, h.pack.ID)
			if g.State != store.GrabHeld || !strings.Contains(g.Note, c.want) && !strings.Contains(g.Note, "in 3 file") {
				t.Fatalf("it is %s %q", g.State, g.Note)
			}
			if strings.Contains(g.Note, "Risolvi") || !strings.HasSuffix(g.Note, "le puntate si cercano una per una") {
				t.Errorf("note %q", g.Note)
			}
		})
	}
}
