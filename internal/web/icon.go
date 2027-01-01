package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
)

// AppName is the name of the app as the pages write it (the title of the tab,
// the brand in the header). It is written here and nowhere else.
const AppName = "Eminenza"

// The icon of the app: a letter E (three bars, the middle one shorter), in the colors
// that theme.css gives to the theme in force (--icon-bg, the dark one, and --accent-warm,
// the amber of most), which are read from there so that the look has one source.
//
// EXPERIMENT (6q; `git revert` of its commit brings back the opaque favicons of 6p):
// the FAVICONS (the SVG, favicon-32.png, the two images of favicon.ico) have no square:
// the background is transparent and only the amber E is there, with a thin outline in
// the dark color, so that it is read on a light bar (amber alone on white is 1.9:1)
// and is not seen on a dark one. The idea: Safari draws a light contour around a
// favicon with an opaque background, and the transparent ones (the one of Proxmox)
// have none. The TOUCH ICON (180 px, and -precomposed) stays a plain opaque square,
// to the edge, with no alpha channel at all: Favorites and the Home screen use it, and
// there a transparent pixel is filled with white or black by the system.
//
// The geometry is in a square of 32 units.
type iconRect struct{ x, y, w, h, r float64 }

// The E fills 69% of the side (22 of 32) and 53% of it across, with arms of 5 and a stem of 5.5:
// thick enough to be seen at 16 px in a tab. It is in the middle of the square on both axes.
var iconBars = []iconRect{
	{7.5, 5, 5.5, 22, .8},  // the stem
	{7.5, 5, 17, 5, .8},    // the top bar
	{7.5, 13.5, 13, 5, .8}, // the middle bar, the shortest
	{7.5, 22, 17, 5, .8},   // the bottom bar
}

// At 16 px the E is not the 32 one made smaller: it is drawn on the grid of the pixels, with whole pixels (a stem and arms of 2),
// 12 of the 16 high and 10 across, with no blur. Same letter, built for the size.
var iconBars16 = []iconRect{
	{3, 2, 2, 12, 0},  // the stem
	{3, 2, 10, 2, 0},  // the top bar
	{3, 7, 8, 2, 0},   // the middle bar, the shortest
	{3, 12, 10, 2, 0}, // the bottom bar
}

// themeColors are the background and the ink of the icon in a theme.
func themeColors(fsys fs.FS, theme string) (bg, fg color.RGBA, bgHex, fgHex string) {
	vars := themeVars(fsys, theme)
	bgHex, fgHex = vars.hex("icon-bg", "#13213a"), vars.hex("accent-warm", "#ecb94c")
	parse := func(h string) color.RGBA {
		n, _ := strconv.ParseUint(h[1:], 16, 32)
		return color.RGBA{uint8(n >> 16), uint8(n >> 8), uint8(n), 255}
	}
	return parse(bgHex), parse(fgHex), bgHex, fgHex
}

// iconOutline is the width of the outline of the E in the favicons, in units of the 32 of the drawing:
// 1.75 (a pixel and three quarters at 32 px, a little under one at 16 when the SVG is scaled down).
const iconOutline = 1.75

// roundRectPath is the outline of a rounded rectangle, as a path.
func roundRectPath(r iconRect) string {
	return fmt.Sprintf("M%g %gH%gA%g %g 0 0 1 %g %gV%gA%g %g 0 0 1 %g %gH%gA%g %g 0 0 1 %g %gV%gA%g %g 0 0 1 %g %gz",
		r.x+r.r, r.y, r.x+r.w-r.r, r.r, r.r, r.x+r.w, r.y+r.r, r.y+r.h-r.r, r.r, r.r, r.x+r.w-r.r, r.y+r.h, r.x+r.r,
		r.r, r.r, r.x, r.y+r.h-r.r, r.y+r.r, r.r, r.r, r.x+r.r, r.y)
}

