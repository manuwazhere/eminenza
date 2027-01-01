package web

import (
	"regexp"
	"strings"
	"testing"
)

// A button with a free height takes its own room above and below: the one that a phone gives to every button (.btn, in the block of the narrow
// pages) does not show where the height is fixed, and made «Riscarica quello che manca» 42 px high beside the 30 of «Indietro» (message 692).
func TestAButtonWithAFreeHeightHasItsOwnRoom(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	found := 0
	for _, m := range regexp.MustCompile(`([^{}]*)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		sel, rule := strings.TrimSpace(m[1]), m[2]
		if !regexp.MustCompile(`^\.btn\.[a-z-]+$`).MatchString(sel) || !regexp.MustCompile(`(^|[;\s])height:\s*auto`).MatchString(rule) {
			continue
		}
		found++
		if !strings.Contains(rule, "padding-bottom: calc(.25rem + var(--ctl-lift)); padding-top: calc(.25rem + var(--ctl-drop))") {
			t.Errorf("%s has a free height and takes the room of every button: {%s}", sel, rule)
		}
	}
	if found == 0 {
		t.Error("no button with a free height found: the rule .btn.long is not there any more, or is written in another way")
	}
}
