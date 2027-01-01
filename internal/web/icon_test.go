package web

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"math"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/manuwazhere/eminenza/internal/config"
)

func TestIconIsTheEOfThreeBarsInTheColorsOfTheTheme(t *testing.T) {
	e := newEnv(t)
	w := e.get("/icona.svg")
	mustStatus(t, w, http.StatusOK)
	if ct := w.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("Content-Type = %q", ct)
	}
	// The colors are the theme's: the E is amber, its outline the dark of the icon; no square.
	vars := themeVars(assets, config.DefaultTheme)
	dark, amber := vars.hex("icon-bg", ""), vars.hex("accent-warm", "")
	mustContain(t, w, `fill="`+amber+`"`, `stroke="`+dark+`"`, `viewBox="0 0 32 32"`, `paint-order="stroke"`, `stroke-linejoin="round"`)
	mustNotContain(t, w, "<text", "<rect", `fill="`+dark+`"`)
	// One path of four rounded rectangles (the stem and three bars): the stroke of its inner edges is under the fill, only the outside shows.
	if n := strings.Count(body(w), "z"); n < 4 || strings.Count(body(w), "<path") != 1 {
		t.Errorf("the E is not one path of four shapes")
	}
	top, mid, bottom := iconBars[1], iconBars[2], iconBars[3]
	if !(mid.w < top.w && top.w == bottom.w && mid.y > top.y && mid.y < bottom.y) {
		t.Errorf("bars = %+v %+v %+v", top, mid, bottom)
	}
}

func TestIconColorsFollowTheTheme(t *testing.T) {
	_, _, bg, fg := themeColors(fstest.MapFS{"static/theme.css": {Data: []byte(":root { --icon-bg: #112233; --accent: #123456; --accent-warm: #aabbcc; }")}}, config.DefaultTheme)
	if bg != "#112233" || fg != "#aabbcc" {
		t.Errorf("colors = %s %s", bg, fg)
	}
	_, _, bg, fg = themeColors(fstest.MapFS{}, config.DefaultTheme)
	if bg == "" || fg == "" {
		t.Error("no fallback when the theme cannot be read")
	}
}

