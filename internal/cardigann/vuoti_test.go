package cardigann

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// emptyInputsSite records each request with its form, sorted.
func emptyInputsSite(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		line := r.Method + " " + r.URL.RequestURI()
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			line += " body " + r.PostForm.Encode()
		}
		seen = append(seen, line)
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

// An input whose value, after the template, is empty or only spaces is not
// sent, at the level of the search and of a path, with GET and with POST,
// as in Prowlarr (GetRequest of CardigannRequestGenerator). $raw is sent as
// it is. allowEmptyInputs of the search block sends them all.
func TestSearchLeavesOutTheEmptyInputs(t *testing.T) {
	data, err := os.ReadFile("testdata/vuoti.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name      string
		allow     bool
		get, post string
	}{
		{"default", false,
			"GET /cerca?pagina=1&q=x&r=&k=v",
			"POST /invia body q=x"},
		{"allowEmptyInputs", true,
			"GET /cerca?anno=&extra=&pagina=1&q=x&spazi=++&vuoto=&r=&k=v",
			"POST /invia body anno=&extra=&q=x&spazi=++&vuoto="},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := string(data)
			if c.allow {
				src = strings.Replace(src, "\nsearch:\n", "\nsearch:\n  allowEmptyInputs: true\n", 1)
			}
			d, err := Parse([]byte(src))
			if err != nil {
				t.Fatal(err)
			}
			srv, seen := emptyInputsSite(t)
			e, err := New(d, Options{BaseURL: srv.URL, Now: func() time.Time { return testNow }})
			if err != nil {
				t.Fatal(err)
			}
			for _, cat := range []int{2000, 5000} {
				if _, err := e.Search(context.Background(), Query{Keywords: "x", Categories: []int{cat}}); err != nil {
					t.Fatal(err)
				}
			}
			if want := []string{c.get, c.post}; !slices.Equal(*seen, want) {
				t.Errorf("requests =\n%q\nwant\n%q", *seen, want)
			}
		})
	}
}

// A setting with a value keeps its input.
func TestSearchSendsTheInputsWithAValue(t *testing.T) {
	srv, seen := emptyInputsSite(t)
	e, err := New(loadDef(t, "vuoti.yml"), Options{BaseURL: srv.URL, Settings: map[string]string{"extra": "s"}, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Search(context.Background(), Query{Keywords: "x", Categories: []int{5000}}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"POST /invia body anno=s&extra=s&q=x"}; !slices.Equal(*seen, want) {
		t.Errorf("requests = %q, want %q", *seen, want)
	}
}
