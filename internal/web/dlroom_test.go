package web

import (
	"os"
	"strings"
	"testing"
)

// The room for the columns of the Download table is the width of the list less
// the box of the selection. Safari answers "auto" to getComputedStyle(<col>).width
// where Chromium gives the used width: read from the <col>, the box counted as 0
// and the columns were one box (40px) too wide for the list, so it scrolled
// sideways as soon as it opened. The width is read from the cell, as drawn.
func TestDownloadRoomDoesNotReadTheColumnStyle(t *testing.T) {
	b, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	i := strings.Index(js, "function colRoom()")
	if i < 0 {
		t.Fatal("colRoom not found")
	}
	body := js[i:]
	if j := strings.Index(body, "// the part of each column"); j > 0 {
		body = body[:j]
	}
	if strings.Contains(body, "getComputedStyle(sel)") || strings.Contains(body, "col.c-sel") {
		t.Error("the room reads the style of the <col> of the selection: Safari gives \"auto\" there")
	}
	for _, want := range []string{"function selWidth()", `th.c-sel`, "getBoundingClientRect().width"} {
		if !strings.Contains(body, want) {
			t.Errorf("the width of the selection box is not measured from its cell: %q missing", want)
		}
	}
	if !strings.Contains(body, "selWidth()") || !strings.Contains(body, "2.5 *") {
		t.Error("colRoom must subtract selWidth(), which falls back on the 2.5rem of the stylesheet")
	}
}
