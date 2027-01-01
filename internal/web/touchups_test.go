package web

import (
	"regexp"
	"strings"
	"testing"
)

// The heads of the Download table are not cut with an ellipsis at 1280: each
// column is as wide as its head needs (measured in Chromium: the head, its
// arrow and the padding of the cell).
func TestDownloadHeadsFitTheirColumns(t *testing.T) {
	min, _ := dlMinima(t, dlCSS(t))
	for col, want := range map[string]float64{"dimensione": 6, "eta": 7.25, "peer": 5.9, "rapporto": 5.1} {
		if min[col] < want {
			t.Errorf("the column %s has a minimum of %vrem, its head needs %vrem", col, min[col], want)
		}
	}
}

// Cerca torrent at 1280, with the bar of the scroll or without, is not in the
// compact view: the threshold is above what the columns need (73.3rem) and
// under the box of a window 1280px wide with the bar (74.3rem).
func TestCercaTorrentCompactViewIsNotAtTheEdgeOf1280(t *testing.T) {
	m := regexp.MustCompile(`@container cttable \(width < ([\d.]+)rem\)`).FindStringSubmatch(dlCSS(t))
	if m == nil {
		t.Fatal("no container rule of Cerca torrent")
	}
	if got := remValue(t, m[1]+"rem"); got < 73.3 || got > 74.3 {
		t.Errorf("the compact view of Cerca torrent starts under %vrem, want between 73.3 and 74.3", got)
	}
}

// Until the picture of a slide of the home is there the hero is not the color
// of the page: a dark color of rest under the picture.
func TestHeroPictureHasAColorOfRest(t *testing.T) {
	css := dlCSS(t)
	i := strings.Index(css, "\n.herobg {")
	if i < 0 {
		t.Fatal("no .herobg")
	}
	rule := css[i : i+strings.Index(css[i:], "}")]
	if !strings.Contains(rule, "background-color:") {
		t.Errorf(".herobg has no color of rest: %s", rule)
	}
}
