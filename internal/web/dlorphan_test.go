package web

import (
	"context"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
)

var (
	dlDetailHref   = regexp.MustCompile(`href="(download/t/[0-9a-f]+)"`)
	orphanLinkHref = regexp.MustCompile(`href="(orfani/[0-9a-f]+/collega)"`)
)

// A torrent of the requests left without its request («Solo la richiesta»)
// is an orphan in the Download section too: the list says so, the panel,
// the plan of the removal and «Collega» lead to the page of the orphans,
// never to a request (richieste/0); following those addresses as the page
// gives them, the orphan is removed with its file.
func TestDownloadsOrphanLeadsToOrphanPages(t *testing.T) {
	e, eng, _, hash, film := orphanEnv(t)

	list := body(e.get("/download"))
	if !strings.Contains(list, "orfano: nessuna richiesta") || strings.Contains(list, ">di una richiesta<") {
		t.Fatalf("note of the orphan in the list:\n%s", list)
	}
	m := dlDetailHref.FindStringSubmatch(list)
	if m == nil || !strings.Contains(m[1], hash) {
		t.Fatalf("no panel of the orphan in the list:\n%s", list)
	}

	panel := body(e.get("/" + m[1]))
	mustContainStr(t, panel, "<dt>Ruolo</dt><dd>orfano: nessuna richiesta (pagina Orfani)</dd>", `href="orfani"`)
	if strings.Contains(panel, "richieste/0") || strings.Contains(panel, "download/elimina?h=") {
		t.Errorf("the panel leads to a request or to the plan of the Download section:\n%s", panel)
	}
	link := orphanLinkHref.FindStringSubmatch(panel)
	if link == nil || !strings.Contains(link[1], hash) {
		t.Fatalf("no «Collega» of the orphan in the panel:\n%s", panel)
	}
	w := e.get("/" + link[1])
	mustStatus(t, w, http.StatusOK)
	rm := orphanRemoveHref.FindStringSubmatch(panel)
	if rm == nil || !strings.Contains(rm[1], hash) {
		t.Fatalf("no «Rimuovi» of the orphan in the panel:\n%s", panel)
	}
	mustContain(t, e.get("/"+rm[1]), "Rimuovi un torrent orfano")

	// «Collega» of the Download section leads to that of the orphans.
	w = e.get("/download/collega?h=" + hash)
	if to := afterRedirectFrom(t, "/download/collega", w); to != "/orfani/"+hash+"/collega" {
		t.Errorf("«Collega» of the Download section leads to %s", to)
	}

	// The plan of the removal, from the selection of the list (the address
	// of the script, as for «Elimina…» of a torrent): a group of the
	// orphans, whose «Rimuovi…» is the plan of the orphans.
	sel := dlRemoveHrefOf(t, hash)
	plan := body(e.get("/" + sel))
	mustContainStr(t, plan, "Torrent orfani")
	if strings.Contains(plan, "richieste/0") || strings.Contains(plan, "Torrent di una richiesta") || strings.Contains(plan, `action="download/elimina"`) {
		t.Errorf("the plan treats the orphan as a torrent of a request or removes it here:\n%s", plan)
	}
	rm = orphanRemoveHref.FindStringSubmatch(plan)
	if rm == nil || !strings.Contains(rm[1], hash) {
		t.Fatalf("no «Rimuovi…» in the plan:\n%s", plan)
	}
	choice := e.get("/" + rm[1] + "?file=si&sotto=subito")
	mustContain(t, choice, "con i file: ")
	c := confirmForm.FindStringSubmatch(body(choice))
	if c == nil {
		t.Fatalf("no confirmation form:\n%s", body(choice))
	}
	mustStatus(t, e.post("/"+c[1], fields(c[2])), http.StatusOK)
	if _, err := os.Stat(film); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
	if ts, _ := eng.ListAll(context.Background()); len(ts) != 0 {
		t.Errorf("torrents = %+v, want none", ts)
	}
}

// dlRemoveHrefOf is the address the script of the list opens for the
// removal of the selected torrents (downloads.js: "download/elimina?" and
// one h per torrent).
func dlRemoveHrefOf(t *testing.T, hash string) string {
	t.Helper()
	js, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), `location.href = "download/elimina?" + q.toString();`) {
		t.Fatal("the script of the list no longer opens download/elimina?h=…")
	}
	return "download/elimina?h=" + hash
}
