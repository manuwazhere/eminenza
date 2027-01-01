package web

import (
	"context"
	"io/fs"
	"regexp"
	"time"
)

// look is what a page says of the theme in force (UI_THEME): its name, which
// the server writes on <html> so that nothing flashes, the version of its
// icons and the color of the bars of a phone.
type look struct {
	Theme, Icon, Color string
	Waits              *waitsNow // the data come from a copy, and nothing runs by itself yet; nil: no
}

func (s *Server) look() look {
	t := s.theme()
	return look{t, iconVersion(s.files, t), pageColor(s.files, t), s.waitsNotice()}
}

// theme is the theme in force, read for every page: a save counts from the
// next one. When the settings cannot be read it is the last one read, or the one
// of the start before any.
func (s *Server) theme() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, err := s.savedSettings(ctx)
	if s.opt.Settings == nil {
		return s.opt.Config.ThemeWith(nil)
	}
	if err != nil {
		if last := s.lastTheme.Load(); last != nil {
			return *last
		}
		return s.opt.Config.ThemeWith(nil)
	}
	t := s.opt.Settings.Environment().ThemeWith(db)
	s.lastTheme.Store(&t)
	return t
}

// savedSettings are the settings of the database now, none without them.
func (s *Server) savedSettings(ctx context.Context) (map[string]string, error) {
	if s.opt.Settings == nil {
		return nil, nil
	}
	return s.opt.Settings.Settings(ctx)
}

// cssVars are the custom properties of theme.css in a theme.
type cssVars map[string]string

var (
	cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssBlock   = regexp.MustCompile(`:root(?:\[data-theme="([a-z-]+)"\])?\s*\{([^}]*)\}`)
	cssVar     = regexp.MustCompile(`--([a-z0-9-]+):\s*([^;]+);`)
	cssRef     = regexp.MustCompile(`^var\(--([a-z0-9-]+)\)$`)
	cssHex     = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// themeVars reads theme.css: the block of :root, then the one of the theme over
// it. Empty when the file cannot be read.
func themeVars(fsys fs.FS, theme string) cssVars {
	vars := cssVars{}
	css, err := fs.ReadFile(fsys, "static/theme.css")
	if err != nil {
		return vars
	}
	for _, b := range cssBlock.FindAllSubmatch(cssComment.ReplaceAll(css, nil), -1) {
		if name := string(b[1]); name != "" && name != theme {
			continue
		}
		for _, v := range cssVar.FindAllSubmatch(b[2], -1) {
			vars[string(v[1])] = string(v[2])
		}
	}
	return vars
}

// hex is a color written #rrggbb, through the var() that lead to it; otherwise
// when it is not one.
func (v cssVars) hex(name, otherwise string) string {
	for range 4 {
		c := v[name]
		if cssHex.MatchString(c) {
			return c
		}
		ref := cssRef.FindStringSubmatch(c)
		if ref == nil {
			break
		}
		name = ref[1]
	}
	return otherwise
}
