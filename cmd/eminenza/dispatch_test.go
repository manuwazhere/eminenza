package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// The server starts with no argument and with "serve", as the unit of the
// service runs it, and with nothing else; a word that is no command writes
// nothing on the disk.
func TestDispatch(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, c := range []struct {
		args   string
		serve  bool
		code   int
		stdout string
		stderr string
	}{
		{"", true, 0, "", ""},
		{"serve", true, 0, "", ""},
		{"serve x", false, 2, "", "non prende argomenti"},
		{"versione", false, 2, "", "comando sconosciuto \"versione\"\nComandi: serve"},
		{"-x", false, 2, "", "comando sconosciuto"},
		{"--help", false, 0, "indexer, licenses, monitor", ""},
		{"version", false, 0, "eminenza 1.", ""},
		{"licenses", false, 0, "GNU GENERAL PUBLIC LICENSE", ""},
		{"licenses", false, 0, "- github.com/anacrolix/torrent v1.66.0\n    MPL-2.0\n", ""},
	} {
		var out, errOut bytes.Buffer
		serve, code := dispatch(strings.Fields(c.args), &out, &errOut)
		if serve != c.serve || code != c.code || !strings.Contains(out.String(), c.stdout) || !strings.Contains(errOut.String(), c.stderr) {
			t.Errorf("%q: serve %v, code %d, out %q, err %q", c.args, serve, code, out.String(), errOut.String())
		}
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("files written: %v, %v", left, err)
	}
}
