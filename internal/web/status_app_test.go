package web

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/build"
)

// The status page says which Eminenza it is.
func TestTheStatusPageSaysTheVersion(t *testing.T) {
	e := newEnv(t)
	mustContain(t, e.get("/stato"), `<h2 id="h-app">Programma</h2>`, "<dt>Versione</dt><dd>"+build.Version()+"</dd>", "<dt>Programma</dt><dd>", "<dt>Database</dt><dd>")
}
