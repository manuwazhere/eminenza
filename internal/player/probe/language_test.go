package probe

import "testing"

func TestLanguage(t *testing.T) {
	for _, c := range []struct {
		tag, title string
		doubtful   bool
		want       string
		from       LanguageSource
	}{
		{"ita", "", false, "it", FromTag},
		{"it-IT", "", false, "it", FromTag},
		{"GER", "", false, "de", FromTag},
		{"deu", "", false, "de", FromTag},
		{"nap", "", false, "nap", FromTag}, // Neapolitan has no short code
		{"und", "", false, "", FromNothing},
		{"", "", false, "", FromNothing},
		{"", "Italiano AC3 5.1", false, "it", FromTitle},
		{"und", "ITA DTS", false, "it", FromTitle},
		{"", "Digital Surround", false, "", FromNothing}, // "digITAl" is not ITA
		{"", "Italian / English", false, "", FromNothing},
		{"ita", "English", false, "it", FromTag},
		{"eng", "Italiano", false, "en", FromTag},
		{"eng", "Italiano", true, "it", FromTitle},
		{"eng", "English 5.1", true, "en", FromTitle},
		{"eng", "", true, "en", FromDefault},
		{"ita", "", true, "it", FromTag},
	} {
		got, from := language(c.tag, c.title, c.doubtful)
		if got != c.want || from != c.from {
			t.Errorf("language(%q, %q, %v) = %q from %q, want %q from %q", c.tag, c.title, c.doubtful, got, from, c.want, c.from)
		}
	}
}

// ffprobe says "eng" of a Matroska track with no language element.
func TestAnEnglishNobodyWrote(t *testing.T) {
	f := load(t, "mkv_no_language")
	if a := f.Audio[0]; a.Language != "en" || a.LanguageFrom != FromDefault {
		t.Errorf("got %q from %q", a.Language, a.LanguageFrom)
	}
	if got := f.Speaks("it"); got != Unsure {
		t.Errorf("Speaks(it) = %v, want unsure", got)
	}
	if a := load(t, "mkv_untagged").Audio[0]; a.LanguageFrom != FromNothing {
		t.Errorf("und: got %q from %q", a.Language, a.LanguageFrom)
	}
}

func TestSpeaks(t *testing.T) {
	const head = `{"format":{"format_name":"matroska,webm"},"streams":[`
	const undVideo, engVideo = `{"codec_type":"video"}`, `{"codec_type":"video","tags":{"language":"eng"}}`
	aud := func(lang, title string) string {
		return `,{"codec_type":"audio","tags":{"language":"` + lang + `","title":"` + title + `"}}`
	}
	const itaSubs = `,{"codec_type":"subtitle","tags":{"language":"ita"}}`
	for _, c := range []struct {
		name, streams string
		want          Answer
	}{
		{"ita and eng", undVideo + aud("ita", "") + aud("eng", ""), Yes},
		{"eng only, the video says und", undVideo + aud("eng", ""), No},
		{"eng with Italian subtitles only", undVideo + aud("eng", "") + itaSubs, No},
		{"all eng: perhaps nobody wrote it", engVideo + aud("eng", "") + itaSubs, Unsure},
		{"all eng, but the title says it", engVideo + aud("eng", "Italiano"), Yes},
		{"eng and jpn", engVideo + aud("eng", "") + aud("jpn", ""), No},
		{"one without language", undVideo + aud("eng", "") + aud("", ""), Unsure},
		{"Italian commentary", undVideo + aud("eng", "") + aud("ita", "Commento del regista"), No},
		{"Italian audio description", undVideo + aud("eng", "") + aud("ita", "Audiodescrizione"), No},
		{"no audio", undVideo, No},
	} {
		f, err := Parse([]byte(head + c.streams + `]}`))
		if err != nil {
			t.Fatal(c.name, err)
		}
		if got := f.Speaks("it"); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
