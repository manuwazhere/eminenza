package web

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The shade of the hero meets the veil of the home at the bottom of the hero: neither may be at the full
// color there (two ramps that touch at the full color make a dark line), and the strongest stretch is short.
func TestHeroShadeBottomRampIsShort(t *testing.T) {
	e := newEnv(t)
	css := e.get("/static/app.css").Body.String()
	shade := css[strings.Index(css, ".heroshade {"):]
	shade = shade[:strings.Index(shade, "}")]
	m := regexp.MustCompile(`to top, color-mix\(in srgb, var\(--bg\) (\d+)%, transparent\) 0%((?:, color-mix\(in srgb, var\(--bg\) \d+%, transparent\) \d+%)+), transparent (\d+)%`).FindStringSubmatch(shade)
	if m == nil {
		t.Fatalf("bottom ramp of the shade not found: %s", shade)
	}
	first, _ := strconv.Atoi(m[1])
	if first >= 100 {
		t.Errorf("the bottom of the shade is at the full color: %d%%", first)
	}
	stops := regexp.MustCompile(`var\(--bg\) (\d+)%, transparent\) (\d+)%`).FindAllStringSubmatch(m[2], -1)
	if len(stops) < 2 {
		t.Fatalf("the ramp needs intermediate stops: %v", stops)
	}
	prevAlpha, prevPos := first, 0
	for _, s := range stops {
		a, _ := strconv.Atoi(s[1])
		p, _ := strconv.Atoi(s[2])
		if a >= prevAlpha || p <= prevPos {
			t.Errorf("the ramp must fade out going up: %d%% at %d%% after %d%% at %d%%", a, p, prevAlpha, prevPos)
		}
		prevAlpha, prevPos = a, p
	}
	// The strongest stretch is short: the first stop after the bottom one is within 8% of the height, and weaker than 70%.
	if p, _ := strconv.Atoi(stops[0][2]); p > 8 {
		t.Errorf("the strongest stretch lasts to %d%%, it must end by 8%%", p)
	}
	if a, _ := strconv.Atoi(stops[0][1]); a > 70 {
		t.Errorf("second stop is %d%%, it must be 70%% or less", a)
	}
	if end, _ := strconv.Atoi(m[3]); end > 40 {
		t.Errorf("the ramp ends at %d%%", end)
	}
}

// The seam: the bottom of the shade and the start of the veil have the same partial color, both below the full
// color, and nothing else in either gets to it, so the picture goes down from the hero into the tail with no line.
func TestHeroShadeAndVeilMeetAtTheSamePartialColor(t *testing.T) {
	e := newEnv(t)
	css := e.get("/static/app.css").Body.String()
	shade := ruleOf(t, css, ".heroshade")
	veil := ruleOf(t, css, ".homebody::before")
	sm := regexp.MustCompile(`to top, color-mix\(in srgb, var\(--bg\) (\d+)%, transparent\) 0%`).FindStringSubmatch(shade)
	vm := regexp.MustCompile(`to bottom, color-mix\(in srgb, var\(--bg\) (\d+)%, transparent\) 0,`).FindStringSubmatch(veil)
	if sm == nil || vm == nil {
		t.Fatalf("seam not found: shade %v, veil %v", sm, vm)
	}
	if sm[1] != vm[1] {
		t.Errorf("the shade ends at %s%% and the veil starts at %s%%: they must be the same", sm[1], vm[1])
	}
	if n, _ := strconv.Atoi(sm[1]); n >= 100 || n < 50 {
		t.Errorf("the seam is %d%%: partial (50%% to 99%%)", n)
	}
	// Nowhere is a stop of either at the full color (a bare var(--bg) as a stop), on the phone too.
	mobile := css[strings.Index(css, "@media (max-width: 700px)"):]
	mobile = mobile[strings.Index(mobile, ".heroshade {"):]
	mobile = mobile[:strings.Index(mobile, "}")]
	for name, rule := range map[string]string{"shade": shade, "veil": veil, "phone shade": mobile} {
		bare := regexp.MustCompile(`color-mix\(in srgb, var\(--bg\) \d+%, transparent\)`).ReplaceAllString(rule, "")
		if strings.Contains(bare, "var(--bg)") {
			t.Errorf("a stop of the %s is the full color: %s", name, rule)
		}
	}
	if m := regexp.MustCompile(`to top, color-mix\(in srgb, var\(--bg\) (\d+)%, transparent\) 0%`).FindStringSubmatch(mobile); m == nil || m[1] != sm[1] {
		t.Errorf("the phone shade does not end at the same %s%%: %s", sm[1], mobile)
	}
}

// The phone shade has no left ramp: the continuation of that ramp under the hero (.homebody::after) must not be
// there, or it darkens the whole width below the edge of the hero and makes a step.
func TestHeroLeftContinuationIsNotOnThePhone(t *testing.T) {
	e := newEnv(t)
	css := e.get("/static/app.css").Body.String()
	if !strings.Contains(css, ".homebody::after {") {
		t.Fatal("the left continuation of the shade is gone")
	}
	at := strings.Index(css, ".homebody::after { display: none; }")
	if at < 0 {
		t.Fatal("the phone does not hide .homebody::after")
	}
	before := css[:at]
	if m := strings.LastIndex(before, "@media"); m < 0 || !strings.HasPrefix(before[m:], "@media (max-width: 700px)") || strings.Contains(before[m:], "\n}\n") {
		t.Error(".homebody::after is hidden outside the phone media query")
	}
}
