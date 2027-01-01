package catalog

import (
	"archive/zip"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/cardigann"
)

// TestHostsOfACatalog lists what the rules on the hosts (message 516, 2)
// mean for a real catalog: run it with EMINENZA_CATALOG_ZIP, the path of a
// package.zip downloaded before, and -v. Without it there is nothing to do:
// no definition is in the repository.
func TestHostsOfACatalog(t *testing.T) {
	path := os.Getenv("EMINENZA_CATALOG_ZIP")
	if path == "" {
		t.Skip("EMINENZA_CATALOG_ZIP not set")
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	all, supported, keyOnly, more := 0, 0, 0, 0
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, ".yml") {
			continue
		}
		all++
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !Classify(data).Supported() {
			continue
		}
		supported++
		d, err := cardigann.Parse(data)
		if err != nil {
			t.Errorf("%s: %v", f.Name, err)
			continue
		}
		if d.Login == nil && d.Credentials() {
			keyOnly++
			t.Logf("secret setting without a login: %s (%s)", d.ID, d.Type)
		}
		var links []string
		for _, l := range slices.Concat(d.Links, d.LegacyLinks) {
			if u, err := url.Parse(l); err == nil {
				links = append(links, strings.ToLower(u.Host))
			}
		}
		var out []string
		for _, h := range d.Hosts("", nil) {
			if !slices.Contains(links, h) {
				out = append(out, h)
			}
		}
		if len(out) > 0 {
			more++
			t.Logf("hosts beyond the links: %s (%s, login %v): %v", d.ID, d.Type, d.Login != nil, out)
		}
	}
	t.Logf("%d definitions, %d supported, %d with a secret and no login, %d with hosts beyond the links", all, supported, keyOnly, more)
}