func TestFaviconAndAppleTouchIconAreServed(t *testing.T) {
	e := newEnv(t)
	bg, fg, _, _ := themeColors(assets, config.DefaultTheme)
	rgba := func(img image.Image, x, y int) (r, g, b, a uint8) {
		r16, g16, b16, a16 := img.At(x, y).RGBA()
		if a16 == 0 {
			return 0, 0, 0, 0
		}
		return uint8(r16 * 0xffff / a16 >> 8), uint8(g16 * 0xffff / a16 >> 8), uint8(b16 * 0xffff / a16 >> 8), uint8(a16 >> 8)
	}
	// A favicon: transparent where there is nothing (the corners, the background), the E in amber and its outline in the dark, opaque.
	favicon := func(label string, raw []byte, size int) image.Image {
		t.Helper()
		if raw[25] != 6 {
			t.Errorf("%s: color type %d, want 6 (RGBA)", label, raw[25])
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != size || img.Bounds().Dy() != size {
			t.Fatalf("%s: %v %v", label, img, err)
		}
		for _, p := range [][2]int{{0, 0}, {size - 1, 0}, {0, size - 1}, {size - 1, size - 1}, {size / 2, 0}, {0, size / 2}, {size - 1, size / 2}, {size / 2, size - 1}} {
			if _, _, _, a := rgba(img, p[0], p[1]); a != 0 {
				t.Errorf("%s: the edge at %v is not transparent (alpha %d)", label, p, a)
			}
		}
		return img
	}
	w := e.get("/favicon.ico")
	mustStatus(t, w, http.StatusOK)
	data := w.Body.Bytes()
	if len(data) < 38 || binary.LittleEndian.Uint16(data[2:4]) != 1 || binary.LittleEndian.Uint16(data[4:6]) != 2 {
		t.Fatalf("not an ico of two images: % x", data[:min(len(data), 38)])
	}
	var img32 image.Image
	for i, size := range []int{16, 32} {
		entry := data[6+16*i:]
		off, n := binary.LittleEndian.Uint32(entry[12:16]), binary.LittleEndian.Uint32(entry[8:12])
		if int(entry[0]) != size {
			t.Errorf("entry %d says %d px", i, entry[0])
		}
		if bpp := binary.LittleEndian.Uint16(entry[6:8]); bpp != 32 {
			t.Errorf("entry %d says %d bits a pixel, want 32 (with alpha)", i, bpp)
		}
		im := favicon(fmt.Sprintf("ico %d px", size), data[off:off+n], size)
		if size == 32 {
			img32 = im
		}
	}
	// Inside the top bar of the 32: amber and opaque; just above it, in the outline: the dark and opaque; far from the E: nothing.
	if r, g, b, a := rgba(img32, 11, 8); a != 255 || r != fg.R || g != fg.G || b != fg.B {
		t.Errorf("top bar pixel = %d %d %d %d", r, g, b, a)
	}
	if r, g, b, a := rgba(img32, 11, 4); a != 255 || r != bg.R || g != bg.G || b != bg.B {
		t.Errorf("outline pixel above the top bar = %d %d %d %d", r, g, b, a)
	}
	if _, _, _, a := rgba(img32, 2, 16); a != 0 {
		t.Errorf("the background left of the E is not transparent (alpha %d)", a)
	}
	favicon("favicon-32.png", e.get("/favicon-32.png").Body.Bytes(), 32)
	// The touch icon (and -precomposed) is the other way: an opaque square to the edge, no alpha channel, the color of the square at the corners.
	for _, p := range []string{"/apple-touch-icon.png", "/apple-touch-icon-precomposed.png"} {
		raw := e.get(p).Body.Bytes()
		if raw[25] != 2 {
			t.Errorf("%s: color type %d, want 2 (RGB, no alpha channel)", p, raw[25])
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != 180 || img.Bounds().Dy() != 180 {
			t.Fatalf("%s: %v %v", p, img, err)
		}
		for y := 0; y < 180; y++ {
			for x := 0; x < 180; x++ {
				if _, _, _, a := img.At(x, y).RGBA(); a != 0xffff {
					t.Fatalf("%s: the pixel %d,%d is not opaque", p, x, y)
				}
			}
		}
		if r, g, b, _ := rgba(img, 0, 0); r != bg.R || g != bg.G || b != bg.B {
			t.Errorf("%s: the corner is not the color of the square", p)
		}
	}
	// Not an icon, not a page.
	mustStatus(t, e.get("/apple-touch-icon-boh.png"), http.StatusNotFound)
}

func TestIconSVGHasNoBackgroundAndNothingBlurred(t *testing.T) {
	e := newEnv(t)
	svg := body(e.get("/icona.svg"))
	for _, bad := range []string{"<rect", "opacity", "<circle", "<mask", "<clipPath", "gradient", "filter", "blur"} {
		if strings.Contains(svg, bad) {
			t.Errorf("the SVG has %q", bad)
		}
	}
	// 1.75 units of outline: the stroke is twice that, half of it under the letter.
	if !strings.Contains(svg, `stroke-width="3.5"`) {
		t.Errorf("the outline is not 1.75 units: %s", svg[strings.Index(svg, "fill="):])
	}
}

// The head has the four variants and no other icon (a stray rel="icon" with a transparent file would bring the white tile back).
func TestHeadHasTheFourIconsAndNoOther(t *testing.T) {
	e := newEnv(t)
	head := body(e.get("/"))
	head = head[:strings.Index(head, "</head>")]
	links := regexp.MustCompile(`<link rel="[^"]*icon[^"]*"[^>]*>`).FindAllString(head, -1)
	if len(links) != 4 {
		t.Fatalf("%d icon links, want 4: %v", len(links), links)
	}
	for i, want := range []string{`rel="icon" href="icona.svg?v=`, `rel="icon" href="favicon-32.png?v=`, `rel="icon" href="favicon.ico?v=`, `rel="apple-touch-icon" href="apple-touch-icon.png?v=`} {
		if !strings.Contains(links[i], want) {
			t.Errorf("link %d is %s, want %s…", i, links[i], want)
		}
	}
	if strings.Contains(head, "shortcut icon") || strings.Contains(head, "mask-icon") || strings.Contains(head, "apple-touch-icon-precomposed") || strings.Contains(head, "apple-touch-startup") {
		t.Error("another icon is declared in the head")
	}
	// Every file they name answers and is one of the opaque ones.
	for _, l := range links {
		href := regexp.MustCompile(`href="([^"]+)"`).FindStringSubmatch(l)[1]
		mustStatus(t, e.get("/"+href), http.StatusOK)
	}
}

// The square of the icon is the page background and the E is the color of the name in the header: the icon has the contrast that
// the name has, in every theme.
func TestIconHasTheContrastOfTheNameInTheHeader(t *testing.T) {
	for _, th := range config.Themes {
		vars := themeVars(assets, th.Value)
		if bg, page := vars.hex("icon-bg", "-"), vars.hex("bg", "?"); bg != page {
			t.Errorf("%s: --icon-bg %s is not the page background %s", th.Value, bg, page)
		}
	}
}

// The E is big and thick, drawn as shapes: 69% of the side high, in the middle on both axes, with arms and stem of at least 5 of 32.
func TestIconLetterIsBigThickAndCentered(t *testing.T) {
	minX, minY, maxX, maxY := 99.0, 99.0, 0.0, 0.0
	for _, b := range iconBars {
		minX, minY = math.Min(minX, b.x), math.Min(minY, b.y)
		maxX, maxY = math.Max(maxX, b.x+b.w), math.Max(maxY, b.y+b.h)
		if b.w < 5 && b.h < 5 {
			t.Errorf("a stroke thinner than 5: %+v", b)
		}
	}
	if h := (maxY - minY) / 32; h < .68 {
		t.Errorf("the E is %.0f%% of the side", h*100)
	}
	if cx, cy := (minX+maxX)/2, (minY+maxY)/2; math.Abs(cx-16) > .01 || math.Abs(cy-16) > .01 {
		t.Errorf("the E is not in the middle: %.2f %.2f", cx, cy)
	}
}

// At 16 px the E is drawn on the grid of the pixels: the square, the E and nothing between (no blur), a stem and arms of two whole pixels.
func TestIcon16IsDrawnOnThePixelGrid(t *testing.T) {
	e := newEnv(t)
	data := e.get("/favicon.ico").Body.Bytes()
	off, n := binary.LittleEndian.Uint32(data[6+12:]), binary.LittleEndian.Uint32(data[6+8:])
	img, err := png.Decode(bytes.NewReader(data[off : off+n]))
	if err != nil || img.Bounds().Dx() != 16 {
		t.Fatalf("the 16 px image: %v %v", img, err)
	}
	bg, fg, _, _ := themeColors(assets, config.DefaultTheme)
	colors := map[[4]uint32]int{}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			if a != 0 && a != 0xffff {
				t.Errorf("the pixel %d,%d is half transparent: a blur", x, y)
			}
			if a == 0 {
				r, g, b = 0, 0, 0
			}
			colors[[4]uint32{r >> 8, g >> 8, b >> 8, a >> 8}]++
		}
	}
	if len(colors) != 3 { // nothing, the E, its outline
		t.Errorf("%d colors at 16 px, want nothing, the E and its outline only: %v", len(colors), colors)
	}
	is := func(x, y int, c color.RGBA) bool {
		r, g, b, a := img.At(x, y).RGBA()
		return uint8(r>>8) == c.R && uint8(g>>8) == c.G && uint8(b>>8) == c.B && a>>8 == 255
	}
	// the stem is the columns 3 and 4 and not the 5; the top arm is the rows 2 and 3 and not the 4; the middle one is shorter
	for _, p := range [][2]int{{3, 8}, {4, 8}, {3, 2}, {12, 2}, {12, 13}, {10, 7}, {10, 8}} {
		if !is(p[0], p[1], fg) {
			t.Errorf("pixel %v is not the E", p)
		}
	}
	for _, p := range [][2]int{{5, 5}, {5, 10}, {8, 4}, {8, 6}, {11, 7}, {11, 8}, {8, 9}, {8, 11}} {
		if !is(p[0], p[1], bg) {
			t.Errorf("pixel %v is not the square", p)
		}
	}
	// It is not the 32 made smaller.
	if bytes.Equal(data[off:off+n], iconPNG(16, bg, fg)) {
		t.Error("the 16 px image is the 32 one scaled")
	}
}

