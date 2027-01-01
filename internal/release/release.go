// Package release parses release names into title, year, episode, quality
// and language information.
//
// Languages are read only from the tags after the title, so a title such as
// "The Italian Job" does not make a release Italian. Subtitle tags (SUBITA,
// SUB.ITA, SUB-ITA, ITA.SUB, NUITA...) are subtitles, never audio.
package release

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Source is where a release was taken from.
type Source int

const (
	SourceUnknown Source = iota
	SourceCAM
	SourceTelesync
	SourceTelecine
	SourceScreener
	SourceDVD
	SourceHDTV
	SourceWEBRip
	SourceWEBDL
	SourceBluray
	SourceRemux
)

var sourceNames = [...]string{"Unknown", "CAM", "TELESYNC", "TELECINE", "SCREENER", "DVD", "HDTV", "WEBRip", "WEBDL", "Bluray", "Remux"}

func (s Source) String() string {
	if int(s) < len(sourceNames) {
		return sourceNames[s]
	}
	return "Source(" + strconv.Itoa(int(s)) + ")"
}

// pirated reports whether s is a theatrical capture or a screener.
func (s Source) pirated() bool { return s >= SourceCAM && s <= SourceScreener }

// Codec is the video codec of a release.
type Codec int

const (
	CodecUnknown Codec = iota
	CodecH264          // x264, h264, AVC
	CodecHEVC          // x265, h265, HEVC
	CodecAV1
	CodecLegacy // XviD, DivX, MPEG
)

var codecNames = [...]string{"Unknown", "H.264", "HEVC", "AV1", "Legacy"}

func (c Codec) String() string {
	if int(c) < len(codecNames) {
		return codecNames[int(c)]
	}
	return "Codec(" + strconv.Itoa(int(c)) + ")"
}

// codecs maps video codec tags to codecs. "H.264" and "H.265" tokenize as
// "H" and a number, handled in parseTags.
var codecs = map[string]Codec{
	"X264": CodecH264, "H264": CodecH264, "AVC": CodecH264,
	"X265": CodecHEVC, "H265": CodecHEVC, "HEVC": CodecHEVC,
	"AV1":  CodecAV1,
	"XVID": CodecLegacy, "DIVX": CodecLegacy, "MPEG": CodecLegacy, "MPEG2": CodecLegacy, "MPEG4": CodecLegacy,
}

// Quality is the resolution and source of a release.
type Quality struct {
	Resolution int // 480, 576, 720, 1080 or 2160; 0 when unknown
	Source     Source
}

// String returns the Radarr/Sonarr name of the quality, e.g. "WEBDL-1080p".
func (q Quality) String() string {
	if q.Resolution == 0 {
		return q.Source.String()
	}
	return fmt.Sprintf("%s-%dp", q.Source, q.Resolution)
}

// Info is what Parse extracts from a release name.
type Info struct {
	Name      string   // the name as given
	Title     string   // words separated by single spaces
	AltTitles []string // the parts of an "Italian title - original title" name
	Year      int      // 0 when unknown
	Tags      string   // the name from the year or SxxEyy on; empty when the title end is unknown

	TV       bool
	Season   int   // the first season when the name holds several
	Seasons  []int // every season the name holds, in order; set only when it holds more than one
	Episodes []int // empty for a full season
	// Absolute is the range of episodes numbered across the seasons of a
	// pack of several seasons ("S01-04e001-100": 1 to 100); empty otherwise.
	Absolute []int

	// Part says, in Italian, that the name is of a part of the season and not
	// which episodes it has: "parte 1", "6 di 10", "in corso", "incompleta"; ""
	// for a whole season, and when the name says the episodes.
	Part string

	// CompleteSeries is set for "COMPLETE SERIES" without any season tag:
	// every season, which ones is not said.
	CompleteSeries bool

	Quality Quality
	Codec   Codec  // CodecUnknown when the name has no codec tag
	Dubbing string // "MD" (mic dubbed) or "LD" (line dubbed), empty otherwise
	Group   string

	Audio     []string // ISO 639-1 codes in order of appearance
	Subtitles []string // ISO 639-1 codes in order of appearance
	Multi     bool     // a MULTi or DUAL tag is present
	// ShortAudio are the audio languages first read from a two-letter code
	// next to a signal ("MULTi.IT.EN") rather than from a longer tag; a
	// subset of Audio, in order of appearance.
	ShortAudio []string
}

// HasAudio reports whether the release has an audio track in lang.
func (i Info) HasAudio(lang string) bool { return slices.Contains(i.Audio, lang) }

// SeasonPack reports whether the release holds a whole season, or a part of it
// that does not say its episodes (Part).
func (i Info) SeasonPack() bool { return i.TV && len(i.Episodes) == 0 }

// MultiSeason reports whether the release holds more than one season
// (S01-S02, S01 S02, S01-2, "Seasons 1-2", "COMPLETE SERIES").
func (i Info) MultiSeason() bool { return i.CompleteSeries || len(i.Seasons) > 1 }

// SeasonsLabel writes the seasons of a multi-season release: "S01-S03" for
// consecutive ones, "S01, S03" otherwise, "serie completa" when not said.
func (i Info) SeasonsLabel() string {
	if len(i.Seasons) == 0 {
		return "serie completa"
	}
	consecutive := true
	for k := 1; k < len(i.Seasons); k++ {
		if i.Seasons[k] != i.Seasons[k-1]+1 {
			consecutive = false
		}
	}
	if len(i.Seasons) > 1 && consecutive {
		return fmt.Sprintf("S%02d-S%02d", i.Seasons[0], i.Seasons[len(i.Seasons)-1])
	}
	parts := make([]string, len(i.Seasons))
	for k, n := range i.Seasons {
		parts[k] = fmt.Sprintf("S%02d", n)
	}
	return strings.Join(parts, ", ")
}

// Covers reports whether the release contains an episode of season. Episode
// 0 asks for the whole season, which only a season pack covers.
func (i Info) Covers(season, episode int) bool {
	if !i.TV || i.Season != season || i.MultiSeason() {
		return false
	}
	if i.SeasonPack() {
		return true
	}
	return episode > 0 && slices.Contains(i.Episodes, episode)
}

