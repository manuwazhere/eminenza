package web

import (
	"strings"

	"github.com/manuwazhere/eminenza/internal/player/plan"
	"github.com/manuwazhere/eminenza/internal/player/probe"
)

var languages = map[string]string{
	"it": "Italiano", "en": "Inglese", "fr": "Francese", "de": "Tedesco", "es": "Spagnolo", "pt": "Portoghese",
	"ja": "Giapponese", "ko": "Coreano", "zh": "Cinese", "ru": "Russo", "nl": "Olandese", "pl": "Polacco", "sv": "Svedese",
	"da": "Danese", "no": "Norvegese", "fi": "Finlandese", "tr": "Turco", "ar": "Arabo", "he": "Ebraico", "hi": "Hindi",
	"el": "Greco", "cs": "Ceco", "hu": "Ungherese", "ro": "Rumeno", "uk": "Ucraino", "hr": "Croato", "la": "Latino",
}

func languageName(code string) string {
	if n, ok := languages[code]; ok {
		return n
	}
	if code == "" {
		return "Lingua non indicata"
	}
	return strings.ToUpper(code)
}

// audioLabel is a line of the menu of the sound: «Italiano · AC3 5.1».
func audioLabel(a probe.Audio) string {
	l := languageName(a.Language)
	if a.LanguageFrom == probe.FromDefault {
		l += " (o non indicata)"
	}
	l += " · " + plan.AudioName(a)
	switch {
	case a.Channels == 1:
		l += " mono"
	case a.Channels == 2:
		l += " stereo"
	case a.Channels == 6:
		l += " 5.1"
	case a.Channels == 8:
		l += " 7.1"
	}
	switch {
	case a.Commentary:
		l += ", commento"
	case a.Described:
		l += ", audiodescrizione"
	}
	return l
}

func subtitleLabel(language string, forced, deaf bool) string {
	l := languageName(language)
	switch {
	case forced:
		l += " (solo le parti in altre lingue)"
	case deaf:
		l += " (per non udenti)"
	}
	return l
}