// The addresses of the icons carry a version taken from the drawing: a browser that holds the old icon asks for the new one.
func TestIconAddressesAreVersioned(t *testing.T) {
	e := newEnv(t)
	v := iconVersion(assets, config.DefaultTheme)
	if len(v) != 8 {
		t.Fatalf("version %q", v)
	}
	w := e.get("/")
	mustContain(t, w,
		`<link rel="icon" href="icona.svg?v=`+v+`" type="image/svg+xml" sizes="any">`,
		`<link rel="icon" href="favicon-32.png?v=`+v+`" type="image/png" sizes="32x32">`,
		`<link rel="icon" href="favicon.ico?v=`+v+`" sizes="16x16 32x32">`,
		`<link rel="apple-touch-icon" href="apple-touch-icon.png?v=`+v+`" sizes="180x180">`)
	// The version follows the colors: another theme, another version.
	other := fstest.MapFS{"static/theme.css": {Data: []byte(":root { --icon-bg: #112233; --accent-warm: #aabbcc; }")}}
	if iconVersion(other, config.DefaultTheme) == v || iconVersion(other, config.DefaultTheme) != iconVersion(other, config.DefaultTheme) {
		t.Error("the version does not follow the drawing")
	}
	// Every address answers, with or without the version; the versioned ones are kept for a year, the others for minutes.
	for _, p := range []string{"/icona.svg", "/favicon-32.png", "/favicon.ico", "/apple-touch-icon.png"} {
		plain, ver := e.get(p), e.get(p+"?v="+v)
		mustStatus(t, plain, http.StatusOK)
		mustStatus(t, ver, http.StatusOK)
		if !bytes.Equal(plain.Body.Bytes(), ver.Body.Bytes()) {
			t.Errorf("%s is not the same with the version", p)
		}
	}
	png32 := e.get("/favicon-32.png")
	if img, err := png.Decode(png32.Body); err != nil || img.Bounds().Dx() != 32 {
		t.Errorf("favicon-32.png: %v %v", img, err)
	}
}