// languages maps audio language tags to ISO 639-1 codes: the names of the
// languages in Radarr/Sonarr's table and their three-letter codes, which are
// safe tags anywhere after the title. Three-letter codes that are also common
// words or names (PER, BEN, MAL, TEL, CAT, IND, LIT, EST...) are left out.
// Two-letter codes are in shortLanguages.
var languages = map[string]string{
	"ITA": "it", "ITALIAN": "it", "ITALIANO": "it",
	"ENG": "en", "ENGLISH": "en",
	"FRE": "fr", "FRA": "fr", "FRENCH": "fr", "TRUEFRENCH": "fr", "VFF": "fr", "VFQ": "fr", "VF": "fr", "VF2": "fr", "VOF": "fr",
	"GER": "de", "DEU": "de", "GERMAN": "de",
	"SPA": "es", "ESP": "es", "SPANISH": "es", "CASTELLANO": "es", "LATINO": "es", "LAT": "es",
	"JAP": "ja", "JPN": "ja", "JAPANESE": "ja",
	"KOR": "ko", "KOREAN": "ko",
	"RUS": "ru", "RUSSIAN": "ru",
	"CHI": "zh", "ZHO": "zh", "CHINESE": "zh", "MANDARIN": "zh", "CANTONESE": "zh",
	// Polish, with the forms of Polish dubbing and voice-over (Lektor).
	"POL": "pl", "POLISH": "pl", "PLDUB": "pl", "DUBPL": "pl", "LEKTOR": "pl",
	"CZE": "cs", "CES": "cs", "CZECH": "cs",
	"SLK": "sk", "SLOVAK": "sk",
	"HUN": "hu", "HUNGARIAN": "hu",
	"TUR": "tr", "TURKISH": "tr",
	"POR": "pt", "PORTUGUESE": "pt", "BRAZILIAN": "pt", "DUBLADO": "pt",
	"DUT": "nl", "NLD": "nl", "DUTCH": "nl", "FLEMISH": "nl",
	"SWE": "sv", "SWEDISH": "sv",
	"DAN": "da", "DANISH": "da",
	"NOR": "no", "NORWEGIAN": "no",
	"FIN": "fi", "FINNISH": "fi",
	"GRE": "el", "ELL": "el", "GREEK": "el",
	"HEB": "he", "HEBREW": "he", "HEBDUB": "he",
	"ARA": "ar", "ARABIC": "ar",
	"HIN": "hi", "HINDI": "hi",
	"UKR": "uk", "UKRAINIAN": "uk",
	"BUL": "bg", "BULGARIAN": "bg",
	"RUM": "ro", "RON": "ro", "ROMANIAN": "ro",
	"HRV": "hr", "CROATIAN": "hr",
	"SRP": "sr", "SERBIAN": "sr",
	"SLV": "sl", "SLOVENIAN": "sl",
	"BOSNIAN":    "bs",
	"MACEDONIAN": "mk",
	"ALBANIAN":   "sq", "SQI": "sq",
	"THA": "th", "THAI": "th",
	"VIE": "vi", "VIETNAMESE": "vi",
	"FAS": "fa", "PERSIAN": "fa",
	"LITHUANIAN": "lt",
	"LAV":        "lv", "LATVIAN": "lv",
	"ESTONIAN": "et",
	"ISL":      "is", "ICELANDIC": "is",
	"INDONESIAN": "id",
	"MALAY":      "ms",
	"CATALAN":    "ca",
	"BENGALI":    "bn",
	"TAMIL":      "ta",
	"TELUGU":     "te",
	"KANNADA":    "kn",
	"MALAYALAM":  "ml",
	"MARATHI":    "mr",
	"URD":        "ur", "URDU": "ur",
	"TAGALOG":   "tl",
	"AFRIKAANS": "af",
	"GEORGIAN":  "ka",
	"MONGOLIAN": "mn",
	"AZE":       "az", "AZERBAIJANI": "az",
	"UZB": "uz", "UZBEK": "uz",
}

// shortLanguages are two-letter language codes. They are short words that
// can mean something else, so they are read only next to a clear signal
// (languageSignal), never on their own. HI (hearing impaired), SE (special
// edition), NO, UK and VI (a numeral) are left out.
var shortLanguages = map[string]string{
	"IT": "it", "EN": "en", "FR": "fr", "DE": "de", "ES": "es", "PT": "pt", "NL": "nl",
	"PL": "pl", "CZ": "cs", "CS": "cs", "SK": "sk", "HU": "hu", "TR": "tr", "RO": "ro",
	"BG": "bg", "HR": "hr", "SR": "sr", "RU": "ru", "UA": "uk", "GR": "el", "FI": "fi",
	"SV": "sv", "DA": "da", "DK": "da", "LT": "lt", "LV": "lv", "HE": "he", "AR": "ar",
	"TH": "th", "JP": "ja", "JA": "ja", "KR": "ko", "KO": "ko", "CN": "zh", "ZH": "zh",
}

// polishSubtitles is the Polish word for subtitles: alone it means Polish
// subtitles, and the languages around it are subtitles like with SUB.
const polishSubtitles = "NAPISY"

// reAudioFormat is an audio format with its channels glued to it: AC3, DDP5,
// AAC2 ("AAC2.0"), DTS.
var reAudioFormat = regexp.MustCompile(`^(?:E?AC3|DDP?|DTS(?:HD|MA|X)?|AAC|FLAC|MP3|OPUS|TRUEHD|ATMOS|L?PCM)\d{0,2}$`)

// languageSignal reports whether toks[i] makes a two-letter code next to it
// a language: an audio format, MULTi, DUAL, a dubbing word, a subtitle word,
// or a language tag in languages.
func languageSignal(toks []token, i int) bool {
	if i < 0 || i >= len(toks) {
		return false
	}
	u := toks[i].upper
	switch u {
	case "MULTI", "DUAL", "DUB", "DUBBED", "DUBBING", polishSubtitles:
		return true
	}
	if subtitleMarkers[u] || reAudioFormat.MatchString(u) {
		return true
	}
	_, ok := languages[u]
	if !ok {
		_, ok = subtitleOnly(u)
	}
	return ok
}

// shortLanguagesAt returns the two-letter codes of toks that are read as
// languages, by index: next to a signal, or next to another code read
// ("MULTi PL EN"). The channels of an audio format do not separate it from
// the code: "AAC2.0 PL" is an audio format next to PL. A code joined by a
// dash to the audio format after it is part of the format's name, not a
// language: "HE-AAC2.0" is High-Efficiency AAC, not Hebrew.
func shortLanguagesAt(toks []token) map[int]string {
	read := map[int]string{}
	near := func(i, step int) bool {
		j := i + step
		// Skip the channels after an audio format: "AAC2.0.PL", "DD5.1.PL".
		if step < 0 && j > 0 && reNumber.MatchString(toks[j].upper) && reAudioFormat.MatchString(toks[j-1].upper) {
			j--
		}
		if _, ok := read[j]; ok {
			return true
		}
		return languageSignal(toks, j)
	}
	for changed := true; changed; {
		changed = false
		for i, t := range toks {
			lang, ok := shortLanguages[t.upper]
			if _, done := read[i]; !ok || done {
				continue
			}
			if i+1 < len(toks) && toks[i+1].dash && reAudioFormat.MatchString(toks[i+1].upper) {
				continue
			}
			if near(i, -1) || near(i, 1) {
				read[i] = lang
				changed = true
			}
		}
	}
	return read
}

// subtitleMarkers mark the language tags around them as subtitles.
var subtitleMarkers = map[string]bool{
	"SUB": true, "SUBS": true, "SUBBED": true, "SUBTITLES": true, "SOTTOTITOLI": true, "SOTTOTITOLATO": true,
	polishSubtitles: true,
}

// audioFormats are the words of an audio track's format: a language right
// after one of them ("E-AC3 AC3 ITA SUBS") is the language of that track.
var audioFormats = map[string]bool{
	"AC3": true, "EAC3": true, "DD": true, "DDP": true, "DTS": true, "AAC": true, "FLAC": true,
	"MP3": true, "OPUS": true, "TRUEHD": true, "ATMOS": true,
}

// subtitleOnly returns the language of a tag that can only mean subtitles,
// such as SUBITA, SUBSENG or NUITA (subtitles for the hearing impaired).
func subtitleOnly(tag string) (string, bool) {
	for _, prefix := range []string{"SUBS", "SUB", "NU"} {
		if rest, ok := strings.CutPrefix(tag, prefix); ok {
			if lang, ok := languages[rest]; ok {
				return lang, true
			}
		}
	}
	return "", false
}

