package probe

import (
	"slices"
	"strings"
	"unicode"
)

// LanguageSource says where the language of a track comes from.
type LanguageSource string

const (
	FromNothing LanguageSource = ""      // the file does not say it
	FromTag     LanguageSource = "tag"   // the language of the track
	FromTitle   LanguageSource = "title" // the title of the track ("Italiano 5.1")
	// FromDefault is an "eng" nobody may have written: in Matroska a track
	// without the language element is English by the letter of the format, and
	// ffprobe says "eng" for it as for a real one.
	FromDefault LanguageSource = "default"
)

// codes goes from ISO 639-2 (both forms, "ger" and "deu") to ISO 639-1. A
// code that is not here stays as it is.
var codes = map[string]string{
	"ita": "it", "eng": "en", "fre": "fr", "fra": "fr", "ger": "de", "deu": "de",
	"spa": "es", "por": "pt", "dut": "nl", "nld": "nl", "jpn": "ja", "chi": "zh",
	"zho": "zh", "kor": "ko", "rus": "ru", "ukr": "uk", "pol": "pl", "cze": "cs",
	"ces": "cs", "slo": "sk", "slk": "sk", "slv": "sl", "hrv": "hr", "srp": "sr",
	"bos": "bs", "mac": "mk", "mkd": "mk", "bul": "bg", "rum": "ro", "ron": "ro",
	"hun": "hu", "gre": "el", "ell": "el", "tur": "tr", "ara": "ar", "heb": "he",
	"per": "fa", "fas": "fa", "hin": "hi", "tam": "ta", "tel": "te", "tha": "th",
	"vie": "vi", "ind": "id", "may": "ms", "msa": "ms", "swe": "sv", "nor": "no",
	"nob": "nb", "dan": "da", "fin": "fi", "ice": "is", "isl": "is", "est": "et",
	"lav": "lv", "lit": "lt", "cat": "ca", "baq": "eu", "eus": "eu", "glg": "gl",
	"alb": "sq", "sqi": "sq", "lat": "la",
}

// names are the words that name a language in the title of a track.
var names = map[string]string{
	"italiano": "it", "italian": "it", "ita": "it",
	"inglese": "en", "english": "en", "eng": "en",
	"francese": "fr", "french": "fr", "français": "fr", "francais": "fr",
	"tedesco": "de", "german": "de", "deutsch": "de",
	"spagnolo": "es", "spanish": "es", "español": "es", "espanol": "es",
	"giapponese": "ja", "japanese": "ja",
}

// tagLanguage reads the language tag of a track: "ita", "it", "it-IT"; "" for
// no language ("und" is how MP4 says it).
func tagLanguage(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if i := strings.IndexAny(tag, "-_"); i > 0 {
		tag = tag[:i]
	}
	switch tag {
	case "und", "mis", "mul", "zxx", "unk":
		return ""
	}
	if short, ok := codes[tag]; ok {
		return short
	}
	return tag
}

// titleLanguage reads the language out of the title of a track, "" when the
// title names none or more than one.
func titleLanguage(title string) string {
	found := ""
	for _, w := range words(title) {
		lang := names[w]
		if lang == "" || lang == found {
			continue
		}
		if found != "" {
			return ""
		}
		found = lang
	}
	return found
}

// words are the words of a title in lower case.
func words(title string) []string {
	return strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !unicode.IsLetter(r)
	})
}

// language decides the language of a track. The tag wins over the title,
// except an "eng" that may be the default of Matroska (doubtful).
func language(tag, title string, doubtful bool) (string, LanguageSource) {
	fromTag, fromTitle := tagLanguage(tag), titleLanguage(title)
	doubtful = doubtful && fromTag == "en"
	switch {
	case fromTag != "" && !doubtful:
		return fromTag, FromTag
	case fromTitle != "":
		return fromTitle, FromTitle
	case fromTag != "":
		return fromTag, FromDefault
	}
	return "", FromNothing
}

func isCommentary(title string) bool {
	return slices.ContainsFunc(words(title), func(w string) bool {
		return w == "commentary" || w == "commento" || w == "commenti"
	})
}

func isDescribed(title string) bool {
	t := strings.Join(words(title), " ")
	return strings.Contains(t, "audiodescrizione") || strings.Contains(t, "audio descrizione") ||
		strings.Contains(t, "audio description") || strings.Contains(t, "descriptive audio")
}

func isForced(title string) bool {
	return slices.ContainsFunc(words(title), func(w string) bool {
		return w == "forced" || w == "forzati" || w == "forzato"
	})
}