// iconSVG draws the favicon: no square, the E in one path, with the outline as a stroke painted under the fill
// (paint-order="stroke"), so that only the half of it that is outside the letter shows.
func iconSVG(bgHex, fgHex string) []byte {
	var d strings.Builder
	for _, r := range iconBars {
		d.WriteString(roundRectPath(r))
	}
	return []byte(fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><path d="%s" fill="%s" stroke="%s" stroke-width="%g" stroke-linejoin="round" paint-order="stroke"/></svg>`,
		d.String(), fgHex, bgHex, 2*iconOutline))
}

// iconVersion is a short name for the look of the icon: the hash of the drawing
// with the colors of the theme. It goes in the addresses of the icons (?v=…), so
// that a browser that keeps the old one (Safari does, for a long time) asks again
// as soon as the icon changes, and never before.
func iconVersion(fsys fs.FS, theme string) string {
	bg, fg, bgHex, fgHex := themeColors(fsys, theme)
	h := sha256.New()
	h.Write(iconSVG(bgHex, fgHex))
	h.Write(iconPixels16(bg, fg))           // the 16 px one is its own drawing
	h.Write([]byte(pageColor(fsys, theme))) // the manifest has it
	return hex.EncodeToString(h.Sum(nil)[:4])
}

// inRound reports whether the point is inside the rounded rectangle.
func inRound(px, py float64, r iconRect) bool {
	if px < r.x || px > r.x+r.w || py < r.y || py > r.y+r.h {
		return false
	}
	cx := min(max(px, r.x+r.r), r.x+r.w-r.r)
	cy := min(max(py, r.y+r.r), r.y+r.h-r.r)
	dx, dy := px-cx, py-cy
	return dx*dx+dy*dy <= r.r*r.r
}

// iconFavicon draws the favicon at size pixels (32): transparent, the E in fg with an outline of bg, 4x4 samples a pixel so that
// the edges are smooth. The colors of the edge pixels are mixed by the share of samples of each, the alpha is the share covered.
func iconFavicon(size int, bg, fg color.RGBA) []byte {
	const n = 4
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	scale := 32 / float64(size)
	o := iconOutline
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var rs, gs, bs, as float64
			for sy := 0; sy < n; sy++ {
				for sx := 0; sx < n; sx++ {
					px, py := (float64(x)+(float64(sx)+.5)/n)*scale, (float64(y)+(float64(sy)+.5)/n)*scale
					var c color.RGBA
					covered := false
					for _, r := range iconBars {
						if inRound(px, py, r) {
							c, covered = fg, true
							break
						}
					}
					if !covered {
						for _, r := range iconBars {
							if inRound(px, py, iconRect{r.x - o, r.y - o, r.w + 2*o, r.h + 2*o, r.r + o}) {
								c, covered = bg, true
								break
							}
						}
					}
					if covered {
						rs, gs, bs, as = rs+float64(c.R), gs+float64(c.G), bs+float64(c.B), as+1
					}
				}
			}
			if as > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(rs / as), uint8(gs / as), uint8(bs / as), uint8(255 * as / (n * n))})
			}
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

// iconPNG draws the icon at size pixels, with 4x4 samples a pixel so that the
// edges are smooth.
// The touch icon: the square fills the image to the corners and every pixel is opaque (see the note on the icon above).
func iconPNG(size int, bg, fg color.RGBA) []byte { return iconSquare(size, 1, bg, fg) }

// maskScale is how big the E is in the maskable icon, for the 1 of the others: a
// phone cuts the icon to its own shape, and only the circle of the central 80%
// is sure to stay. At 1 the corners of the E are out of it.
const maskScale = .8

// iconSquare is iconPNG with the E made smaller around the middle.
func iconSquare(size int, letter float64, bg, fg color.RGBA) []byte {
	const n = 4
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	square := iconRect{0, 0, 32, 32, 0}
	scale := 32 / float64(size)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var rs, gs, bs, as float64
			for sy := 0; sy < n; sy++ {
				for sx := 0; sx < n; sx++ {
					px, py := (float64(x)+(float64(sx)+.5)/n)*scale, (float64(y)+(float64(sy)+.5)/n)*scale
					if !inRound(px, py, square) {
						continue
					}
					c := bg
					for _, r := range iconBars {
						if inRound(16+(px-16)/letter, 16+(py-16)/letter, r) {
							c = fg
							break
						}
					}
					rs, gs, bs, as = rs+float64(c.R), gs+float64(c.G), bs+float64(c.B), as+1
				}
			}
			if as > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(rs / as), uint8(gs / as), uint8(bs / as), uint8(255 * as / (n * n))})
			}
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

// iconPixels16 draws the favicon at 16 px on the grid of the pixels: every pixel is wholly the E (fg), its outline (bg, one pixel
// wide, all around, corners too) or nothing (transparent); no blur.
func iconPixels16(bg, fg color.RGBA) []byte {
	const size = 16
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	inE := func(x, y int) bool {
		for _, r := range iconBars16 {
			if inRound(float64(x)+.5, float64(y)+.5, r) {
				return true
			}
		}
		return false
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			switch {
			case inE(x, y):
				img.SetNRGBA(x, y, color.NRGBA{fg.R, fg.G, fg.B, 255})
			case inE(x-1, y-1) || inE(x, y-1) || inE(x+1, y-1) || inE(x-1, y) || inE(x+1, y) || inE(x-1, y+1) || inE(x, y+1) || inE(x+1, y+1):
				img.SetNRGBA(x, y, color.NRGBA{bg.R, bg.G, bg.B, 255})
			}
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

// iconICO wraps PNGs in an ico file (browsers read the one that suits).
func iconICO(sizes []int, pngs [][]byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))}) // reserved, type icon, how many
	offset := 6 + 16*len(sizes)
	for i, size := range sizes {
		b.Write([]byte{byte(size), byte(size), 0, 0})          // width, height, no palette, reserved
		binary.Write(&b, binary.LittleEndian, []uint16{1, 32}) // planes, bits per pixel: 32, with alpha (the favicons are transparent)
		binary.Write(&b, binary.LittleEndian, uint32(len(pngs[i])))
		binary.Write(&b, binary.LittleEndian, uint32(offset)) // where the image starts
		offset += len(pngs[i])
	}
	for _, p := range pngs {
		b.Write(p)
	}
	return b.Bytes()
}

// manifest makes of the site an app on the home screen of a phone, with no bar
// of the browser (message 660, 5). Every address is relative to it, so that it
// works under a path too; the colors are those of the theme.
func manifest(fsys fs.FS, theme string) []byte {
	type icon struct {
		Src     string `json:"src"`
		Sizes   string `json:"sizes"`
		Type    string `json:"type"`
		Purpose string `json:"purpose"`
	}
	v := "?v=" + iconVersion(fsys, theme)
	bg := pageColor(fsys, theme)
	b, _ := json.MarshalIndent(struct { // strings only: it cannot fail
		Name       string `json:"name"`
		Short      string `json:"short_name"`
		ID         string `json:"id"`
		Start      string `json:"start_url"`
		Scope      string `json:"scope"`
		Display    string `json:"display"`
		Lang       string `json:"lang"`
		Theme      string `json:"theme_color"`
		Background string `json:"background_color"`
		Icons      []icon `json:"icons"`
	}{AppName, AppName, "./", "./", "./", "standalone", "it", bg, bg, []icon{
		{"icona-192.png" + v, "192x192", "image/png", "any"},
		{"icona-512.png" + v, "512x512", "image/png", "any"},
		{"icona-512-maskable.png" + v, "512x512", "image/png", "maskable"},
	}}, "", "  ")
	return b
}

// pageColor is the background of the pages (--bg), for the bars of a phone.
func pageColor(fsys fs.FS, theme string) string { return themeVars(fsys, theme).hex("bg", "#13213a") }

// icons serves the icon of the app: /icona.svg, /favicon.ico (browsers ask
// for it even when the page names another icon) and /apple-touch-icon.png. An
// address with the version of a theme is always the icon of that theme, also
// when another one is in force by now: a browser keeps it for a year. Without
// it the icon is the one of the theme in force.
func (s *Server) icons(w http.ResponseWriter, r *http.Request) {
	theme, versioned := s.theme(), false
	if v := r.URL.Query().Get("v"); v != "" {
		for _, t := range config.Themes {
			if iconVersion(s.files, t.Value) == v {
				theme, versioned = t.Value, true
				break
			}
		}
	}
	bg, fg, bgHex, fgHex := themeColors(s.files, theme)
	var body []byte
	var ctype string
	switch r.URL.Path {
	case "/icona.svg":
		body, ctype = iconSVG(bgHex, fgHex), "image/svg+xml"
	case "/favicon-32.png":
		body, ctype = iconFavicon(32, bg, fg), "image/png"
	case "/favicon.ico":
		body, ctype = iconICO([]int{16, 32}, [][]byte{iconPixels16(bg, fg), iconFavicon(32, bg, fg)}), "image/x-icon"
	case "/apple-touch-icon.png", "/apple-touch-icon-precomposed.png":
		body, ctype = iconPNG(180, bg, fg), "image/png"
	case "/icona-192.png":
		body, ctype = iconPNG(192, bg, fg), "image/png"
	case "/icona-512.png":
		body, ctype = iconPNG(512, bg, fg), "image/png"
	case "/icona-512-maskable.png":
		body, ctype = iconSquare(512, maskScale, bg, fg), "image/png"
	case "/manifest.webmanifest":
		// Always of the theme in force, whatever version an old page asks for,
		// and asked again every time: an app already on a phone has it from here.
		body := manifest(s.files, s.theme())
		w.Header().Set("Content-Type", "application/manifest+json")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(body)))
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body)) // 304 when it is the same
		return
	default:
		s.notFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ctype)
	switch {
	case s.opt.DevDir != "":
		w.Header().Set("Cache-Control", "no-store")
	case versioned:
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable") // the address says which icon it is
	default:
		w.Header().Set("Cache-Control", "public, max-age=300")
	}
	w.Write(body)
}