var sources = map[string]Source{
	"BLURAY": SourceBluray, "BDRIP": SourceBluray, "BRRIP": SourceBluray, "BDMUX": SourceBluray, "BD": SourceBluray, "BLURAYRIP": SourceBluray,
	"REMUX": SourceRemux, "BDREMUX": SourceRemux,
	"WEBDL": SourceWEBDL, "DLMUX": SourceWEBDL, "WEB": SourceWEBDL,
	"WEBRIP": SourceWEBRip, "WEBMUX": SourceWEBRip,
	"HDTV": SourceHDTV, "HDTVMUX": SourceHDTV, "HDTVRIP": SourceHDTV, "PDTV": SourceHDTV, "SDTV": SourceHDTV,
	"TVRIP": SourceHDTV, "DSR": SourceHDTV, "SATRIP": SourceHDTV, "DTTRIP": SourceHDTV, "DVBRIP": SourceHDTV,
	"DVD": SourceDVD, "DVDRIP": SourceDVD, "DVDMUX": SourceDVD, "DVD5": SourceDVD, "DVD9": SourceDVD, "DVDR": SourceDVD,
	"CAM": SourceCAM, "HDCAM": SourceCAM, "CAMRIP": SourceCAM,
	"TS": SourceTelesync, "HDTS": SourceTelesync, "TELESYNC": SourceTelesync,
	"TC": SourceTelecine, "HDTC": SourceTelecine, "TELECINE": SourceTelecine,
	"SCR": SourceScreener, "SCREENER": SourceScreener, "DVDSCR": SourceScreener, "BDSCR": SourceScreener,
}

// editions are trailing title words that name an edition, not the title.
var editions = map[string]bool{"EXTENDED": true, "UNRATED": true, "REMASTERED": true, "UNCUT": true, "IMAX": true}

// editionWords follow a language that names an edition, not an audio track:
// "French Remaster", "Italian Version".
var editionWords = map[string]bool{
	"REMASTER": true, "REMASTERED": true, "EDITION": true, "CUT": true, "VERSION": true, "RESTORED": true, "RESTORATION": true,
}

var (
	reEpisode     = regexp.MustCompile(`^S(\d{1,3})((?:E\d{1,4})+)$`)
	reOneEpisode  = regexp.MustCompile(`^S(\d{1,3})E(\d{1,4})$`)
	reEpisodeNum  = regexp.MustCompile(`E(\d{1,4})`)
	reSeason      = regexp.MustCompile(`^S(\d{1,3})$`)
	reSeasonPart  = regexp.MustCompile(`^S(\d{1,3})P(\d{1,2})$`) // S06P01
	reCrossFormat = regexp.MustCompile(`^(\d{1,2})X(\d{1,3})$`)
	reRangeEnd    = regexp.MustCompile(`^E(\d{1,4})$`)
	// The end of a range after an episode, also bare after a dash: E04, 04,
	// 4 ("S04E01-E04", "S04E01-04", "s4e1-4").
	reRangeTail   = regexp.MustCompile(`^(?:E(\d{1,4})|(\d{1,3}))$`)
	reBareEpisode = regexp.MustCompile(`^EP?(\d{1,3})$`) // E01, EP01: episode without season
	reNumber      = regexp.MustCompile(`^\d{1,3}$`)
	// The last season of a run glued to the first absolute episode:
	// "04E001" in "S01-04E001-100", "S04E001" in "S01-S04E001-E100".
	reSeasonAbsolute = regexp.MustCompile(`^S?(\d{1,3})E(\d{1,4})$`)
	// " - 03 - ", " - 03-04 - ", " - 08 (Finale) - ": an episode between dashes
	// right after the title, as in Italian miniseries releases.
	reDashEpisode = regexp.MustCompile(`(?i)\s+-\s+(?:ep(?:isodio|isode)?\.?\s*|puntata\s+)?(\d{1,3})(?:\s*-\s*(\d{1,3}))?(?:\s*\((?:finale|final)\))?\s+-\s*$`)
	// Source and resolution written together: BDRip720p, 1080pWEB-DL.
	reGlued      = regexp.MustCompile(`^(?:(BDRIP|BRRIP|BLURAY|BDMUX|BDREMUX|REMUX|WEBDL|WEBRIP|WEBMUX|DLMUX|HDTV|HDTVMUX|DVDRIP)(480|576|720|1080|2160)P?|(480|576|720|1080|2160)P(BDRIP|BRRIP|BLURAY|BDMUX|BDREMUX|REMUX|WEBDL|WEBRIP|WEBMUX|DLMUX|HDTV|HDTVMUX|DVDRIP))$`)
	reResolution = regexp.MustCompile(`^M?(480|576|720|1080|2160)[PI]$`) // "m1080p": an MKV rip at 1080p
	reYear       = regexp.MustCompile(`^(19|20)\d{2}$`)
	reExtension  = regexp.MustCompile(`(?i)(\.(mkv|mp4|avi|m4v|wmv|mov|mpg|torrent)|-(mkv|mp4|avi))$`) // Alfa writes "-mkv"
)

type token struct {
	text  string
	upper string
	pos   int  // byte offset in the parsed string
	dash  bool // a dash is among the separators before the word: "S01-S02"
	slash bool // a slash is: "06/10"
}

// tokenize splits s into words. Dots, dashes, spaces, underscores and
// brackets are all separators; apostrophes and ampersands stay in words.
func tokenize(s string) []token {
	var toks []token
	start := -1
	lastEnd := 0
	dash, slash := false, false
	flush := func(end int) {
		if start < 0 {
			return
		}
		text := s[start:end]
		upper := strings.ToUpper(text)
		if m := reGlued.FindStringSubmatch(upper); m != nil {
			// Split "BDRip720p" into "BDRip" and "720p", "1080pWEBRip" into "1080p" and "WEBRip".
			var cut int
			var first, second string
			if m[1] != "" {
				cut, first, second = len(m[1]), m[1], m[2]+"P"
			} else {
				cut, first, second = len(m[3])+1, m[3]+"P", m[4]
			}
			toks = append(toks, token{text: text[:cut], upper: first, pos: start, dash: dash, slash: slash}, token{text: text[cut:], upper: second, pos: start + cut})
		} else {
			toks = append(toks, token{text: text, upper: upper, pos: start, dash: dash, slash: slash})
		}
		start, lastEnd = -1, end
	}
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' || r == '&' {
			if start < 0 {
				start = i
				dash, slash = strings.Contains(s[lastEnd:i], "-"), strings.Contains(s[lastEnd:i], "/")
			}
			continue
		}
		flush(i)
	}
	flush(len(s))
	return toks
}

func isLanguageTag(tag string) bool {
	_, ok := languages[tag]
	if !ok {
		_, ok = subtitleOnly(tag)
	}
	return ok
}

// isTagWord reports whether a word is a tag the parser reads: a language, a
// source, a resolution, 4K or UHD, a video codec or an audio format.
func isTagWord(tag string) bool {
	return isLanguageTag(tag) || isHardMarker(tag) || codecs[tag] != CodecUnknown || audioFormats[tag]
}

func isHardMarker(tag string) bool {
	_, ok := sources[tag]
	return ok || reResolution.MatchString(tag) || tag == "4K" || tag == "UHD"
}

// seasonWords introduce a list of seasons written in words: "Season 1 2",
// "Seasons 1-2", "Stagioni 1-3".
var seasonWords = map[string]bool{"SEASON": true, "SEASONS": true, "STAGIONE": true, "STAGIONI": true}

// maxSeason is the highest number read as a season in a list of seasons.
const maxSeason = 60

