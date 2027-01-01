package integrated

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// An update that takes a host from https to http waits and tells it as a new
// host, with the scheme: the domain, or a host the paths use (message 531,
// part 3, 3-bis). From http to https there is nothing to tell.
func TestUpdateFromHTTPSToHTTPWaits(t *testing.T) {
	path := func(def, base string) string { return strings.Replace(def, "- path: ", "- path: "+base, 1) }
	https, clear := fintoAt(t, "https://finto.example/"), fintoAt(t, "http://finto.example/")
	for name, c := range map[string]struct {
		old, newer string
		hosts      []string
		changed    bool // the domain
	}{
		"domain":                  {https, clear, []string{"http://finto.example"}, true},
		"host of a path":          {path(https, "https://altrove.example/"), path(https, "http://altrove.example/"), []string{"http://altrove.example"}, false},
		"domain, http to https":   {clear, https, nil, true},
		"path, http and to https": {path(https, "http://altrove.example/"), path(https, "https://altrove.example/"), nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			a, src, ix := updatesAdmin(t, c.old)
			src.set("finto", c.newer)
			res, err := a.CheckCatalog(context.Background())
			if err != nil || len(c.hosts) > 0 && (len(res.Applied) != 0 || res.Waiting != 1) {
				t.Fatalf("%+v, %v", res, err)
			}
			if len(c.hosts) == 0 && !c.changed {
				return // applied by itself
			}
			u, err := a.Update(context.Background(), ix.ID)
			if err != nil || u.DomainChanged() != c.changed || !slices.Equal(u.NewHosts, c.hosts) {
				t.Errorf("new hosts %v, domain changed %v, %v", u.NewHosts, u.DomainChanged(), err)
			}
		})
	}
}
