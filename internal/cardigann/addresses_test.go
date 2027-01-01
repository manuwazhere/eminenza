package cardigann

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

// No error of the engine says the path or the query of an address, where a
// key can be: a link that cannot be read, one of another scheme, a site down
// (outcome 508, finding 1).
func TestErrorsSayNoAddress(t *testing.T) {
	const token = "Gettone99887766"
	s := newLoginSite(t)
	e := newLogin(t, s, loadLogin(t, nil), goodCredentials, Options{})
	ctx := context.Background()
	d := loadLogin(t, nil)
	d.Search.Paths[0].Path = "cerca/" + token + "%zz"
	d.Login = nil
	broken := newLogin(t, s, d, nil, Options{})
	page, _ := url.Parse(s.srv.URL + "/pagina")
	errs := map[string]error{}
	_, errs["path of the search"] = broken.Search(ctx, Query{Keywords: "Il Film"})
	_, errs["file link"] = e.Fetch(ctx, s.srv.URL+"/"+token+"%zz")
	_, errs["link of a page"] = resolve(page, "/scarica/"+token+"%zz")
	_, errs["scheme of a link"] = resolve(page, "ftp://sito.example/"+token)
	_, errs["path of the login"] = e.resolvePath("entra/"+token+"%zz", vars{})
	s.srv.Close()
	_, errs["site down"] = e.Fetch(ctx, s.srv.URL+"/"+token+"?passkey="+token)
	for name, err := range errs {
		if err == nil {
			t.Errorf("%s: no error", name)
		} else if strings.Contains(err.Error(), token) {
			t.Errorf("%s: %q says the address", name, err)
		}
	}
}

// The action of the login form comes from the page: it is an address, never
// a template of ours, or the site would read the settings (outcome 508,
// finding 10).
func TestLoginActionOfThePageIsNoTemplate(t *testing.T) {
	s := newLoginSite(t)
	s.action = "/entra?p={{.Config.password}}"
	d := loadLogin(t, func(d *Definition) {
		d.Login.Method, d.Login.Path, d.Login.Form = "form", "pagina-entra", `form[name="login"]`
	})
	e := newLogin(t, s, d, goodCredentials, Options{})
	if _, err := e.Search(context.Background(), Query{Keywords: "Il Film"}); err != nil {
		t.Fatal(err)
	}
	if got := s.posted[0].Get("p"); got != "{{.Config.password}}" {
		t.Errorf("the action sent p = %q, want the text of the page", got)
	}
}
