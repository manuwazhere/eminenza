package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// R21d: the plan of «Elimina tutto…» of a show folds each season in a
// <details> closed, with its summary; the folder of its files once, then
// their names, all in the markup. The confirmation taken from the page
// stands for the plan with its groups.
func TestPlanOfAShowFoldsTheSeasons(t *testing.T) {
	e := newEnvWith(t, func(o *Options) {
		mk := o.NewDeleter
		o.NewDeleter = func(mode requests.DeleteMode) (*requests.Deleter, error) {
			d, err := mk(mode)
			if err == nil {
				d.TVDir = "/tv"
			}
			return d, err
		}
	})
	r := e.twoSeasons(false, 0)
	grabs, err := e.st.Grabs(context.Background(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, g := range grabs {
		for ep := 1; ep <= 3; ep++ {
			name := fmt.Sprintf("Chernobyl (2019) - S%02dE%02d.mkv", g.Season, ep)
			names = append(names, name)
			if err := e.st.AddImport(context.Background(), store.Import{RequestID: r.ID, GrabID: g.ID, Season: g.Season, Episode: ep, Source: "/downloads/x",
				Dest: fmt.Sprintf("/tv/Chernobyl (2019)/Season %02d/%s", g.Season, name), Method: "hardlink"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	page := body(e.get(fmt.Sprintf("/richieste/%d/elimina", r.ID)))
	details := regexp.MustCompile(`<details class="plangroup"([^>]*)><summary>([^<]*)</summary>`).FindAllStringSubmatch(page, -1)
	if len(details) != 2 {
		t.Fatalf("groups = %v, want one per season", details)
	}
	for i, d := range details {
		if strings.TrimSpace(d[1]) != "" {
			t.Errorf("group %d not closed: %q", i+1, d[1])
		}
		if want := fmt.Sprintf("Stagione %d: 3 file dalla libreria, 1 torrent con i file", i+1); d[2] != want {
			t.Errorf("summary %q, want %q", d[2], want)
		}
	}
	for _, n := range []int{1, 2} {
		if head := fmt.Sprintf(`<p class="plandir">dalla libreria, in /tv/Chernobyl (2019)/Season %02d:</p>`, n); !strings.Contains(page, head) {
			t.Errorf("no folder %q", head)
		}
	}
	for _, name := range names {
		if !strings.Contains(page, "<li>"+name+"</li>") {
			t.Errorf("no file %q in the markup", name)
		}
	}
	if strings.Contains(page, "<li>dalla libreria: ") {
		t.Error("a file of a show plain, with its whole path")
	}

	m := reConfirm.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no confirmation form")
	}
	form := url.Values{}
	for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
		form.Add(in[1], in[2])
	}
	at, _ := url.Parse("http://arr.lan/")
	action, _ := at.Parse(m[1])
	w := e.post(action.Path, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Richiesta eliminata")
}

// The hash a confirmation carries covers the files folded in a group: a
// plan with another file in a season is another plan.
func TestPlanHashCoversTheGroups(t *testing.T) {
	pt := func(name string) view.PlanText {
		return view.PlanText{Heading: "Richiesta 1", Sections: []view.Section{{Title: "Verrà rimosso:", Lines: []string{"la richiesta dal database"},
			Groups: []view.PlanGroup{{Summary: "Stagione 1: 1 file dalla libreria", Dirs: []view.PlanDir{{Head: "dalla libreria, in /tv/S/Season 01:", Dir: "/tv/S/Season 01", Names: []string{name}}}}}}}}
	}
	if planHash(pt("a.mkv")) == planHash(pt("b.mkv")) {
		t.Error("two plans with another file in a group have the same hash")
	}
}
