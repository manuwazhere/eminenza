package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/web"
)

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func byID(n *html.Node, id string) *html.Node {
	if n.Type == html.ElementNode && attr(n, "id") == id {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := byID(c, id); f != nil {
			return f
		}
	}
	return nil
}

// The panel of the detail and the status bar are children of the page, not
// of the box of the list: the rules of the fixed panel select them as such,
// and a box left open in the template once put them inside the list.
func TestDownloadPageBoxesAreClosed(t *testing.T) {
	getenv := func(k string) string { return fakeEnv[k] }
	env, err := config.Load(getenv)
	if err != nil {
		t.Fatal(err)
	}
	sim := newSim(time.Now(), env)
	srv, err := web.NewDemo(web.Options{Config: env, Downloads: sim, Settings: sim, Getenv: getenv, Interfaces: fakeInterfaces})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "http://localhost/download", nil)
	w := httptest.NewRecorder()
	srv.DemoHandler(nil).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	body, _ := io.ReadAll(w.Body)
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	app := byID(doc, "dl-app")
	if app == nil {
		t.Fatal("no #dl-app")
	}
	for _, id := range []string{"dl-detail", "dl-status", "dl-actions", "dl-blank"} {
		n := byID(doc, id)
		if n == nil || n.Parent != app {
			t.Errorf("#%s is not a child of #dl-app", id)
		}
	}
	for _, id := range []string{"dl-headwrap", "dl-scroll"} {
		n := byID(doc, id)
		if n == nil || attr(n.Parent, "class") != "dltablewrap" {
			t.Errorf("#%s is not in the box of the list", id)
		}
	}
}