// seasonRun reads the seasons that follow the season first (written by the
// token at index at): "S01-S03" is 1, 2, 3; "S01 S02" and "S01 S03" are the
// listed ones; a bare number continues the run when it is the next season
// ("S01 02", "S01-2") or comes after a dash ("S01-3"). It returns first and
// the following ones, and the index of the last token read.
func seasonRun(toks []token, at, first int) ([]int, int) {
	seasons := []int{first}
	i := at
	for i+1 < len(toks) {
		if _, _, _, ok := countAt(toks, i+1); ok {
			return seasons, i // "S01 (02/10)": two episodes of ten, not the season 2
		}
		next := toks[i+1]
		last := seasons[len(seasons)-1]
		var n int
		switch {
		case reSeason.MatchString(next.upper):
			n, _ = strconv.Atoi(next.upper[1:])
		case reNumber.MatchString(next.upper):
			n, _ = strconv.Atoi(next.upper)
			if n != last+1 && !next.dash {
				return seasons, i
			}
		case reSeasonAbsolute.MatchString(next.upper):
			// The last season, with the first absolute episode glued to it:
			// the run ends here (absoluteAfter reads the episodes).
			sm := reSeasonAbsolute.FindStringSubmatch(next.upper)
			n, _ = strconv.Atoi(sm[1])
			if n <= last || n > maxSeason {
				return seasons, i
			}
			for k := last + 1; k <= n; k++ {
				seasons = append(seasons, k)
			}
			return seasons, i + 1
		default:
			return seasons, i
		}
		if n <= last || n > maxSeason {
			return seasons, i
		}
		if next.dash {
			for k := last + 1; k < n; k++ {
				seasons = append(seasons, k)
			}
		}
		seasons = append(seasons, n)
		i++
	}
	return seasons, i
}

// absoluteAfter reads the episodes numbered across the seasons that follow
// a run of seasons ending at toks[j]: "04E001-100", "S04E001-E100" (glued to
// the last season) or "S01-S04 E001-E100" (the next word). The end of the
// range may follow without a dash ("S01 04e001 100", as indexers write it
// with the dashes turned to spaces), but only when it is after the start.
// Nil when there are none.
func absoluteAfter(toks []token, j int) []int {
	var first, at int
	if sm := reSeasonAbsolute.FindStringSubmatch(toks[j].upper); sm != nil && !reSeason.MatchString(toks[j].upper) {
		first, _ = strconv.Atoi(sm[2])
		at = j
	} else if j+1 < len(toks) && reRangeEnd.MatchString(toks[j+1].upper) {
		first, _ = strconv.Atoi(toks[j+1].upper[1:])
		at = j + 1
	} else {
		return nil
	}
	last := first
	if at+1 < len(toks) {
		if sm := reRangeTail.FindStringSubmatch(toks[at+1].upper); sm != nil {
			if n, _ := strconv.Atoi(sm[1] + sm[2]); n > first {
				last = n
			}
		}
	}
	out := make([]int, 0, last-first+1)
	for n := first; n <= last; n++ {
		out = append(out, n)
	}
	return out
}

// reAbsoluteFile is a file of a pack numbered across the seasons: the show,
// the number of the episode and its title ("DuckTales 001 - Il tesoro del
// sole d'oro"). Two or three digits: a year or a resolution is no number.
var reAbsoluteFile = regexp.MustCompile(`^(\S.*?)[ ._]+(\d{2,3})[ ._]+-[ ._]+(\S.*)$`)

// AbsoluteNumber reads the number of an episode of a pack numbered across
// the seasons from the name of its file (without folders and extension),
// and the episode title after it. ok is false for a name that is not of
// that kind, also when it writes a season and an episode (S01E05).
func AbsoluteNumber(name string) (n int, title string, ok bool) {
	name = TrimExtension(name)
	sm := reAbsoluteFile.FindStringSubmatch(name)
	if sm == nil {
		return 0, "", false
	}
	if info := Parse(name); info.TV && (info.Season > 0 || len(info.Episodes) > 0) {
		return 0, "", false
	}
	n, _ = strconv.Atoi(sm[2])
	if n == 0 {
		return 0, "", false
	}
	return n, strings.TrimSpace(sm[3]), true
}

// reLeadingNumber is a file named by its number and title, with no show ("01 -
// Titolo", "01. Titolo", "101 - Titolo"), or by its number alone.
var reLeadingNumber = regexp.MustCompile(`^(\d{2,3})(?:(?:[ ._]+-[ ._]+|\.[ _]+)(\S.*))?$`)

// LeadingNumber is AbsoluteNumber for the names that begin with the number, a
// title after it or none.
func LeadingNumber(name string) (n int, title string, ok bool) {
	name = TrimExtension(name)
	sm := reLeadingNumber.FindStringSubmatch(name)
	if sm == nil {
		return 0, "", false
	}
	if info := Parse(name); info.TV && (info.Season > 0 || len(info.Episodes) > 0) {
		return 0, "", false
	}
	n, _ = strconv.Atoi(sm[1])
	return n, strings.TrimSpace(sm[2]), n > 0
}

// seasonListAt reads "Season 1 2" or "Seasons 1-2" at toks[i]: the seasons,
// or nil when it is not a list of at least two.
func seasonListAt(toks []token, i int) []int {
	if !seasonWords[toks[i].upper] || i+1 >= len(toks) || !reNumber.MatchString(toks[i+1].upper) {
		return nil
	}
	first, _ := strconv.Atoi(toks[i+1].upper)
	seasons, _ := seasonRun(toks, i+1, first)
	if len(seasons) < 2 {
		return nil
	}
	return seasons
}

// isCompleteSeries reports whether toks[i] starts "COMPLETE SERIES".
func isCompleteSeries(toks []token, i int) bool {
	return toks[i].upper == "COMPLETE" && i+1 < len(toks) && toks[i+1].upper == "SERIES"
}

// seasonWordAt reads one season written in words at toks[i]: "Season 01",
// "Stagione 1". It returns the season, or 0 when it is not one.
func seasonWordAt(toks []token, i int) int {
	if !seasonWords[toks[i].upper] || i+1 >= len(toks) || !reNumber.MatchString(toks[i+1].upper) {
		return 0
	}
	n, _ := strconv.Atoi(toks[i+1].upper)
	if n < 1 || n > maxSeason {
		return 0
	}
	return n
}

// The words of a part of a season, before its number: "Parte 1", "Vol. II".
var partWords = map[string]bool{"PARTE": true, "PART": true, "PT": true, "VOL": true, "VOLUME": true, "ACT": true, "ATTO": true}

var (
	reGluedPart  = regexp.MustCompile(`^(PARTE|PART|PT|VOL|VOLUME|ACT|ATTO|P)(\d{1,2})$`) // "Part1", "P01"
	reGluedCount = regexp.MustCompile(`^(\d{1,3})(?:DI|OF)(\d{1,3})$`)                    // "6of10"
	romans       = map[string]int{"I": 1, "II": 2, "III": 3, "IV": 4, "V": 5, "VI": 6, "VII": 7, "VIII": 8, "IX": 9, "X": 10}
)

