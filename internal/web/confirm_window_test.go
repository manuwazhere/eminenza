package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

var reWindowMark = regexp.MustCompile(`<template data-window="([^"]*)"></template>`)

// windowMark is what a page says it is to the window of the confirmations,
// "" when it says nothing.
func windowMark(t *testing.T, page string) string {
	t.Helper()
	m := reWindowMark.FindAllStringSubmatch(page, -1)
	switch len(m) {
	case 0:
		return ""
	case 1:
		return m[0][1]
	}
	t.Fatalf("%d marks in one page", len(m))
	return ""
}

// scriptPattern is one of the lists of addresses of the script of the window.
func scriptPattern(t *testing.T, js, name string) *regexp.Regexp {
	t.Helper()
	m := regexp.MustCompile(`var ` + name + ` = /(.+)/;`).FindStringSubmatch(js)
	if m == nil {
		t.Fatalf("app.js has no pattern %s", name)
	}
	return regexp.MustCompile(strings.ReplaceAll(m[1], `\/`, `/`))
}

var (
	rePostForm = regexp.MustCompile(`<form[^>]*method="post"[^>]*action="([^"]+)"`)
	reLinkPath = regexp.MustCompile(`href="([^"?#]+)[^"]*"`)
)

func firsts(re *regexp.Regexp, page string) []string {
	var out []string
	for _, m := range re.FindAllStringSubmatch(page, -1) {
		out = append(out, m[1])
	}
	return out
}

