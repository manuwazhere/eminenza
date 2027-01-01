package cardigann

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func rowsSite(t *testing.T, rows int, edit func(*Definition)) *Engine {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "<html><table>")
		for i := range rows {
			fmt.Fprintf(w, `<tr class="riga"><td><a class="nome" href="/t/%d">Il Film %d %s!</a><a class="scarica" href="/d/%d">x</a></td><td class="dim">1 GB</td><td class="semi">1</td><td class="peer">1</td></tr>`,
				i, i, strings.Repeat("a", 28), i)
		}
		fmt.Fprint(w, "</table></html>")
	}))
	t.Cleanup(srv.Close)
	e, err := New(loadLogin(t, func(d *Definition) {
		d.Links, d.Login = []string{srv.URL + "/"}, nil
		if edit != nil {
			edit(d)
		}
	}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// The time of a search counts for each row, and the rows read stay.
func TestRowsStopWithTheTime(t *testing.T) {
	e := rowsSite(t, 300, func(d *Definition) {
		for i, f := range d.Search.Fields {
			if f.Name == "size" {
				// A regexp that goes on until its limit of 100 ms.
				d.Search.Fields[i].Filters = []Filter{{Name: "re_replace", Args: Args{"^(\\d+)+$", ""}}}
				d.Search.Fields[i].Selector.Text = ptr(Scalar(strings.Repeat("1", 40) + "x"))
				d.Search.Fields[i].Optional = true
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	rs, err := e.Search(ctx, Query{Keywords: "Film"})
	if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || len(rs) == 0 || len(rs) >= 300 || took > 3*time.Second {
		t.Errorf("%d releases in %s, %v: want the ones read in a second", len(rs), took, err)
	}
}

func TestRowsAndSelectorsHaveALimit(t *testing.T) {
	e := rowsSite(t, maxRows+50, nil)
	rs, err := e.Search(context.Background(), Query{})
	if err != nil || len(rs) != maxRows {
		t.Errorf("%d releases, %v, want %d", len(rs), err, maxRows)
	}
	for i := range 3 * maxSelectors {
		if _, err := e.compiled(fmt.Sprintf("a.c%d", i), vars{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(e.sels) > maxSelectors {
		t.Errorf("%d selectors kept, want at most %d", len(e.sels), maxSelectors)
	}
}

func TestSizesOutOfRangeAreNotKnown(t *testing.T) {
	for _, in := range []string{"99999999999999 PB", "-3 GB", "-1", strings.Repeat("9", 400)} {
		if n, err := parseSize(in); n != 0 || err != nil {
			t.Errorf("parseSize(%.20q) = %d, %v", in, n, err)
		}
	}
}