// partAt reads the mark of a part of the season at toks[i], the word after the
// season: "Parte 1", "Pt. II", "P01", "6 di 10", "(06/10)", "in corso",
// "incompleta". It returns how Info.Part says it, and the last token of it; "",
// i-1 when there is none.
func partAt(toks []token, i int) (label string, last int) {
	if i >= len(toks) {
		return "", i - 1
	}
	u, next := toks[i].upper, ""
	if i+1 < len(toks) {
		next = toks[i+1].upper
	}
	if n, of, last, ok := countAt(toks, i); ok && n < of {
		return fmt.Sprintf("%d di %d", n, of), last
	}
	if sm := reGluedPart.FindStringSubmatch(u); sm != nil {
		n, _ := strconv.Atoi(sm[2])
		return fmt.Sprintf("parte %d", n), i
	}
	switch {
	case partWords[u] && romans[next] > 0:
		return fmt.Sprintf("parte %d", romans[next]), i + 1
	case partWords[u] && reNumber.MatchString(next) && len(next) < 3:
		n, _ := strconv.Atoi(next)
		return fmt.Sprintf("parte %d", n), i + 1
	case u == "IN" && next == "CORSO":
		return "in corso", i + 1
	case u == "INCOMPLETA":
		return "incompleta", i
	}
	return "", i - 1
}

// countAt reads "6 di 10", "6 of 10", "6of10" and "06/10" at toks[i]: how many
// episodes of how many. A date ("06/10/2024") is none.
func countAt(toks []token, i int) (n, of, last int, ok bool) {
	if i > 0 && i < len(toks) && toks[i].dash && toks[i].pos == toks[i-1].pos+len(toks[i-1].text)+1 {
		return 0, 0, 0, false // "Stagioni 1-2 di 5": a run of seasons
	}
	if i < len(toks) {
		if sm := reGluedCount.FindStringSubmatch(toks[i].upper); sm != nil {
			n, _ = strconv.Atoi(sm[1])
			of, _ = strconv.Atoi(sm[2])
			return n, of, i, n > 0 && n <= of
		}
	}
	last = i + 1
	if last+1 < len(toks) && (toks[last].upper == "DI" || toks[last].upper == "OF") {
		last++
	} else if last >= len(toks) || !toks[last].slash || last+1 < len(toks) && toks[last+1].slash {
		return 0, 0, 0, false
	}
	if !reNumber.MatchString(toks[i].upper) || !reNumber.MatchString(toks[last].upper) {
		return 0, 0, 0, false
	}
	n, _ = strconv.Atoi(toks[i].upper)
	of, _ = strconv.Atoi(toks[last].upper)
	return n, of, last, n > 0 && n <= of
}

func isTVMarker(toks []token, i int) bool {
	tag := toks[i].upper
	if seasonListAt(toks, i) != nil || seasonWordAt(toks, i) > 0 {
		return true
	}
	if reEpisode.MatchString(tag) || reSeason.MatchString(tag) || reSeasonPart.MatchString(tag) || reCrossFormat.MatchString(tag) || reBareEpisode.MatchString(tag) {
		return true
	}
	return episodeWordAt(toks, i)
}

// episodeWords introduce the number of an episode; the plural ones (true) only
// a range of them, since "Episodi 10" says how many they are.
var episodeWords = map[string]bool{"EP": false, "EPISODE": false, "EPISODIO": false, "PUNTATA": false, "EPISODES": true, "EPISODI": true, "PUNTATE": true}

// isEpisodeWord reports whether a word introduces the number of an episode.
func isEpisodeWord(word string) bool {
	_, ok := episodeWords[word]
	return ok
}

// episodeWordAt reports whether toks[i] is a word followed by the number of its
// episode: "Ep 01", "Episodio 3", "Puntata 2", "Episodi 1-6".
func episodeWordAt(toks []token, i int) bool {
	plural, ok := episodeWords[toks[i].upper]
	if !ok || i+1 >= len(toks) || !reNumber.MatchString(toks[i+1].upper) {
		return false
	}
	return !plural || i+2 < len(toks) && toks[i+2].dash && reNumber.MatchString(toks[i+2].upper)
}

// markers locates the end of the title in toks: the first season/episode
// tag, the first resolution or source tag, the first language tag and the
// release year. Missing ones are -1.
type markers struct {
	tv, hard, lang, year int
}

func findMarkers(toks []token) markers {
	m := markers{tv: -1, hard: -1, lang: -1, year: -1}
	for i, t := range toks {
		if i == 0 {
			continue // the first word always belongs to the title
		}
		switch {
		case m.tv < 0 && isTVMarker(toks, i):
			m.tv = i
		case m.hard < 0 && isHardMarker(t.upper):
			m.hard = i
		case m.lang < 0 && (isLanguageTag(t.upper) || subtitleMarkers[t.upper]):
			m.lang = i
		}
	}
	// The year is the last year-like word before the episode or quality tags,
	// so "Blade.Runner.2049.2017" is "Blade Runner 2049" from 2017.
	limit := len(toks)
	for _, idx := range []int{m.tv, m.hard} {
		if idx >= 0 && idx < limit {
			limit = idx
		}
	}
	for i := 1; i < limit; i++ {
		if reYear.MatchString(toks[i].upper) {
			m.year = i
		}
	}
	return m
}

func (m markers) found() bool { return m.tv >= 0 || m.hard >= 0 || m.lang >= 0 || m.year >= 0 }

// titleEnd returns the index of the first token after the title.
func (m markers) titleEnd(n int) int {
	switch {
	case m.year >= 0:
		return m.year
	case m.tv >= 0:
		return m.tv
	}
	end := n
	for _, idx := range []int{m.hard, m.lang} {
		if idx >= 0 && idx < end {
			end = idx
		}
	}
	return end
}

// splitGroup separates a trailing "-GROUP" from s. A dash followed by a known
// tag (WEB-DL, SUB-ITA, E01-E05...) is not a group.
func splitGroup(s string) (string, string) {
	i := strings.LastIndexByte(s, '-')
	if i <= 0 || i == len(s)-1 {
		return s, ""
	}
	g := s[i+1:]
	if len(g) > 24 || strings.ContainsAny(g, " []()") {
		return s, ""
	}
	u := strings.ToUpper(g)
	if isLanguageTag(u) || isHardMarker(u) || reRangeEnd.MatchString(u) || u == "DL" || u == "RIP" || u == "RAY" {
		return s, ""
	}
	// The dash of "WEB-DL", "WEB-Rip" or "Blu-Ray" followed by more tags
	// ("WEB-DL.ITA.AAC2.0.H.264.G66"): the tail starts with the end of a
	// source word, so it is no group and the tags in it are read (8 December).
	// The same for a tail starting with a tag the parser reads, as the dash
	// of "ITA-ENG.Bluray.1080p.H.264" (message 490): a language, a source, a
	// resolution, a codec or an audio format. The dash taken is always the
	// last one, so a group after the tags ("ITA-ENG.Bluray.1080p-NAHOM") is
	// still a group; a tail like this is simply no group.
	if j := strings.IndexAny(g, "._ "); j > 0 {
		if f := strings.ToUpper(g[:j]); f == "DL" || f == "RIP" || f == "RAY" || isTagWord(f) {
			return s, ""
		}
	}
	if rangeAfterEpisode(s[:i], u) {
		return s, ""
	}
	return s[:i], g
}