// The window shows only the pages that say what they are: every page of a
// plan says «plan», also when it comes back because something changed; an
// outcome says «done», one with something left «failed»; an error page and a
// list say nothing. The buttons that lead to a plan, as the pages have them,
// are the ones the script opens in the window, and the forms that confirm are
// never taken for one that only shows a plan.
func TestTheWindowOfTheConfirmationsKnowsItsPages(t *testing.T) {
	js := body(newEnv(t).get("/static/app.js"))
	links, forms, steps := scriptPattern(t, js, "LINKS"), scriptPattern(t, js, "FORMS"), scriptPattern(t, js, "STEPS")
	mark := func(t *testing.T, page, want string) {
		t.Helper()
		if got := windowMark(t, page); got != want {
			t.Errorf("the page says %q, want %q:\n%s", got, want, page)
		}
	}
	// opens: the page has a link, or a form, to the address, and the script takes it.
	opens := func(t *testing.T, page string, post bool, address string) {
		t.Helper()
		re, pattern := reLinkPath, links
		if post {
			re, pattern = rePostForm, forms
		}
		for _, a := range firsts(re, page) {
			if a == address {
				if !pattern.MatchString(a) {
					t.Errorf("%s: the script does not open it in the window", a)
				}
				return
			}
		}
		t.Errorf("the page has no button to %s:\n%s", address, page)
	}
	// confirms: the form of the plan is one the script sends as a confirmation.
	confirms := func(t *testing.T, action string) {
		t.Helper()
		if a := strings.TrimPrefix(action, "/"); forms.MatchString(a) || steps.MatchString(a) {
			t.Errorf("%s is a confirmation, and the script takes it for a page that changes nothing", a)
		}
	}

	t.Run("delete", func(t *testing.T) {
		e := newEnv(t)
		r := e.addMovie()
		g := e.addGrab(r, hash40("b"), store.GrabDownloading, .3)
		e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, Name: "Rosa", ContentPath: "/downloads/Rosa", Progress: .3}
		path := fmt.Sprintf("richieste/%d/elimina", r.ID)
		title := body(e.get("/titolo/movie/192"))
		mark(t, title, "")
		opens(t, title, false, path)
		w := e.get("/" + path)
		mark(t, body(w), "plan")
		action, form := formOf(t, body(w))
		confirms(t, action)

		e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, Name: "Rosa", ContentPath: "/downloads/Altro", Progress: .3}
		w = e.post(action, form)
		mustStatus(t, w, http.StatusConflict)
		mark(t, body(w), "plan")
		action, form = formOf(t, body(w))
		w = e.post(action, form)
		mustStatus(t, w, http.StatusOK)
		mark(t, body(w), "done")
		w = e.get("/" + path)
		mustStatus(t, w, http.StatusNotFound)
		mark(t, body(w), "")
		mustContain(t, w, `class="errorpage"`, `class="notice error"`)
	})

	t.Run("use this", func(t *testing.T) {
		e := newEnv(t)
		r := e.addMovie()
		e.savedSearch(r)
		e.adopter.covered, e.adopter.belowMin = true, true
		listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
		list := body(e.get(listPath))
		mark(t, list, "")
		opens(t, list, true, fmt.Sprintf("richieste/%d/release/scegli", r.ID))
		f := formsIn(list, listPath, list)
		w := e.post(f[0].action, f[0].values)
		mark(t, body(w), "plan")
		replace, form := formOf(t, body(w))
		if !steps.MatchString(strings.TrimPrefix(replace, "/")) {
			t.Errorf("%s only shows another plan, and the script takes it for a confirmation", replace)
		}
		w = e.post(replace, form)
		mark(t, body(w), "plan")
		page := body(w)
		for _, a := range firsts(rePostForm, page) {
			if step := strings.HasSuffix(a, "/subito"); step != steps.MatchString(a) {
				t.Errorf("%s: a step for the script: %v", a, !step)
			}
		}
		if _, _, n := e.adopter.counts(); n != 0 {
			t.Fatalf("%d sent before the confirmation", n)
		}
		action := fmt.Sprintf("/richieste/%d/collega/conferma", r.ID)
		confirms(t, action)
		w = e.post(action, map[string][]string{"piano": {tokenOf(t, w)}})
		mustStatus(t, w, http.StatusOK)
		mark(t, body(w), "done")
		add := body(e.get(fmt.Sprintf("/richieste/%d/torrent", r.ID)))
		mark(t, add, "") // a form to fill in, not a plan
		opens(t, add, true, fmt.Sprintf("richieste/%d/torrent", r.ID))
	})

	t.Run("cancel", func(t *testing.T) {
		e, client := newCancelEnv(t)
		rp := e.replacing(client)
		listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
		list := body(e.get(listPath))
		opens(t, list, true, fmt.Sprintf("richieste/%d/release/annulla", rp.r.ID))
		f := cancelFormsIn(list, listPath, list)
		w := e.post(f[0].action, f[0].values)
		mark(t, body(w), "plan")
		action, form := formOf(t, body(w))
		confirms(t, action)
		w = e.post(action, form)
		mustStatus(t, w, http.StatusOK)
		mark(t, body(w), "done")
	})

	t.Run("failed import", func(t *testing.T) {
		e, _, r, g := newFailedEnv(t)
		opens(t, body(e.get("/titolo/movie/192")), false, fmt.Sprintf("richieste/%d/import/risolvi", r.ID))
		listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
		opens(t, body(e.get(listPath)), true, fmt.Sprintf("richieste/%d/import/risolvi", r.ID))
		ways, page := waysOut(t, e, listPath, oldTitle, r.ID, g.ID)
		mark(t, page, "plan")
		opens(t, page, true, fmt.Sprintf("richieste/%d/import/piano", r.ID))
		way := wayOut(t, ways, "Scarta e cerca un'altra")
		w := e.post(way.action, way.values)
		mark(t, body(w), "plan")
		action, form := formOf(t, body(w))
		confirms(t, action)
		w = e.post(action, form)
		mustStatus(t, w, http.StatusOK)
		mark(t, body(w), "done")
	})

	t.Run("series", func(t *testing.T) {
		client := &seriesClient{cancelClient: &cancelClient{torrents: map[string]download.Torrent{}}}
		e := newEnvWith(t, func(o *Options) {
			o.Adopter = &requests.Service{Store: o.Store, TMDB: o.TMDB, Torrents: client, Indexer: magnetIndexer{packHash}, SavePath: "/downloads",
				Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		})
		r := e.addShow()
		if err := e.st.ReplaceFound(context.Background(), r.ID, 1, 0, []store.FoundRelease{{ReleaseID: "serie", Status: store.FoundFiltered,
			Title: "Chernobyl.S01-S02.ITA.1080p-GRP", Reason: "serie completa", ReasonCode: string(search.CodePackTaken), FoundAt: e.now}}); err != nil {
			t.Fatal(err)
		}
		listPath := fmt.Sprintf("/richieste/%d/release?stagione=1&episodio=0", r.ID)
		list := body(e.get(listPath))
		opens(t, list, true, fmt.Sprintf("richieste/%d/release/serie", r.ID))
		f := seriesFormsIn(list, listPath, list)
		w := e.post(f[0].action, f[0].values)
		mark(t, body(w), "plan")
		action, form := formOf(t, body(w))
		confirms(t, action)
		w = e.post(action, form)
		mustStatus(t, w, http.StatusOK)
		mark(t, body(w), "done")
	})

	t.Run("orphan", func(t *testing.T) {
		e, _, _, hash, _ := orphanEnv(t)
		opens(t, body(e.get("/orfani")), false, "orfani/"+hash+"/rimuovi")
		w := e.get("/orfani/" + hash + "/rimuovi?file=si&sotto=subito")
		mark(t, body(w), "plan")
		c := confirmForm.FindStringSubmatch(body(w))
		if c == nil {
			t.Fatal("no confirmation form")
		}
		confirms(t, c[1])
		w = e.post("/"+c[1], fields(c[2]))
		mustStatus(t, w, http.StatusOK)
		mark(t, body(w), "done")
	})

	t.Run("downloads", func(t *testing.T) {
		f := &fakeDownloads{items: []view.DownloadItem{manual('a', "Film", "/dl/Film", 1.2), manual('b', "Altro", "/dl/Altro", 1.2)},
			removeErr: map[string]error{hashOf('b'): download.ErrBusy}}
		e := dlEnv(t, f)
		opens(t, body(e.get("/download/t/"+hashOf('a'))), false, "download/elimina")
		page, plan := planOf(t, e, hashOf('a'))
		mark(t, page, "plan")
		confirms(t, "/download/elimina")
		mark(t, body(confirmRemoval(e, plan, false, false, hashOf('a'))), "done")
		_, plan = planOf(t, e, hashOf('b'))
		w := confirmRemoval(e, plan, false, false, hashOf('b'))
		mustContain(t, w, "Eliminazione non completata")
		mark(t, body(w), "failed")
	})
}

