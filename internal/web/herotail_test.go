package web

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The picture of the hero is one, and it scrolls with the page: it is taller than the hero, goes on under the rows and dissolves into the color of the page
// (a mask on the picture itself), under a veil that scrolls with the rows and never gets to the full color, so that neither a short row nor the end of the page
// leaves a black field. There is no second, fixed copy (it could only coincide with the first at the top of the page); CSS only.
func TestHeroPictureScrollsWithThePage(t *testing.T) {
	e := newEnv(t)
	css := e.get("/static/app.css").Body.String()

	// The hero does not clip what goes below it; main.home clips what goes past the page without making a scroll area.
	hero := css[strings.Index(css, ".hero {"):]
	hero = hero[:strings.Index(hero, "}")]
	if strings.Contains(hero, "overflow:") {
		t.Errorf("the hero clips what is below it: %s", hero)
	}
	if r := ruleOf(t, css, "main.home"); !strings.Contains(r, "overflow: clip") {
		t.Errorf("main.home does not clip the tail of the picture: %s", r)
	}
	// No fixed layer and no fixed background (Safari on iOS does not honour it): the picture moves with the page.
	if strings.Contains(css, "herotail") || strings.Contains(css, "background-attachment: fixed") {
		t.Error("a fixed layer of the picture is back")
	}
	bg := ruleOf(t, css, ".herobg")
	for _, want := range []string{"position: absolute", "top: 0", "min-height: calc(100% + "} {
		if !strings.Contains(bg, want) {
			t.Errorf(".herobg without %q: %s", want, bg)
		}
	}
	if strings.Contains(bg, "fixed") || strings.Contains(bg, "blur(") {
		t.Errorf(".herobg is fixed or blurred: %s", bg)
	}
	// The veil starts from a partial color, the one where the shade of the hero ends (see TestHeroShadeAndVeilMeetAtTheSamePartialColor), and never gets to the full one.
	veil := ruleOf(t, css, ".homebody::before")
	if !strings.Contains(veil, "linear-gradient(to bottom, color-mix(in srgb, var(--bg) ") || !strings.Contains(veil, "z-index: -1") || strings.Contains(veil, "fixed") {
		t.Errorf("veil of the page: %s", veil)
	}
	if strings.Contains(veil, "var(--bg) 100%") || strings.Contains(veil, "var(--bg) 9") {
		t.Errorf("the veil gets to the full color: %s", veil)
	}
	for _, m := range regexp.MustCompile(`var\(--bg\) (\d+)%`).FindAllStringSubmatch(veil, -1) {
		if n, _ := strconv.Atoi(m[1]); n > 90 {
			t.Errorf("a stop of the veil is %d%% of the page color: %s", n, veil)
		}
	}
	if m := regexp.MustCompile(`var\(--bg\)\s+\d+(rem|px)\)`).FindString(veil); m != "" {
		t.Errorf("the veil ends in the full color: %s", m)
	}

	// Every slide has its one picture and no other copy of it.
	h := body(e.get("/home/hero?s=0"))
	slides := strings.Count(h, `class="heroslide on"`)
	if slides < 2 {
		t.Fatalf("slides in the page of the hero: %d", slides)
	}
	if strings.Contains(h, "herotail") {
		t.Error("the slide still has a tail layer")
	}
	if n := strings.Count(h, `class="herobg"`); n != slides {
		t.Errorf("%d pictures for %d slides", n, slides)
	}
}

// The picture dissolves into the page color over its whole length: sharp over the top of the hero, partly dissolved at the bottom of the hero, and
// transparent at its end, so that there is no line where it ends. The mask is on the picture itself (with the prefix for Safari).
func TestHeroPictureDissolvesDownTheTail(t *testing.T) {
	e := newEnv(t)
	css := e.get("/static/app.css").Body.String()
	bg := ruleOf(t, css, ".herobg")
	for _, want := range []string{"-webkit-mask-image: linear-gradient(to bottom, var(--bg)", "mask-image: linear-gradient(to bottom, var(--bg)", "transparent 100%)"} {
		if !strings.Contains(bg, want) {
			t.Errorf(".herobg without %q: %s", want, bg)
		}
	}
	m := regexp.MustCompile(`var\(--bg\) (\d+)%`).FindStringSubmatch(bg)
	if m == nil {
		t.Fatalf("the mask of .herobg has no sharp stretch: %s", bg)
	}
	if n, _ := strconv.Atoi(m[1]); n > 60 {
		t.Errorf("the dissolution is too short: the picture is sharp down to %d%%", n)
	}
	// A middle stop at the bottom of the hero, partly transparent: the picture is darker as it goes down, not cut.
	if !strings.Contains(bg, "calc(var(--hero-h) + ") {
		t.Errorf("the mask has no stop at the bottom of the hero: %s", bg)
	}
}