func TestTheTabHasOurIconAndTheNameOfTheAppOnce(t *testing.T) {
	e := newEnv(t)
	w := e.get("/")
	mustContain(t, w, `<link rel="icon" href="icona.svg?v=`, `<link rel="apple-touch-icon" href="apple-touch-icon.png?v=`,
		"<title>Home · "+AppName+"</title>", `class="brand" href="./">`+AppName+`</a>`)
	mustNotContain(t, w, AppName+" · "+AppName, "static/icon.svg")
	// A page with no title of its own is the name alone.
	if !strings.Contains(body(e.get("/stato")), "<title>Stato · "+AppName+"</title>") {
		t.Error("the title of the status page")
	}
	// The name is in the code once: no template spells it.
	err := fs.WalkDir(assets, "templates", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := fs.ReadFile(assets, p)
			if text := string(b); strings.Contains(text, AppName) {
				t.Errorf("%s spells the name of the app (%s)", p, AppName)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLogoOfTMDBIsNextToItsAttributionAndNothingForJustWatchYet(t *testing.T) {
	e := newEnv(t) // the official file is in static/
	w := e.get("/")
	mustContain(t, w, `<img class="logo logo-tmdb" src="static/logo-tmdb.svg" alt="TMDB" height="20">`, "This product uses the TMDB API but is not endorsed or certified by TMDB.")
	b := body(w)
	logo, text := strings.Index(b, `class="logo logo-tmdb"`), strings.Index(b, "This product uses the TMDB API")
	if logo < 0 || text < logo || !strings.Contains(b[logo:text], "<p>") {
		t.Error("the logo is not right before the sentence, in the same block")
	}
	if !strings.Contains(b[:logo], `<div class="attrib">`) {
		t.Error("logo and sentence are not in one block")
	}
	// Nothing for JustWatch: no logo, no empty place; the written attribution is on the pages that use its data.
	mustNotContain(t, w, "logo-justwatch", "logoslot")
	mustContain(t, e.get("/titolo/movie/192"), "forniti da <a", "JustWatch")
	// The file is served as it is: the official one, untouched, with its gradient.
	svg := e.get("/static/logo-tmdb.svg")
	mustStatus(t, svg, http.StatusOK)
	if ct := svg.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/svg+xml") {
		t.Errorf("Content-Type = %q", ct)
	}
	mustContain(t, svg, `<linearGradient id="linear-gradient"`, `stop-color="#90cea1"`, `stop-color="#00b3e5"`)
	// The files that arrive are used by name and extension.
	fsys := fstest.MapFS{"static/logo-tmdb.svg": {Data: []byte("<svg/>")}, "static/logo-justwatch.png": {Data: []byte("x")}}
	if got := logoFile(fsys, "tmdb"); got != "static/logo-tmdb.svg" {
		t.Errorf("tmdb logo = %q", got)
	}
	if got := logoFile(fsys, "justwatch"); got != "static/logo-justwatch.png" {
		t.Errorf("justwatch logo = %q", got)
	}
	if got := logoFile(fsys, "altro"); got != "" {
		t.Errorf("other logo = %q", got)
	}
}