// «Elimina…» of the bar of the downloads is a button with no address: its
// script offers the plan to the window first, and goes to the page only when
// the window does not take it (a phone).
func TestTheBarOfTheDownloadsAsksTheWindowFirst(t *testing.T) {
	js := body(newEnv(t).get("/static/downloads.js"))
	ask := strings.Index(js, `window.eminenzaConfirm("download/elimina?h=" + hashes.join("&h=")`)
	page := strings.Index(js, `location.href = "download/elimina?"`)
	if ask < 0 || page < 0 || ask > page {
		t.Errorf("window at %d, page at %d: want the window first, then the page", ask, page)
	}
	if !strings.Contains(body(newEnv(t).get("/static/app.js")), "window.eminenzaConfirm = function") {
		t.Error("app.js does not offer the window to the other scripts")
	}
}

// The window hangs outside the body, which htmx copies and swaps when the browser goes back: inside it, the page came back
// locked and an outcome was lost. And a choice of the plan is loaded when it is made, before the button that confirms.
func TestTheWindowOutlivesTheBodyAndFollowsTheChoices(t *testing.T) {
	js := body(newEnv(t).get("/static/app.js"))
	for _, want := range []string{"document.documentElement.appendChild(dlg)", `window.addEventListener("popstate", leave)`, `closest("form.planchoice")`} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}
