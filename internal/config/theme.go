package config

import (
	"slices"
	"strings"
)

// Theme is a value of UI_THEME and its name on the Settings page. Its colors
// are in internal/web/static/theme.css.
type Theme struct{ Value, Label string }

// DefaultTheme is the one of :root in theme.css.
const DefaultTheme = "blu-notte"

// Themes are the looks of the pages, in the order of the menu.
var Themes = []Theme{
	{DefaultTheme, "Blu notte"},
	{"ardesia", "Ardesia"},
	{"petrolio", "Petrolio"},
	{"prugna", "Prugna"},
	{"grafite", "Grafite"},
	{"terminale", "Terminale"},
}

func themeValues() []string {
	var out []string
	for _, t := range Themes {
		out = append(out, t.Value)
	}
	return out
}

func theme(v string) (string, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	return v, slices.Contains(themeValues(), v)
}

// ThemeWith is UI_THEME with the settings values of the database, with no
// restart: the value of the environment when they have none, the default when
// theirs is not a theme (one of a later version, after a way back). c is the
// configuration of the environment.
func (c Config) ThemeWith(values map[string]string) string {
	v, inDB := values["UI_THEME"]
	if !inDB {
		v = c.UITheme
	}
	if t, ok := theme(v); ok {
		return t
	}
	return DefaultTheme
}
