package web

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/manuwazhere/eminenza/internal/config"
)

// The site is an app for a phone: the manifest the page names, its addresses
// relative, its colors those of the theme, its icons as big as they say.
func TestTheManifest(t *testing.T) {
	e := newEnv(t)
	link := regexp.MustCompile(`<link rel="manifest" href="([^"]+)">`).FindStringSubmatch(e.get("/").Body.String())
	if link == nil {
		t.Fatal("the page names no manifest")
	}
	w := e.get("/" + link[1])
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/manifest+json" || w.Header().Get("Cache-Control") != "no-cache" || link[1] != "manifest.webmanifest" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	var m struct {
		Name, Display, Lang, ID, Scope string
		Start                          string `json:"start_url"`
		Theme                          string `json:"theme_color"`
		Background                     string `json:"background_color"`
		Icons                          []struct{ Src, Sizes, Type, Purpose string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != AppName || m.Display != "standalone" || m.Lang != "it" || m.ID != "./" || m.Scope != "./" || m.Start != "./" || m.Theme != pageColor(assets, config.DefaultTheme) || m.Background != m.Theme {
		t.Errorf("%+v", m)
	}
	mustContain(t, e.get("/"), `<meta name="theme-color" content="`+m.Theme+`">`)
	want := []string{"192x192 any", "512x512 any", "512x512 maskable"}
	if len(m.Icons) != len(want) {
		t.Fatalf("%d icons", len(m.Icons))
	}
	_, fg, _, _ := themeColors(assets, config.DefaultTheme)
	for i, ic := range m.Icons {
		if ic.Sizes+" "+ic.Purpose != want[i] || strings.HasPrefix(ic.Src, "/") || !strings.Contains(ic.Src, "?v="+iconVersion(assets, config.DefaultTheme)) {
			t.Errorf("%+v", ic)
		}
		img, err := png.Decode(bytes.NewReader(e.get("/" + ic.Src).Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		side := img.Bounds().Dx()
		if !strings.HasPrefix(ic.Sizes, strings.Split(ic.Sizes, "x")[1]) || side != img.Bounds().Dy() || ic.Sizes[:3] != map[int]string{192: "192", 512: "512"}[side] {
			t.Errorf("%s is %d wide", ic.Src, side)
		}
		if ic.Purpose != "maskable" {
			continue
		}
		// The whole E is in the circle of the central 80%.
		for y := range side {
			for x := range side {
				r, _, _, _ := img.At(x, y).RGBA()
				dx, dy := float64(x)+.5-float64(side)/2, float64(y)+.5-float64(side)/2
				if uint8(r>>8) == fg.R && dx*dx+dy*dy > .16*float64(side*side) {
					t.Fatalf("the E is cut at %d,%d", x, y)
				}
			}
		}
	}
	if pageColor(fstest.MapFS{"static/theme.css": {Data: []byte(":root { --bg: #112233; }")}}, config.DefaultTheme) != "#112233" {
		t.Error("the color does not follow the theme")
	}
}

// The name and the mode of the icon on a phone stay right even when the browser
// makes it without having read the manifest: it takes them from these two lines
// (Chromium, shortcut_info.cc), and without them it takes the title of the page
// and a window with a bar.
func TestTheIconWithoutTheManifest(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/", "/impostazioni"} {
		body := e.get(path).Body.String()
		for _, line := range []string{
			`<meta name="application-name" content="Eminenza">`,
			`<meta name="mobile-web-app-capable" content="yes">`,
		} {
			if strings.Count(body, line) != 1 {
				t.Errorf("%s: %s is there %d times, want 1", path, line, strings.Count(body, line))
			}
		}
	}
}
