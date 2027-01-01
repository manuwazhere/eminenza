package web

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	reControl = regexp.MustCompile(`(?s)<(/?)(form|input|button)\b([^>]*)>([^<]*)`)
	reAttr    = regexp.MustCompile(`([a-z]+)(?:="([^"]*)")?`)
)

type control struct {
	tag, text string
	attr      map[string]string
	in        int // the form around it, -1 for none
}

// controlsOf are the forms, the fields and the buttons of a page, in order.
func controlsOf(page string) []control {
	var out []control
	in := -1
	for _, m := range reControl.FindAllStringSubmatch(page, -1) {
		if m[1] != "" {
			if m[2] == "form" {
				in = -1
			}
			continue
		}
		c := control{tag: m[2], text: strings.TrimSpace(m[4]), attr: map[string]string{}, in: in}
		for _, a := range reAttr.FindAllStringSubmatch(m[3], -1) {
			c.attr[a[1]] = html.UnescapeString(a[2])
		}
		if c.tag == "form" {
			in, c.in = len(out), -1
		}
		out = append(out, c)
	}
	return out
}

// press makes the choices (name, value) on the page and presses a button, as
// a browser without the script: the button sends the fields of its own form,
// also the ones elsewhere in the page that name it, in the order of the page.
func press(t *testing.T, e *env, page, button string, choices ...[2]string) *httptest.ResponseRecorder {
	t.Helper()
	cs := controlsOf(page)
	owner := func(c control) int {
		if id, ok := c.attr["form"]; ok {
			return slices.IndexFunc(cs, func(f control) bool { return f.tag == "form" && f.attr["id"] == id })
		}
		return c.in
	}
	for _, ch := range choices {
		i := slices.IndexFunc(cs, func(c control) bool {
			return c.attr["type"] == "radio" && c.attr["name"] == ch[0] && c.attr["value"] == ch[1]
		})
		if i < 0 {
			t.Fatalf("no choice %v in:\n%s", ch, page)
		}
		for _, c := range cs {
			if c.attr["type"] == "radio" && c.attr["name"] == ch[0] && owner(c) == owner(cs[i]) {
				delete(c.attr, "checked")
			}
		}
		cs[i].attr["checked"] = ""
	}
	b := slices.IndexFunc(cs, func(c control) bool { return c.tag == "button" && c.text == button })
	if b < 0 || owner(cs[b]) < 0 {
		t.Fatalf("no button %q with a form in:\n%s", button, page)
	}
	form := owner(cs[b])
	var sent []string // not url.Values: the order counts
	for _, c := range cs {
		_, checked := c.attr["checked"]
		if c.tag == "input" && owner(c) == form && (c.attr["type"] != "radio" || checked) {
			sent = append(sent, url.QueryEscape(c.attr["name"])+"="+url.QueryEscape(c.attr["value"]))
		}
	}
	method := cs[form].attr["method"]
	if m := cs[b].attr["formmethod"]; m != "" {
		method = m
	}
	to := "/" + cs[form].attr["action"]
	if method == "get" {
		return e.get(to + "?" + strings.Join(sent, "&"))
	}
	v, err := url.ParseQuery(strings.Join(sent, "&"))
	if err != nil {
		t.Fatal(err)
	}
	return e.post(to, v)
}

const choiceChanged = "Hai cambiato una scelta: niente è stato tolto. Questo è il piano di adesso: controllalo e conferma."

// A choice changed and «Rimuovi» pressed without «Aggiorna il piano»: the
// plan on the page is not the one of that choice, so nothing is removed and
// the plan of that choice comes back, in both ways and also below the
// minimum; confirmed, that one is carried out.
func TestOrphanChoiceChangedIsNotConfirmed(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		choice      [2]string
		plan        string // of the choice made
		goes, file  bool   // after the second «Rimuovi»: the torrent goes, the file stays
	}{
		{"the files stay", "?file=si&sotto=subito", [2]string{"file", "no"}, "solo il torrent: i file restano", true, true},
		{"the files go", "?file=no&sotto=subito", [2]string{"file", "si"}, "con i file: ", true, false},
		{"it seeds to the minimum", "?file=si&sotto=subito", [2]string{"sotto", "attendi"}, "resta a seminare fino al minimo", false, true},
		{"it goes now", "?file=si&sotto=attendi", [2]string{"sotto", "subito"}, "tolto subito, come scelto", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, eng, _, hash, film := orphanEnv(t)
			there := func() (bool, bool) {
				ts, err := eng.ListAll(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				_, err = os.Stat(film)
				return len(ts) == 1, err == nil
			}
			first := e.get("/orfani/" + hash + "/rimuovi" + tc.query)
			mustStatus(t, first, http.StatusOK)
			w := press(t, e, body(first), "Rimuovi", tc.choice)
			if torrent, file := there(); !torrent || !file {
				t.Fatalf("torrent there %v, file there %v: want both, the plan of the choice was not shown", torrent, file)
			}
			mustStatus(t, w, http.StatusConflict)
			mustContain(t, w, choiceChanged, tc.plan)
			mustNotContain(t, w, "Nel frattempo")

			w = press(t, e, body(w), "Rimuovi")
			mustStatus(t, w, http.StatusOK)
			if torrent, file := there(); torrent == tc.goes || file != tc.file {
				t.Errorf("confirmed: torrent there %v, file there %v, want %v, %v", torrent, file, !tc.goes, tc.file)
			}
		})
	}
}

// «Aggiorna il piano» still shows the plan of the choices, and removes
// nothing; a torrent that changed, with no choice changed, has its own words.
func TestOrphanPlanUpdatedByItsButton(t *testing.T) {
	e, eng, _, hash, _ := orphanEnv(t)
	w := press(t, e, body(e.get("/orfani/"+hash+"/rimuovi?file=no")), "Aggiorna il piano", [2]string{"file", "si"})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "resta a seminare fino al minimo")
	w = press(t, e, body(w), "Aggiorna il piano", [2]string{"sotto", "subito"})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "tolto subito, come scelto")
	mustNotContain(t, w, choiceChanged)

	old := regexp.MustCompile(`name="piano" value="[^"]*"`).ReplaceAllString(body(w), `name="piano" value="old"`)
	w = press(t, e, old, "Rimuovi")
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "Nel frattempo qualcosa è cambiato: niente è stato tolto.")
	mustNotContain(t, w, choiceChanged)
	if ts, _ := eng.ListAll(context.Background()); len(ts) != 1 {
		t.Errorf("torrents = %d, want 1", len(ts))
	}
}