// rangeAfterEpisode reports whether the dash between before and after ends
// a range of episodes: an episode right before it ("S04E1", "1x01", "Ep 01", or
// "04E001" of "S01-04E001-E100") and the end of the range starting after it
// ("4.ITA.1080p", "E04.ITA", "S04E04.ITA"). That is no group. After an episode
// not written as S04E1 a bare number must be a later episode, of two digits.
func rangeAfterEpisode(before, after string) bool {
	toks := tokenize(before)
	if len(toks) == 0 {
		return false
	}
	first := after
	if j := strings.IndexAny(after, "._ "); j >= 0 {
		first = after[:j]
	}
	i := len(toks) - 1
	last := toks[i].upper
	if reEpisode.MatchString(last) || reSeasonAbsolute.MatchString(last) {
		sm := reEpisode.FindStringSubmatch(last)
		return reRangeTail.MatchString(first) || sm != nil && sameSeasonEpisode(first, sm[1]) != ""
	}
	var ep string
	if sm := reCrossFormat.FindStringSubmatch(last); sm != nil {
		if sameSeasonEpisode(first, sm[1]) != "" {
			return true
		}
		ep = sm[2]
	} else if sm := reBareEpisode.FindStringSubmatch(last); sm != nil {
		ep = sm[1]
	} else if i > 0 && reNumber.MatchString(last) && isEpisodeWord(toks[i-1].upper) {
		ep = last
	} else {
		return false
	}
	if reRangeEnd.MatchString(first) {
		return true
	}
	from, _ := strconv.Atoi(ep)
	to, err := strconv.Atoi(first)
	return err == nil && len(first) <= 2 && to > from
}

// TrimExtension is the name without its final file extension, as Parse
// reads it: ".mkv", ".torrent" and the others, and the "-mkv" of Alfa.
func TrimExtension(name string) string {
	return reExtension.ReplaceAllString(strings.TrimSpace(name), "")
}

// Parse extracts what it can from a release or file name. It never fails:
// unknown parts are left empty.
func Parse(name string) Info {
	info := Info{Name: name}
	s := TrimExtension(name)

	body, group := splitGroup(s)
	toks := tokenize(body)
	m := findMarkers(toks)
	if !m.found() && group != "" {
		// No tags at all: the dash belongs to the title ("Spider-Man").
		body, group = s, ""
		toks = tokenize(body)
		m = findMarkers(toks)
	}
	info.Group = group
	if _, _, at, ok := spacedSeasons(s); ok {
		for k := range toks {
			toks[k].dash = toks[k].dash || toks[k].pos == at // "S01 04" is read as "S01-04"
		}
	}

	end := m.titleEnd(len(toks))
	if m.tv < 0 {
		// "COMPLETE SERIES" with no season tag ends the title and means every season.
		for k := 1; k < len(toks); k++ {
			if isCompleteSeries(toks, k) {
				info.TV, info.CompleteSeries = true, true
				end = min(end, k)
				break
			}
		}
	}
	raw := body
	if end < len(toks) {
		raw = body[:toks[end].pos]
		info.Tags = s[toks[end].pos:]
	}
	if m.tv >= 0 {
		parseEpisode(&info, toks, m.tv)
	} else if sm := reDashEpisode.FindStringSubmatchIndex(raw); sm != nil {
		// "Il nome della rosa - 03-04 - 1080p": episodes 3 and 4, season unknown.
		info.TV = true
		first, _ := strconv.Atoi(raw[sm[2]:sm[3]])
		last := first
		if sm[4] >= 0 {
			last, _ = strconv.Atoi(raw[sm[4]:sm[5]])
		}
		for n := first; n <= max(first, last); n++ {
			info.Episodes = append(info.Episodes, n)
		}
		raw = raw[:sm[0]]
	}
	info.Title, info.AltTitles = titles(raw)
	if m.year >= 0 {
		info.Year, _ = strconv.Atoi(toks[m.year].text)
	}
	parseTags(&info, toks[end:])
	return info
}

// FileName is the name of a file of a torrent, without its extension, as Parse
// can read it. In the name of a release the first word is always the title, and
// Parse looks for no episode there; the file of a pack often begins with it,
// since its folder says the show ("S01E03 - Title", "1x03 Title", "Episodio 3"):
// such a name gets a word before it, and led is true. A number that begins the
// title of the episode ("S01E03 - 24 ore") is not the end of a range, unless it
// is the next episode; nor is one written with more or fewer digits than the
// episode ("S01E03 - 7").
func FileName(name string) (clean string, led bool) {
	const first = "x"
	if m := reNumberAfter.FindStringSubmatchIndex(name); m != nil {
		ep, _ := strconv.Atoi(name[m[2]:m[3]])
		n, _ := strconv.Atoi(name[m[4]:m[5]])
		if word := m[6] >= 0; word && n != ep+1 || m[3]-m[2] != m[5]-m[4] {
			name = name[:m[3]] + " . " + name[m[4]:]
		}
	}
	// The first word is the episode when nothing is before it but the word put
	// there ("S01E01-E02 - Title" says E02 alone without it), and not when only
	// the rest says a season ("Ep. 3 - S01E03").
	with := first + " " + name
	plain, all := Parse(name), Parse(with)
	if all.Title == first && all.Year == 0 && len(all.Episodes) > 0 && (all.Season > 0 || plain.Season == 0 || SpecialEpisodes(with) != nil) {
		return with, true
	}
	return name, false
}

// reNumberAfter is an episode, a dash between spaces and a number; the last
// group is there when a word follows.
var reNumberAfter = regexp.MustCompile(`(?i)(?:\d+x|e|\bep\.? ?|\bepisod[eio]+ |\bpuntata )(\d{1,4})[\])]? +[-–] +(\d{1,3})(?:( +\pL)|[^\pL\pN]|$)`)

// WithoutTitleNumber is the name of a file whose episode is followed by a
// number that may be the end of a range or the title of the episode ("S01E03 -
// 04 Title", "S01E03 - 24"), with the number read as the title; ok is false for
// any other name. Only the other files of the torrent can tell which it is.
func WithoutTitleNumber(name string) (clean string, ok bool) {
	m := reNumberAfter.FindStringSubmatchIndex(name)
	if m == nil {
		return name, false
	}
	return name[:m[3]] + " . " + name[m[4]:], true
}

// EpisodeTitle is the title of the episode in the name of a file, "" when it has
// none: what is between the episode and the first tag. A word that may be a tag
// too ("Chi suona alla porta", "Titolo.CHI.SUB.ITA") is one when nothing but tags
// follows it, up to one that is no word; so a title that ends with one comes cut.
func EpisodeTitle(name string) string {
	name, _ = FileName(TrimExtension(name))
	body, _ := splitGroup(name)
	toks := tokenize(body)
	i := findMarkers(toks).tv
	if i < 0 {
		return ""
	}
	var info Info
	if i = parseEpisode(&info, toks, i); len(info.Episodes) == 0 {
		return ""
	}
	from, to := toks[i].pos+len(toks[i].text), len(body)
	for j := i + 1; j < len(toks); j++ {
		if u := toks[j].upper; endsTitle(u) && (!tagsAndWords[u] || onlyTags(toks[j+1:])) {
			to = toks[j].pos
			break
		}
	}
	return strings.Trim(body[from:to], " ._-–+[]()")
}

// endsTitle reports whether a word is one that ends the title of an episode.
func endsTitle(u string) bool {
	return isTagWord(u) || subtitleMarkers[u] || reYear.MatchString(u)
}

// onlyTags reports whether toks are tags up to one that is no word of a title,
// or to the end.
func onlyTags(toks []token) bool {
	for _, t := range toks {
		_, short := shortLanguages[t.upper]
		switch {
		case tagsAndWords[t.upper], betweenTags[t.upper], short, reNumber.MatchString(t.upper):
		default:
			return endsTitle(t.upper) || reAudioFormat.MatchString(t.upper)
		}
	}
	return true
}

// tagsAndWords are the tags that are words of a title, or names, too: Italian
// ("Chi suona alla porta", "Le vie del signore"), or of the other
// languages of the titles. What follows them tells which they are (EpisodeTitle).
var tagsAndWords = map[string]bool{
	"CHI": true, "LAT": true, "FIN": true, "DAN": true, "POL": true, "POR": true, "GRE": true, "NOR": true, "SPA": true,
	"ARA": true, "THA": true, "VIE": true, "RUM": true, "RON": true, "TUR": true, "HUN": true, "RUS": true, "JAP": true,
	"BUL": true, "HIN": true, "LAV": true, "FAS": true, "CES": true, "ESP": true, "DEU": true,
	"ITALIAN": true, "ITALIANO": true, "ENGLISH": true, "FRENCH": true, "GERMAN": true, "SPANISH": true, "CASTELLANO": true,
	"LATINO": true, "JAPANESE": true, "KOREAN": true, "RUSSIAN": true, "CHINESE": true, "MANDARIN": true, "CANTONESE": true,
	"POLISH": true, "LEKTOR": true, "CZECH": true, "SLOVAK": true, "HUNGARIAN": true, "TURKISH": true, "PORTUGUESE": true,
	"BRAZILIAN": true, "DUTCH": true, "FLEMISH": true, "SWEDISH": true, "DANISH": true, "NORWEGIAN": true, "FINNISH": true,
	"GREEK": true, "HEBREW": true, "ARABIC": true, "HINDI": true, "UKRAINIAN": true, "BULGARIAN": true, "ROMANIAN": true,
	"CROATIAN": true, "SERBIAN": true, "SLOVENIAN": true, "BOSNIAN": true, "MACEDONIAN": true, "ALBANIAN": true, "THAI": true,
	"VIETNAMESE": true, "PERSIAN": true, "LITHUANIAN": true, "LATVIAN": true, "ESTONIAN": true, "ICELANDIC": true,
	"INDONESIAN": true, "MALAY": true, "CATALAN": true, "BENGALI": true, "TAMIL": true, "GEORGIAN": true, "MONGOLIAN": true,
	"WEB": true, "CAM": true, "DVD": true, "SCREENER": true, "OPUS": true,
	"SUB": true, "SUBS": true, "SUBTITLES": true, "SOTTOTITOLI": true,
}

// betweenTags are the words that stand among the tags and are none the parser
// reads.
var betweenTags = map[string]bool{
	"DL": true, "RIP": true, "H": true, "MULTI": true, "DUAL": true, "AUDIO": true, "DUB": true, "DUBBED": true, "LD": true, "MD": true,
	"AMZN": true, "NF": true, "DSNP": true, "HMAX": true, "ATVP": true, "PCOK": true, "PMTP": true, "HULU": true, "ITUNES": true, "CR": true,
	"REPACK": true, "PROPER": true, "INTERNAL": true, "FORCED": true, "HDR": true, "HDR10": true, "DV": true, "10BIT": true, "8BIT": true,
}

// titles returns the title in raw and, when raw holds several titles, each
// of them: "Italian title - original title" and "Italian title (original
// title)" both give the two titles as alternatives.
func titles(raw string) (string, []string) {
	// "(Annaud, 1986)": the year ends the title inside an open parenthesis,
	// together with other words (the director). Drop them.
	if i := strings.LastIndexAny(raw, "(["); i >= 0 && !strings.ContainsAny(raw[i:], ")]") {
		raw = raw[:i]
	}
	// Titles in parentheses are alternatives.
	main := raw
	var inner []string
	for {
		open := strings.IndexAny(main, "([")
		if open < 0 {
			break
		}
		n := strings.IndexAny(main[open:], ")]")
		if n < 0 {
			break
		}
		inner = append(inner, main[open+1:open+n])
		main = main[:open] + " " + main[open+n+1:]
	}

	title := joinWords(main)
	candidates := strings.Split(strings.ReplaceAll(main, " – ", " - "), " - ")
	candidates = append(candidates, inner...)
	if len(candidates) < 2 {
		return title, nil
	}
	var alts []string
	for _, c := range candidates {
		if w := joinWords(c); w != "" {
			alts = append(alts, w)
		}
	}
	return title, alts
}

// joinWords returns the words of s separated by single spaces, without
// trailing edition words.
func joinWords(s string) string {
	toks := tokenize(s)
	for len(toks) > 1 {
		last := toks[len(toks)-1].upper
		if editions[last] {
			toks = toks[:len(toks)-1]
			continue
		}
		if last == "CUT" && len(toks) > 2 {
			if prev := toks[len(toks)-2].upper; prev == "DIRECTORS" || prev == "DIRECTOR'S" {
				toks = toks[:len(toks)-2]
				continue
			}
		}
		break
	}
	words := make([]string, len(toks))
	for i, t := range toks {
		words[i] = t.text
	}
	return strings.Join(words, " ")
}

func parseEpisode(info *Info, toks []token, i int) (last int) {
	info.TV = true
	u := toks[i].upper
	if sm := reEpisode.FindStringSubmatch(u); sm != nil {
		info.Season, _ = strconv.Atoi(sm[1])
		for _, e := range reEpisodeNum.FindAllStringSubmatch(sm[2], -1) {
			n, _ := strconv.Atoi(e[1])
			info.Episodes = append(info.Episodes, n)
		}
	} else if sm := reCrossFormat.FindStringSubmatch(u); sm != nil {
		info.Season, _ = strconv.Atoi(sm[1])
		n, _ := strconv.Atoi(sm[2])
		info.Episodes = []int{n}
	} else if list := seasonListAt(toks, i); list != nil {
		info.Season, info.Seasons = list[0], list
		return i
	} else if n := seasonWordAt(toks, i); n > 0 {
		// "Season 01", "Stagione 1": a whole season, unless an episode follows
		// ("Season 1 Episode 2", "Stagione 1 E02"), or the mark of a part.
		info.Season = n
		part, end := partAt(toks, i+2)
		e, j := episodeAfter(toks, end)
		if j < 0 {
			info.Part = part
			return i
		}
		info.Episodes, i = []int{e}, j
	} else if sm := reSeason.FindStringSubmatch(u); sm != nil {
		info.Season, _ = strconv.Atoi(sm[1])
		part, end := partAt(toks, i+1)
		// "S01.E05", "S01 E05", "S01 Ep05", "S01 Episodio 5", "S06 Part 1 E05"
		if n, j := episodeAfter(toks, end); j >= 0 {
			info.Episodes, i = []int{n}, j
		} else if part != "" {
			info.Part = part
			return i
		}
		if len(info.Episodes) == 0 {
			// A whole season, or several: "S01-S02", "S01 S02", "S01 02".
			if seasons, j := seasonRun(toks, i, info.Season); len(seasons) > 1 {
				info.Seasons = seasons
				info.Absolute = absoluteAfter(toks, j)
			}
			return i
		}
	} else if sm := reSeasonPart.FindStringSubmatch(u); sm != nil {
		info.Season, _ = strconv.Atoi(sm[1])
		e, j := episodeAfter(toks, i)
		if j < 0 {
			part, _ := strconv.Atoi(sm[2])
			info.Part = fmt.Sprintf("parte %d", part)
			return i
		}
		info.Episodes, i = []int{e}, j
	} else if sm := reBareEpisode.FindStringSubmatch(u); sm != nil {
		n, _ := strconv.Atoi(sm[1]) // no season: Season stays 0
		info.Episodes = []int{n}
	} else if episodeWordAt(toks, i) {
		n, _ := strconv.Atoi(toks[i+1].upper)
		info.Episodes, i = []int{n}, i+1
	}
	// A range such as S01E01-E05, or S01E01-05 and S01E1-5 after a dash.
	if i+1 < len(toks) && len(info.Episodes) > 0 {
		next := toks[i+1]
		sm := reRangeTail.FindStringSubmatch(sameSeasonTail(next, info.Season, info.Episodes[len(info.Episodes)-1]))
		if sm != nil && sm[1] == "" && !next.dash {
			sm = nil // a bare number is the end of a range only after a dash
		}
		if sm != nil {
			last, _ := strconv.Atoi(sm[1] + sm[2])
			for n := info.Episodes[len(info.Episodes)-1] + 1; n <= last; n++ {
				info.Episodes = append(info.Episodes, n)
			}
			i++
		}
	}
	return i
}

// sameSeasonTail is the end of a range that says its season again, as the "E02"
// of "S01E01-S01E02" and of "1x01-1x02", also without a dash when it is the
// episode after last ("S01E01+S01E02"); any other token is as it is.
func sameSeasonTail(t token, season, last int) string {
	e := sameSeasonEpisode(t.upper, strconv.Itoa(season))
	if n, err := strconv.Atoi(e); err != nil || !t.dash && n != last+1 {
		return t.upper
	}
	return "E" + e
}

// sameSeasonEpisode is the episode of a word that writes one episode of a
// season ("S01E02", "1x02"), "" when it is of another season or no such word.
func sameSeasonEpisode(word, season string) string {
	for _, re := range []*regexp.Regexp{reOneEpisode, reCrossFormat} {
		if sm := re.FindStringSubmatch(word); sm != nil {
			a, _ := strconv.Atoi(sm[1])
			if b, _ := strconv.Atoi(season); a == b {
				return sm[2]
			}
		}
	}
	return ""
}

// episodeAfter reads the episode written after a season that ends at toks[i]:
// "E05", "Ep05", "Ep. 05", "Episodio 5", "Episodi 1-6" (the first of them). j is
// the token of its number, -1 when no episode follows.
func episodeAfter(toks []token, i int) (n, j int) {
	if i+1 >= len(toks) {
		return 0, -1
	}
	u := toks[i+1].upper
	for _, re := range []*regexp.Regexp{reRangeEnd, reBareEpisode} {
		if sm := re.FindStringSubmatch(u); sm != nil {
			n, _ = strconv.Atoi(sm[1])
			return n, i + 1
		}
	}
	if episodeWordAt(toks, i+1) {
		n, _ = strconv.Atoi(toks[i+2].upper)
		return n, i + 2
	}
	return 0, -1
}

// parseTags reads quality, dubbing and language tags.
func parseTags(info *Info, toks []token) {
	addTo := func(list *[]string, lang string) {
		if !slices.Contains(*list, lang) {
			*list = append(*list, lang)
		}
	}
	short := shortLanguagesAt(toks)
	// language returns the language of the tag toks[i]: a tag in languages,
	// or a two-letter code next to a signal.
	language := func(i int) (string, bool) {
		if lang, ok := languages[toks[i].upper]; ok {
			return lang, true
		}
		lang, ok := short[i]
		return lang, ok
	}
	startsLanguage := func(i int) bool {
		if i >= len(toks) {
			return false
		}
		if _, ok := language(i); ok {
			return true
		}
		_, ok := subtitleOnly(toks[i].upper)
		return ok
	}

	for i := 0; i < len(toks); i++ {
		u := toks[i].upper
		next := ""
		if i+1 < len(toks) {
			next = toks[i+1].upper
		}

		if lang, ok := subtitleOnly(u); ok {
			addTo(&info.Subtitles, lang)
			continue
		}
		if subtitleMarkers[u] {
			if u == polishSubtitles {
				addTo(&info.Subtitles, "pl")
			}
			// SUB followed by languages: all of them are subtitles (SUB.ITA, Sub ita.eng).
			for startsLanguage(i + 1) {
				i++
				lang, ok := language(i)
				if !ok {
					lang, _ = subtitleOnly(toks[i].upper)
				}
				addTo(&info.Subtitles, lang)
			}
			continue
		}
		if _, ok := language(i); ok && editionWords[next] {
			i++ // "French Remaster": an edition, not an audio track
			continue
		}
		if lang, ok := language(i); ok {
			// A language right before a SUB that names no language itself is
			// a subtitle (ENG.ITA.SUB); otherwise it is audio (ITA.SUB.ITA).
			// After an audio format ("AC3.ITA.SUBS") the language names the audio
			// track and SUBS are subtitles of no stated language; only when no
			// audio language was read before it ("ENG AC3 ITA SUB" stays English
			// audio with Italian subtitles). Napisy names Polish itself: only
			// PL before it is a subtitle ("ITA Napisy" is Italian audio).
			if subtitleMarkers[next] && !startsLanguage(i+2) && !(i > 0 && audioFormats[toks[i-1].upper] && len(info.Audio) == 0) &&
				(next != polishSubtitles || lang == "pl") {
				addTo(&info.Subtitles, lang)
			} else {
				if _, long := languages[u]; !long && !slices.Contains(info.Audio, lang) {
					addTo(&info.ShortAudio, lang)
				}
				addTo(&info.Audio, lang)
			}
			continue
		}

		switch {
		case codecs[u] != CodecUnknown && info.Codec == CodecUnknown:
			info.Codec = codecs[u]
		case u == "H" && (next == "264" || next == "265") && info.Codec == CodecUnknown:
			info.Codec = codecs["H"+next]
			i++
		case u == "MULTI" || u == "DUAL":
			info.Multi = true
		case u == "MD" || u == "LD":
			info.Dubbing = u
		case reResolution.MatchString(u):
			info.Quality.Resolution, _ = strconv.Atoi(reResolution.FindStringSubmatch(u)[1])
		case u == "4K" || (u == "UHD" && info.Quality.Resolution == 0):
			info.Quality.Resolution = 2160
		case u == "WEB" && next == "DL", u == "WEB" && next == "RIP":
			src := SourceWEBDL
			if next == "RIP" {
				src = SourceWEBRip
			}
			setSource(info, src)
			i++
		case u == "BLU" && next == "RAY":
			setSource(info, SourceBluray)
			i++
		default:
			if src, ok := sources[u]; ok {
				setSource(info, src)
			}
		}
	}
}

// setSource records src unless a more telling source was already found:
// captures and screeners win over everything, Remux over other disc sources.
func setSource(info *Info, src Source) {
	cur := info.Quality.Source
	switch {
	case cur == SourceUnknown, src.pirated() && !cur.pirated(), src == SourceRemux && !cur.pirated():
		info.Quality.Source = src
	}
}

// SpecialEpisodes returns the episodes of a name that says season 0 itself
// ("Show.S00E05", "S00E01E02", "S00.E05", "0x05"): the specials of a show. It
// is nil for any other name, and in particular for a name with episodes but no
// season ("E05", "Episodio 3", "Show - 03 -"), which Parse also gives Season 0
// for lack of one: that is not a special.
func SpecialEpisodes(name string) []int {
	info := Parse(name)
	if !info.TV || info.Season != 0 || len(info.Episodes) == 0 {
		return nil
	}
	s := TrimExtension(name)
	body, group := splitGroup(s)
	toks := tokenize(body)
	m := findMarkers(toks)
	if !m.found() && group != "" {
		toks = tokenize(s)
		m = findMarkers(toks)
	}
	if m.tv < 0 {
		return nil
	}
	u := toks[m.tv].upper
	if !reEpisode.MatchString(u) && !reSeason.MatchString(u) && !reCrossFormat.MatchString(u) {
		return nil
	}
	return slices.Clone(info.Episodes)
}
