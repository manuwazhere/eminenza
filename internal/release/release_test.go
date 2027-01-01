package release

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	bluray1080 := Quality{1080, SourceBluray}
	webdl1080 := Quality{1080, SourceWEBDL}

	tests := []struct {
		name string
		want Info
	}{
		// Movies.
		{"Il.Nome.Della.Rosa.1986.iTA.1080p.BluRay.x264-GRP",
			Info{Title: "Il Nome Della Rosa", Year: 1986, Quality: bluray1080, Group: "GRP", Audio: []string{"it"}}},
		{"The.Matrix.1999.ITALIAN.2160p.UHD.BluRay.x265-GRP",
			Info{Title: "The Matrix", Year: 1999, Quality: Quality{2160, SourceBluray}, Group: "GRP", Audio: []string{"it"}}},
		{"Alien.1979.Remastered.iTA.AC3.1080p.BDRip.x265-GRP",
			Info{Title: "Alien", Year: 1979, Quality: bluray1080, Group: "GRP", Audio: []string{"it"}}},
		{"Dune.Part.Two.2024.iTA.ENG.2160p.WEB-DL.DV.HDR10Plus.H265-GRP",
			Info{Title: "Dune Part Two", Year: 2024, Quality: Quality{2160, SourceWEBDL}, Group: "GRP", Audio: []string{"it", "en"}}},
		{"Big.Fat.Liar.2002.MULTi-ITA.1080p.BluRay.x264-GRP",
			Info{Title: "Big Fat Liar", Year: 2002, Quality: bluray1080, Group: "GRP", Audio: []string{"it"}, Multi: true}},
		{"Blade.Runner.2049.2017.1080p.BluRay.x264-GRP",
			Info{Title: "Blade Runner 2049", Year: 2017, Quality: bluray1080, Group: "GRP"}},
		{"1917.2019.ITA.1080p.WEBRip.x264-GRP",
			Info{Title: "1917", Year: 2019, Quality: Quality{1080, SourceWEBRip}, Group: "GRP", Audio: []string{"it"}}},
		{"Spider-Man",
			Info{Title: "Spider Man"}},
		{"The.Office.(US).S01E01.ITA.720p.WEB.x264-GRP",
			Info{Title: "The Office", AltTitles: []string{"The Office", "US"}, TV: true, Season: 1, Episodes: []int{1}, Quality: Quality{720, SourceWEBDL}, Group: "GRP", Audio: []string{"it"}}},
		{"Film.1990.FRENCH.Remastered.iTA.1080p.BluRay.x264-GRP",
			Info{Title: "Film", Year: 1990, Quality: bluray1080, Group: "GRP", Audio: []string{"it"}}},

		// "Italian" in the title is not a language tag.
		{"The.Italian.Job.2003.1080p.BluRay.x264-GRP",
			Info{Title: "The Italian Job", Year: 2003, Quality: bluray1080, Group: "GRP"}},
		{"Little.Italy.2018.1080p.WEB-DL.H264-GRP",
			Info{Title: "Little Italy", Year: 2018, Quality: webdl1080, Group: "GRP"}},

		// Subtitles are not audio.
		{"Big.Fat.Liar.2002.SUBITA.1080p.BluRay.x264-GRP",
			Info{Title: "Big Fat Liar", Year: 2002, Quality: bluray1080, Group: "GRP", Subtitles: []string{"it"}}},
		{"Chernobyl.S01E03.SUB.ITA.1080p.BluRay.x265-GRP",
			Info{Title: "Chernobyl", TV: true, Season: 1, Episodes: []int{3}, Quality: bluray1080, Group: "GRP", Subtitles: []string{"it"}}},
		{"Chernobyl.S01E03.SUB-ITA.1080p.BluRay.x265-GRP",
			Info{Title: "Chernobyl", TV: true, Season: 1, Episodes: []int{3}, Quality: bluray1080, Group: "GRP", Subtitles: []string{"it"}}},
		{"Big.Fat.Liar.2002.ENG.ITA.SUB.1080p.BluRay.x264-GRP",
			Info{Title: "Big Fat Liar", Year: 2002, Quality: bluray1080, Group: "GRP", Audio: []string{"en"}, Subtitles: []string{"it"}}},
		// SUB followed by a language names the subtitles; the ITA before it is audio.
		{"Film.2020.ITA.SUB.ITA.1080p.WEB-DL.x264-GRP",
			Info{Title: "Film", Year: 2020, Quality: webdl1080, Group: "GRP", Audio: []string{"it"}, Subtitles: []string{"it"}}},
		{"Film.ITA.SUB.ENG.1080p.WEB-DL.x264-GRP",
			Info{Title: "Film", Quality: webdl1080, Group: "GRP", Audio: []string{"it"}, Subtitles: []string{"en"}}},

		// Italian source tags, dubbing and excluded sources.
		{"Film.2022.iTA.DLMux.1080p.x264-GRP",
			Info{Title: "Film", Year: 2022, Quality: webdl1080, Group: "GRP", Audio: []string{"it"}}},
		{"Film.2022.iTA.BDMux.720p.x264-GRP",
			Info{Title: "Film", Year: 2022, Quality: Quality{720, SourceBluray}, Group: "GRP", Audio: []string{"it"}}},
		{"Film.2022.iTA.HDTVMux.720p.x264-GRP",
			Info{Title: "Film", Year: 2022, Quality: Quality{720, SourceHDTV}, Group: "GRP", Audio: []string{"it"}}},
		{"Film.2024.iTALiAN.MD.720p.WEB.x264-GRP",
			Info{Title: "Film", Year: 2024, Quality: Quality{720, SourceWEBDL}, Dubbing: "MD", Group: "GRP", Audio: []string{"it"}}},
		{"Film.2024.ITA.HDCAM.1080p.BluRay.x264-GRP",
			Info{Title: "Film", Year: 2024, Quality: Quality{1080, SourceCAM}, Group: "GRP", Audio: []string{"it"}}},
		{"Film.2024.1080p.BluRay.REMUX.AVC.ITA-GRP",
			Info{Title: "Film", Year: 2024, Quality: Quality{1080, SourceRemux}, Group: "GRP", Audio: []string{"it"}}},

		// Series.
		{"Chernobyl.S01E01-E05.ITA.1080p.WEB-DL.H264-GRP",
			Info{Title: "Chernobyl", TV: true, Season: 1, Episodes: []int{1, 2, 3, 4, 5}, Quality: webdl1080, Group: "GRP", Audio: []string{"it"}}},
		{"Chernobyl.S01.COMPLETE.ITA.ENG.1080p.BluRay.x265-GRP",
			Info{Title: "Chernobyl", TV: true, Season: 1, Quality: bluray1080, Group: "GRP", Audio: []string{"it", "en"}}},
		{"The.Bear.S02E05.iTA-ENG.1080p.WEBMux.x264-GRP",
			Info{Title: "The Bear", TV: true, Season: 2, Episodes: []int{5}, Quality: Quality{1080, SourceWEBRip}, Group: "GRP", Audio: []string{"it", "en"}}},
		{"Breaking.Bad.S05E14.ITA.720p.HDTV.x264-GRP",
			Info{Title: "Breaking Bad", TV: true, Season: 5, Episodes: []int{14}, Quality: Quality{720, SourceHDTV}, Group: "GRP", Audio: []string{"it"}}},
		{"Show.1x05.ITA.720p.WEB.x264-GRP",
			Info{Title: "Show", TV: true, Season: 1, Episodes: []int{5}, Quality: Quality{720, SourceWEBDL}, Group: "GRP", Audio: []string{"it"}}},

		// Real file names.
		{"Wake.Up.Dead.Man.A.Knives.Out.Mystery.2025.4K.HDR.DV.2160p.WEBDL Ita Eng x265-NAHOM.mkv",
			Info{Title: "Wake Up Dead Man A Knives Out Mystery", Year: 2025, Quality: Quality{2160, SourceWEBDL}, Group: "NAHOM", Audio: []string{"it", "en"}}},
		{"Fino alla fine del mondo - Until the End of the World (1991) 1080p H.264 ITA AC3 ENG AC3 Sub NUITA ENG NUENG.mkv",
			Info{Title: "Fino alla fine del mondo Until the End of the World", AltTitles: []string{"Fino alla fine del mondo", "Until the End of the World"},
				Year: 1991, Quality: Quality{1080, SourceUnknown}, Audio: []string{"it", "en"}, Subtitles: []string{"it", "en"}}},
		{"Princess.Mononoke.1997.BDRemux.1080p Ita Eng Jap x264-NAHOM.mkv",
			Info{Title: "Princess Mononoke", Year: 1997, Quality: Quality{1080, SourceRemux}, Group: "NAHOM", Audio: []string{"it", "en", "ja"}}},
		{"Primer (2004) [WEBRip] [1080p] [YQS.AM].mp4",
			Info{Title: "Primer", Year: 2004, Quality: Quality{1080, SourceWEBRip}}},
		{"Manhunter - Frammenti di un omicidio (1986) 1080p H265 BluRay Rip ita eng AC3 2.0 sub ita NUita Licdom.mkv",
			Info{Title: "Manhunter Frammenti di un omicidio", AltTitles: []string{"Manhunter", "Frammenti di un omicidio"},
				Year: 1986, Quality: bluray1080, Audio: []string{"it", "en"}, Subtitles: []string{"it"}}},
		{"Identity.2003.1080p.BluRay.ENG.LATINO.ITA.DTS.5.1.H264-BEN.THE.MEN.mkv",
			Info{Title: "Identity", Year: 2003, Quality: bluray1080, Group: "BEN.THE.MEN", Audio: []string{"en", "es", "it"}}},
		{"The Blues Brothers Extended (1980) AC3 2.0 ITA 5.1 ENG 1080p H265 sub ita.eng Sp33dy94 MONCrew.mkv",
			Info{Title: "The Blues Brothers", Year: 1980, Quality: Quality{1080, SourceUnknown}, Audio: []string{"it", "en"}, Subtitles: []string{"it", "en"}}},
		{"East.of.Eden.2026.S01E01.Brothers.1080p.ITA-ENG.MULTI.WEBRip.x265.AAC-V3SP4EV3R.mkv",
			Info{Title: "East of Eden", Year: 2026, TV: true, Season: 1, Episodes: []int{1}, Quality: Quality{1080, SourceWEBRip},
				Group: "V3SP4EV3R", Audio: []string{"it", "en"}, Multi: true}},
		{"Carrie.S01E01.FIRST.PERIOD.1080p.AMZN.WEB-DL.DDP5.1.ENG.Atmos.ITA.H265-TBK.mkv",
			Info{Title: "Carrie", TV: true, Season: 1, Episodes: []int{1}, Quality: webdl1080, Group: "TBK", Audio: []string{"en", "it"}}},
		{"Sex and the City s01e1 [XviD ITA] [TNT Village].avi",
			Info{Title: "Sex and the City", TV: true, Season: 1, Episodes: []int{1}, Audio: []string{"it"}}},
		// From Alfa through Prowlarr: spaces, parentheses and dashes instead of dots,
		// the original title in parentheses, the director next to the year.
		{"Il Nome della Rosa (The Name of The Rose) (Annaud, 1986) (French Remaster) (Ita Audio Fixed) (BDRip - 1080p x264 - ITA AC3 2.0 ENG 5.1 AAC VL from DTSMA - SubITA SubLAT SubENG).mkv",
			Info{Title: "Il Nome della Rosa", AltTitles: []string{"Il Nome della Rosa", "The Name of The Rose"}, Year: 1986, Quality: bluray1080,
				Audio: []string{"it", "en"}, Subtitles: []string{"it", "es", "en"}}},
		// Episodes of the 2019 miniseries, not the 1986 movie.
		{"Il nome della rosa - 03-04 - 1080p x264 - ITA-ENG AUDIO [BRSHNKV",
			Info{Title: "Il nome della rosa", TV: true, Episodes: []int{3, 4}, Quality: Quality{1080, SourceUnknown}, Audio: []string{"it", "en"}}},
		{"Il nome della rosa - 08 (Finale) - 720p x264 - ITA-ENG AUDIO [BR",
			Info{Title: "Il nome della rosa", TV: true, Episodes: []int{8}, Quality: Quality{720, SourceUnknown}, Audio: []string{"it", "en"}}},
		{"Il nome della rosa - 05 - 1080p ITA",
			Info{Title: "Il nome della rosa", TV: true, Episodes: []int{5}, Quality: Quality{1080, SourceUnknown}, Audio: []string{"it"}}},
		{"Show.E01.ITA.1080p.WEB-DL.x264-GRP",
			Info{Title: "Show", TV: true, Episodes: []int{1}, Quality: webdl1080, Group: "GRP", Audio: []string{"it"}}},
		{"Show Ep 01 ITA 720p WEBRip",
			Info{Title: "Show", TV: true, Episodes: []int{1}, Quality: Quality{720, SourceWEBRip}, Audio: []string{"it"}}},
		{"Show.EP03.ITA.720p.WEBRip.x264-GRP",
			Info{Title: "Show", TV: true, Episodes: []int{3}, Quality: Quality{720, SourceWEBRip}, Group: "GRP", Audio: []string{"it"}}},
		{"Show.S02.E05.ITA.720p.WEBRip.x264-GRP",
			Info{Title: "Show", TV: true, Season: 2, Episodes: []int{5}, Quality: Quality{720, SourceWEBRip}, Group: "GRP", Audio: []string{"it"}}},
		// A dash and a number in a movie title are not an episode without the trailing dash.
		{"Fantozzi - 2000 La clonazione (1999) 1080p ITA",
			Info{Title: "Fantozzi 2000 La clonazione", AltTitles: []string{"Fantozzi", "2000 La clonazione"}, Year: 1999, Quality: Quality{1080, SourceUnknown}, Audio: []string{"it"}}},

		// "m1080p", "m720p": MKV rips, the "m" is not part of the resolution.
		{"Il Nome Della Rosa (1986) BDRip m1080p ITA ENG.mkv",
			Info{Title: "Il Nome Della Rosa", Year: 1986, Quality: bluray1080, Audio: []string{"it", "en"}}},
		{"Film.2020.ITA.m720p.x264-GRP",
			Info{Title: "Film", Year: 2020, Quality: Quality{720, SourceUnknown}, Group: "GRP", Audio: []string{"it"}}},
		{"Film 2020 m1080p ITA",
			Info{Title: "Film", Year: 2020, Quality: Quality{1080, SourceUnknown}, Audio: []string{"it"}}},

		// Source and resolution written together.
		{"The Name of the Rose (1986) [BDRip720p.Ita Eng][Nautilus-BT]",
			Info{Title: "The Name of the Rose", Year: 1986, Quality: Quality{720, SourceBluray}, Audio: []string{"it", "en"}}},
		{"Il Nome Della Rosa (1986) [BDRip720p Ita-Eng] by Pitt@Sk8.mkv",
			Info{Title: "Il Nome Della Rosa", Year: 1986, Quality: Quality{720, SourceBluray}, Audio: []string{"it", "en"}}},
		{"Film.2020.ITA.1080pWEBRip.x264-GRP",
			Info{Title: "Film", Year: 2020, Quality: Quality{1080, SourceWEBRip}, Group: "GRP", Audio: []string{"it"}}},

		// A book: no quality at all.
		{"Umberto Eco - Il nome della rosa [LIT ITA] TNT Village",
			Info{Title: "Umberto Eco Il nome della rosa", AltTitles: []string{"Umberto Eco", "Il nome della rosa"}, Audio: []string{"it"}}},
		{"The.Leopard.S01E01.Episode.1.1080p.NF.WEB-DL.DUAL.DDP5.1.H.264-FLUX.mkv",
			Info{Title: "The Leopard", TV: true, Season: 1, Episodes: []int{1}, Quality: webdl1080, Group: "FLUX", Multi: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse(tt.name)
			got.Tags = ""            // checked in TestTags
			got.Codec = CodecUnknown // checked in TestCodec
			tt.want.Name = tt.name
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Parse(%q)\n got  %+v\n want %+v", tt.name, got, tt.want)
			}
		})
	}
}

func TestTags(t *testing.T) {
	tests := map[string]string{
		"The.Italian.Job.2003.1080p.BluRay.x264-GRP":          "2003.1080p.BluRay.x264-GRP",
		"Chernobyl.S01E03.SUB.ITA.1080p.BluRay.x265-GRP":      "S01E03.SUB.ITA.1080p.BluRay.x265-GRP",
		"Film.ITA.SUB.ENG.1080p.WEB-DL.x264-GRP":              "ITA.SUB.ENG.1080p.WEB-DL.x264-GRP",
		"Primer (2004) [WEBRip] [1080p] [YQS.AM].mp4":         "2004) [WEBRip] [1080p] [YQS.AM]",
		"Sex and the City s01e1 [XviD ITA] [TNT Village].avi": "s01e1 [XviD ITA] [TNT Village]",
		"Spider-Man": "",
		"Il nome della rosa - The Name of the Rose (1986) 1080p ITA ENG.mkv": "1986) 1080p ITA ENG",
	}
	for name, want := range tests {
		if got := Parse(name).Tags; got != want {
			t.Errorf("Parse(%q).Tags = %q, want %q", name, got, want)
		}
	}
}

func TestQualityString(t *testing.T) {
	tests := map[Quality]string{
		{1080, SourceWEBDL}:   "WEBDL-1080p",
		{2160, SourceBluray}:  "Bluray-2160p",
		{720, SourceWEBRip}:   "WEBRip-720p",
		{0, SourceCAM}:        "CAM",
		{1080, SourceUnknown}: "Unknown-1080p",
	}
	for q, want := range tests {
		if got := q.String(); got != want {
			t.Errorf("%+v.String() = %q, want %q", q, got, want)
		}
	}
}

func TestSeasonPack(t *testing.T) {
	if !Parse("Show.S02.ITA.1080p.WEB-DL.x264-GRP").SeasonPack() {
		t.Error("S02 should be a season pack")
	}
	if Parse("Show.S02E01.ITA.1080p.WEB-DL.x264-GRP").SeasonPack() {
		t.Error("S02E01 should not be a season pack")
	}
	if Parse("Film.2020.ITA.1080p.WEB-DL.x264-GRP").SeasonPack() {
		t.Error("a movie is not a season pack")
	}
}

func TestCovers(t *testing.T) {
	tests := []struct {
		name            string
		season, episode int
		want            bool
	}{
		{"Show.S02E05.ITA.1080p.WEB-DL-GRP", 2, 5, true},
		{"Show.S02E05.ITA.1080p.WEB-DL-GRP", 2, 6, false},
		{"Show.S02E05.ITA.1080p.WEB-DL-GRP", 2, 0, false}, // one episode is not the season
		{"Show.S02E01-E08.ITA.1080p.WEB-DL-GRP", 2, 6, true},
		{"Show.S02.COMPLETE.ITA.1080p.WEB-DL-GRP", 2, 6, true},
		{"Show.S02.COMPLETE.ITA.1080p.WEB-DL-GRP", 2, 0, true},
		{"Show.S02.COMPLETE.ITA.1080p.WEB-DL-GRP", 3, 0, false},
		{"Film.2020.ITA.1080p.WEB-DL-GRP", 1, 1, false},
	}
	for _, tt := range tests {
		if got := Parse(tt.name).Covers(tt.season, tt.episode); got != tt.want {
			t.Errorf("%s Covers(%d, %d) = %v, want %v", tt.name, tt.season, tt.episode, got, tt.want)
		}
	}
}

// Four real names of «Il nome della rosa» (1986), also in
// testdata/release_names.tsv: the facts their notes there state.
func TestFilm192Names(t *testing.T) {
	tests := []struct {
		name      string
		year      int
		audio     []string
		subtitles []string
	}{
		{"Il Nome della Rosa The Name of The Rose Annaud 1986 French Remaster Ita Audio Fixed BDRip 1080p x264 ITA AC3 2.0 ENG 5 1 AAC VL from DTSMA SubITA SubLAT SubENG-mkv",
			1986, []string{"it", "en"}, []string{"it", "es", "en"}},
		{"Der Name Der Rose 1986 1080p ENG ITA MultiSub x265 BluRay Il Nome Della Rosa The Name Of The-Rose",
			1986, []string{"en", "it"}, nil},
		{"Il Nome della Rosa (Annaud,1986) (French Remaster) - (BDRip 1080p - Ita 2.0 Eng Aac 2.0 from DTSHD - SubIta SubEng).mkv",
			1986, []string{"it", "en"}, []string{"it", "en"}},
		{"The Name of the Rose [BDRip-1080p-Mkv-Ita/Eng/Esp-Ac3-MultiSub][",
			0, []string{"it", "en", "es"}, nil},
	}
	for _, tt := range tests {
		got := Parse(tt.name)
		if got.Quality != (Quality{1080, SourceBluray}) || got.Year != tt.year || got.TV ||
			!reflect.DeepEqual(got.Audio, tt.audio) || !reflect.DeepEqual(got.Subtitles, tt.subtitles) {
			t.Errorf("%s:\n got quality %s, year %d, tv %v, audio %v, subs %v", tt.name, got.Quality, got.Year, got.TV, got.Audio, got.Subtitles)
		}
	}
}

func TestCodec(t *testing.T) {
	tests := []struct {
		name string
		want Codec
	}{
		{"Il.nome.della.rosa.1986.1080p.BluRay.x264-GRP", CodecH264},
		{"Heat.1995.1080p.BluRay.H.264.ITA.ENG-GRP", CodecH264},
		{"Heat.1995.1080p.WEB-DL.AVC.ITA-GRP", CodecH264},
		{"Heat.1995.1080p.BluRay.x265.10bit.ITA-GRP", CodecHEVC},
		{"Heat.1995.2160p.WEB-DL.H.265.ITA-GRP", CodecHEVC},
		{"Heat.1995.2160p.WEB-DL.HEVC.ITA-GRP", CodecHEVC},
		{"Heat.1995.1080p.WEB-DL.AV1.ITA-GRP", CodecAV1},
		{"Heat.1995.DVDRip.XviD.ITA-GRP", CodecLegacy},
		{"Heat.1995.1080p.BluRay.ITA-GRP", CodecUnknown},
		{"The.H.264.Mystery.2001.1080p.ITA", CodecUnknown}, // codec words in the title are not tags
	}
	for _, tc := range tests {
		if got := Parse(tc.name).Codec; got != tc.want {
			t.Errorf("Parse(%q).Codec = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Packs of several seasons list their seasons; one season, an episode or a
// range of episodes do not.
func TestMultiSeason(t *testing.T) {
	multi := []struct {
		name    string
		seasons []int
		label   string
	}{
		{"Fleabag.S01 02.ITA.MULTI.1080p.BluRay.x264-MeM", []int{1, 2}, "S01-S02"},
		{"Fleabag.S01 S02.COMPLETE.SERIES.1080p.Bluray.x265-HiQVE", []int{1, 2}, "S01-S02"},
		{"Fleabag (2016) Season 1 2 S01 S02 (1080p BluRay x265 HEVC 10bit AAC 2.0 RZeroX) [QxR]", []int{1, 2}, "S01-S02"},
		{"Fleabag(2016-19)S01-S02.1080p.AMZN.WEB-DL.HEVC-DD+5.1-KIN", []int{1, 2}, "S01-S02"},
		{"Fleabag (2016) S01-2 S01-S02 (1080p BluRay x265 HEVC 10bit", []int{1, 2}, "S01-S02"},
		{"Fleabag.S01-S02(2016-19)1080p.AMZN.WEB-DL.HEVC-DD+5.1-KIN", []int{1, 2}, "S01-S02"},
		{"Show.S01-S04.1080p.WEB-DL.x264-GRP", []int{1, 2, 3, 4}, "S01-S04"},
		{"Show.S01.S03.1080p.WEB-DL.x264-GRP", []int{1, 3}, "S01, S03"},
		{"Show.Seasons.1-3.1080p.WEB-DL.x264-GRP", []int{1, 2, 3}, "S01-S03"},
		{"Show.S01-3.1080p.WEB-DL.x264-GRP", []int{1, 2, 3}, "S01-S03"},
	}
	for _, tc := range multi {
		got := Parse(tc.name)
		if !got.MultiSeason() || !reflect.DeepEqual(got.Seasons, tc.seasons) || got.Season != tc.seasons[0] || got.SeasonsLabel() != tc.label || !got.TV {
			t.Errorf("%s: seasons %v (season %d, multi %v), label %q; want %v, %q", tc.name, got.Seasons, got.Season, got.MultiSeason(), got.SeasonsLabel(), tc.seasons, tc.label)
		}
		if got.Covers(got.Season, 0) || got.Covers(got.Season, 1) {
			t.Errorf("%s: a pack of several seasons covers nothing", tc.name)
		}
	}

	if got := Parse("Show.COMPLETE.SERIES.1080p.WEB-DL.x264-GRP"); !got.MultiSeason() || !got.CompleteSeries || got.SeasonsLabel() != "serie completa" {
		t.Errorf("complete series: %+v", got)
	}

	// Not several seasons.
	single := []struct {
		name     string
		season   int
		episodes []int
	}{
		{"Fleabag.S01.ITA.1080p.BluRay.x264-GRP", 1, nil},
		{"Fleabag.S01.COMPLETE.SERIES.1080p.BluRay.x264-GRP", 1, nil}, // a season tag decides
		{"Chernobyl.S01E01-E06.ITA.1080p.WEB-DL.x264-GRP", 1, []int{1, 2, 3, 4, 5, 6}},
		{"Chernobyl.S01E01E02.ITA.1080p.WEB-DL.x264-GRP", 1, []int{1, 2}},
		{"Show.S01.E05.1080p.WEB-DL.x264-GRP", 1, []int{5}},
		{"Show.S01 E05.1080p.WEB-DL.x264-GRP", 1, []int{5}},
		{"Show.S02.2160p.WEB-DL.x265-GRP", 2, nil},
		{"Show.S01.1080p.5.1.AAC-GRP", 1, nil},
		{"Show.S01.2016.1080p.WEB-DL.x264-GRP", 1, nil},
		{"Show.S03.02.1080p.WEB-DL.x264-GRP", 3, nil}, // 02 is not the season after 03
	}
	for _, tc := range single {
		got := Parse(tc.name)
		if got.MultiSeason() || got.Seasons != nil || got.Season != tc.season || !reflect.DeepEqual(got.Episodes, tc.episodes) {
			t.Errorf("%s: season %d episodes %v seasons %v multi %v; want season %d episodes %v", tc.name, got.Season, got.Episodes, got.Seasons, got.MultiSeason(), tc.season, tc.episodes)
		}
	}
	if got := Parse("Fleabag.Season.1.1080p.BluRay.x264-GRP"); got.MultiSeason() {
		t.Errorf("one season written in words: %+v", got)
	}
}

// A range of episodes whose dash is the last of the name: the rest after it
// is the end of the range, not a group. Before,
// "S04E1-4.ITA.1080p" read E01 with the group "4.ITA.1080p" (which took
// ITA and 1080p away too), and "S05E01-04" read E01: the end of a range had
// to be E04.
func TestEpisodeRangeEndingTheName(t *testing.T) {
	tests := []struct {
		name     string
		season   int
		episodes []int
		group    string
		quality  Quality
		audio    []string
	}{
		{"Sex.and.the.City.S04E1-4.ITA.1080p", 4, []int{1, 2, 3, 4}, "", Quality{1080, SourceUnknown}, []string{"it"}},
		{"Show.S04E01-04.ITA", 4, []int{1, 2, 3, 4}, "", Quality{}, []string{"it"}},
		{"Show.S04E01-E04.ITA", 4, []int{1, 2, 3, 4}, "", Quality{}, []string{"it"}},
		{"Show.s04e1-4", 4, []int{1, 2, 3, 4}, "", Quality{}, nil},
		{"Sex and the city s4e1-4", 4, []int{1, 2, 3, 4}, "", Quality{}, nil},
		{"Sex And The City S05E01-04 [SATrip   DivX   Ita Mp3] TNT Village", 5, []int{1, 2, 3, 4}, "", Quality{0, SourceHDTV}, []string{"it"}},
		// Unchanged: these read right before.
		{"Show.S04E01E02E03E04.ITA", 4, []int{1, 2, 3, 4}, "", Quality{}, []string{"it"}},
		{"Show.S04E01-E04.ITA.1080p.WEB-DL-GRP", 4, []int{1, 2, 3, 4}, "GRP", Quality{1080, SourceWEBDL}, []string{"it"}},
		{"Chernobyl.S01E01-E05.ITA.1080p.WEB-DL.H264-GRP", 1, []int{1, 2, 3, 4, 5}, "GRP", Quality{1080, SourceWEBDL}, []string{"it"}},
		// A group right after an episode is still a group.
		{"Show.S01E05-GRP", 1, []int{5}, "GRP", Quality{}, nil},
		{"Show.S01E05.ITA.1080p-2HD", 1, []int{5}, "2HD", Quality{1080, SourceUnknown}, []string{"it"}},
		// A bare number after a space is no end of a range.
		{"Show.S01E05 06.ITA", 1, []int{5}, "", Quality{}, []string{"it"}},
	}
	for _, tc := range tests {
		got := Parse(tc.name)
		if got.Season != tc.season || !reflect.DeepEqual(got.Episodes, tc.episodes) || got.Group != tc.group ||
			got.Quality != tc.quality || !reflect.DeepEqual(got.Audio, tc.audio) {
			t.Errorf("%s:\n got season %d episodes %v group %q quality %s audio %v\nwant season %d episodes %v group %q quality %s audio %v",
				tc.name, got.Season, got.Episodes, got.Group, got.Quality, got.Audio, tc.season, tc.episodes, tc.group, tc.quality, tc.audio)
		}
	}
	// Two seasons stay two seasons: a bare number after a season is no episode.
	if got := Parse("Fleabag.S01 02.ITA.MULTI.1080p.BluRay.x264-MeM"); !reflect.DeepEqual(got.Seasons, []int{1, 2}) || got.Episodes != nil {
		t.Errorf("Fleabag.S01 02: seasons %v episodes %v", got.Seasons, got.Episodes)
	}
}

// A single season written in words is a whole season (D47); with an episode
// after it, it is that episode.
func TestSeasonInWords(t *testing.T) {
	tests := []struct {
		name     string
		title    string
		season   int
		episodes []int
	}{
		{"Agatha All Along Season 01 ITA ENG 1080p WEB-DL x265-GRP", "Agatha All Along", 1, nil},
		{"Agatha.All.Along.Stagione.1.ITA.1080p.WEB-DL.x264-GRP", "Agatha All Along", 1, nil},
		{"Agatha All Along Stagione 12 ITA 1080p", "Agatha All Along", 12, nil},
		{"Show Season 2 Episode 5 1080p WEB-DL", "Show", 2, []int{5}},
		{"Show Stagione 2 E05 1080p WEB-DL", "Show", 2, []int{5}},
	}
	for _, tt := range tests {
		got := Parse(tt.name)
		if !got.TV || got.Title != tt.title || got.Season != tt.season || !reflect.DeepEqual(got.Episodes, tt.episodes) || got.MultiSeason() {
			t.Errorf("%s: tv %v title %q season %d seasons %v episodes %v, want %q season %d episodes %v",
				tt.name, got.TV, got.Title, got.Season, got.Seasons, got.Episodes, tt.title, tt.season, tt.episodes)
		}
	}
}

// SpecialEpisodes reads S00 only when the name says it: the other names that
// Parse gives Season 0 for lack of a season are not specials.
func TestSpecialEpisodes(t *testing.T) {
	for _, tt := range []struct {
		name string
		want []int
	}{
		{"Show.S00E05.ITA.1080p.WEB-DL.x264-GRP", []int{5}},
		{"Show.S00E01E02.ITA.1080p.WEB-DL.x264-GRP", []int{1, 2}},
		{"Show.S00E04-E06.ITA.1080p-GRP", []int{4, 5, 6}},
		{"Show.S00.E05.ITA.1080p-GRP", []int{5}},
		{"Show.S00E05.mkv", []int{5}},
		{"Show.S01E05.ITA.1080p-GRP", nil},
		{"Show.S00.ITA.1080p-GRP", nil},
		{"Show.Speciali.ITA.1080p-GRP", nil},
		{"Show.E05.ITA.1080p.WEB-DL.x264-GRP", nil},
		{"Show Ep 01 ITA 720p WEBRip", nil},
		{"Il nome della rosa - 05 - 1080p ITA", nil},
		{"Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", nil},
		{"", nil},
	} {
		if got := SpecialEpisodes(tt.name); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("SpecialEpisodes(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// The dash of WEB-DL is not the dash of a group, and the language after an
// audio format is the language of that track: the Italian audio
// of four real names of «Mare fuori» was lost, one to the first, one to the
// second.
func TestSourceDashAndAudioFormatBeforeSubs(t *testing.T) {
	tests := []struct {
		name      string
		season    int
		episodes  int // how many
		group     string
		audio     []string
		subtitles []string
	}{
		// The tail after the dash of WEB-DL was taken for the group and its tags were lost.
		{"Mare.Fuori.S06E01-06.1080p.WEB-DL.ITA.AAC2.0.H.264.G66", 6, 6, "", []string{"it"}, nil},
		{"Mare.Fuori.S06E07-12.1080p.WEB-DL.ITA.AAC2.0.H.264.G66", 6, 6, "", []string{"it"}, nil},
		// ITA right before SUBS was read as the language of the subtitles.
		{"Mare.Fuori.S01E01-12.DLMux.1080p.E AC3 AC3.ITA.SUBS", 1, 12, "", []string{"it"}, nil},
		{"Mare.Fuori.S02E01-12.DLMux.1080p.E AC3 AC3.ITA.SUBS", 2, 12, "", []string{"it"}, nil},
		// Unchanged: the language of the subtitles after the audio's, and a real group after WEB-DL.
		{"Show.S01E01.ENG.ITA.SUB.1080p.WEB-DL.x264-GRP", 1, 1, "GRP", []string{"en"}, []string{"it"}},
		{"Film.2020.ENG.AC3.ITA.SUB.1080p.WEB-DL.x264-GRP", 0, 0, "GRP", []string{"en"}, []string{"it"}},
		{"Show.S01E01.1080p.WEB-DL.ITA.x264-GRP", 1, 1, "GRP", []string{"it"}, nil},
	}
	for _, tc := range tests {
		got := Parse(tc.name)
		if got.Season != tc.season || len(got.Episodes) != tc.episodes || got.Group != tc.group ||
			!reflect.DeepEqual(got.Audio, tc.audio) || !reflect.DeepEqual(got.Subtitles, tc.subtitles) {
			t.Errorf("%s:\n got season %d episodes %d group %q audio %v subtitles %v\nwant season %d episodes %d group %q audio %v subtitles %v",
				tc.name, got.Season, len(got.Episodes), got.Group, got.Audio, got.Subtitles, tc.season, tc.episodes, tc.group, tc.audio, tc.subtitles)
		}
	}
}

// A pack of several seasons numbered across them (message 387):
// "S01-04e001-100" is seasons 1 to 4 with the episodes 1 to 100, never a
// pack of season 1. Before, the glued "04e001" stopped the run of seasons
// and the name read as season 1 alone.
func TestMultiSeasonAbsolute(t *testing.T) {
	seasons := []int{1, 2, 3, 4}
	tests := []struct {
		name     string
		absolute []int // first and last
	}{
		{"DuckTales - Avventure di paperi S01-04e001-100 [H264 - Ita Aac] completa", []int{1, 100}},
		// As an indexer wrote it: the dashes turned to spaces.
		{"DuckTales   Avventure di paperi S01 04e001 100 [H264   Ita Aac] completa", []int{1, 100}},
		{"DuckTales S01-04 e001-100 ITA", []int{1, 100}},
		{"DuckTales S01-S04 E001-E100 ITA", []int{1, 100}},
		{"DuckTales.S01-04E001-E100.ITA", []int{1, 100}},
		{"DuckTales.S01-S04E001-100.ITA", []int{1, 100}},
		{"DuckTales S01-S04 ITA", nil},
		{"DuckTales S01-04 ITA", nil},
	}
	for _, tc := range tests {
		got := Parse(tc.name)
		if !got.TV || !got.MultiSeason() || !reflect.DeepEqual(got.Seasons, seasons) || got.Episodes != nil {
			t.Errorf("%s: tv %v multi %v seasons %v episodes %v; want seasons %v", tc.name, got.TV, got.MultiSeason(), got.Seasons, got.Episodes, seasons)
		}
		var ends []int
		if len(got.Absolute) > 0 {
			ends = []int{got.Absolute[0], got.Absolute[len(got.Absolute)-1]}
			if len(got.Absolute) != ends[1]-ends[0]+1 {
				t.Errorf("%s: absolute %v not a range", tc.name, got.Absolute)
			}
		}
		if !reflect.DeepEqual(ends, tc.absolute) {
			t.Errorf("%s: absolute from %v, want %v", tc.name, ends, tc.absolute)
		}
		if got.Covers(1, 0) || got.Covers(1, 1) {
			t.Errorf("%s: covers season 1, want nothing (several seasons)", tc.name)
		}
		if got.SeasonsLabel() != "S01-S04" {
			t.Errorf("%s: label %q", tc.name, got.SeasonsLabel())
		}
	}
	if got := Parse("DuckTales - Avventure di paperi S01-04e001-100 [H264 - Ita Aac] completa"); got.Title != "DuckTales Avventure di paperi" || !got.HasAudio("it") {
		t.Errorf("title %q audio %v", got.Title, got.Audio)
	}
	// Unchanged: one season with a range, two seasons in a row.
	if got := Parse("Show.S01E001-100.ITA"); got.MultiSeason() || got.Season != 1 || len(got.Episodes) != 100 || got.Absolute != nil {
		t.Errorf("S01E001-100: %+v", got)
	}
	if got := Parse("Show.S01-S02.ITA.1080p-GRP"); got.Absolute != nil || !reflect.DeepEqual(got.Seasons, []int{1, 2}) {
		t.Errorf("S01-S02: seasons %v absolute %v", got.Seasons, got.Absolute)
	}
}

// The files of a pack numbered across the seasons: the number
// and the title; names of another kind give nothing.
func TestAbsoluteNumber(t *testing.T) {
	tests := []struct {
		name  string
		n     int
		title string
	}{
		{"DuckTales 001 - Il tesoro del sole d'oro - Non abbandonate la nave.mp4", 1, "Il tesoro del sole d'oro - Non abbandonate la nave"},
		{"DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4", 51, "Lo specchio magico & I Bassotti in fuorigioco"},
		{"DuckTales 099 - Il tocco magico - Prima parte", 99, "Il tocco magico - Prima parte"},
		{"Show.Name.12.-.Title.mkv", 12, "Title"},
		{"DuckTales 013 - Il mistero del fantasma.mp4", 13, "Il mistero del fantasma"},
		{"Show - 05 - Title.mkv", 5, "Title"},
	}
	for _, tc := range tests {
		n, title, ok := AbsoluteNumber(tc.name)
		if !ok || n != tc.n || title != tc.title {
			t.Errorf("%s: %d %q %v, want %d %q", tc.name, n, title, ok, tc.n, tc.title)
		}
	}
	for _, name := range []string{
		"Titolo 1080p - GRP.mkv",
		"Serie 2019 - Titolo.mkv",
		"Show S01E05 - Title.mkv",
		"Show 1x05 - Title.mkv",
		"Show 000 - Title.mkv",
		"Il nome della rosa.mkv",
		"Ducktales S03e01 - Sfida tra Giovani Marmotte!.mkv",
	} {
		if n, title, ok := AbsoluteNumber(name); ok {
			t.Errorf("%s: read %d %q, want nothing", name, n, title)
		}
	}
}

// The files with the number first and no show (message 552, 4).
func TestLeadingNumber(t *testing.T) {
	for _, c := range []struct {
		name  string
		n     int // 0: not read
		title string
	}{
		{"01 - Il pilota.mkv", 1, "Il pilota"},
		{"01. Il pilota.mkv", 1, "Il pilota"},
		{"101 - Il pilota.avi", 101, "Il pilota"},
		{"03 - 24 ore.mkv", 3, "24 ore"},
		{"07 - 7.mkv", 7, "7"},
		{"05 - Stanza 12 - Seconda parte.mkv", 5, "Stanza 12 - Seconda parte"},
		{"01.mkv", 1, ""},
		{"00 - Titolo.mkv", 0, ""},
		{"24 ore.mkv", 0, ""},
		{"1992 - Titolo.mkv", 0, ""},
		{"720p - Titolo.mkv", 0, ""},
		{"01 - S01E05 - Titolo.mkv", 0, ""},
		{"01 - 1x05.mkv", 0, ""},
		{"Stanza 101.mkv", 0, ""},
	} {
		n, title, ok := LeadingNumber(c.name)
		if ok != (c.n > 0) || ok && (n != c.n || title != c.title) {
			t.Errorf("%s: %d %q %v, want %d %q", c.name, n, title, ok, c.n, c.title)
		}
	}
}

// Every tag of the language table is read as audio after the title; a
// two-letter code only next to a signal (G2-L, message 394 §3).
func TestLanguageTable(t *testing.T) {
	for tag, lang := range languages {
		name := "Big.Fat.Liar.2002." + tag + ".1080p.WEB-DL.x264-GRP"
		if got := Parse(name); !reflect.DeepEqual(got.Audio, []string{lang}) || got.Title != "Big Fat Liar" {
			t.Errorf("%s: title %q, audio %v, want %q", name, got.Title, got.Audio, lang)
		}
	}
	for tag, lang := range shortLanguages {
		for _, name := range []string{
			"Big.Fat.Liar.2002.1080p.WEB-DL.AC3." + tag + "-GRP",
			"Big.Fat.Liar.2002.MULTi." + tag + ".1080p.WEB-DL-GRP",
			"Big.Fat.Liar.2002.1080p.DDP5.1." + tag + ".WEB-DL-GRP",
			"Big.Fat.Liar.2002.1080p." + tag + ".DUB.WEB-DL-GRP",
		} {
			if got := Parse(name); !reflect.DeepEqual(got.Audio, []string{lang}) {
				t.Errorf("%s: audio %v, want %q", name, got.Audio, lang)
			}
		}
		name := "Big.Fat.Liar.2002." + tag + ".1080p.WEB-DL.x264-GRP"
		if got := Parse(name); len(got.Audio) != 0 || len(got.Subtitles) != 0 {
			t.Errorf("%s: no signal, but audio %v, subtitles %v", name, got.Audio, got.Subtitles)
		}
		name = "Big.Fat.Liar.2002.1080p.WEB-DL.SUB." + tag + "-GRP"
		if got := Parse(name); len(got.Audio) != 0 || !reflect.DeepEqual(got.Subtitles, []string{lang}) {
			t.Errorf("%s: audio %v, subtitles %v, want subtitles %q", name, got.Audio, got.Subtitles, lang)
		}
	}
}

// The Polish forms: Lektor is Polish audio, Napisy Polish subtitles, and a
// MULTi with a language next to it lists that language.
func TestPolishForms(t *testing.T) {
	tests := []struct {
		name      string
		audio     []string
		subtitles []string
	}{
		{"Milczenie Baranów   The Silence of the Hams (1994) MULTi.2160p x265.AC3 Lektor PL.mkv", []string{"pl"}, nil},
		{"Film.2020.1080p.WEB-DL.Dubbing.PL.x264-GRP", []string{"pl"}, nil},
		{"Film.2020.1080p.WEB-DL.ITA.Napisy.x264-GRP", []string{"it"}, []string{"pl"}},
		{"Film.2020.1080p.WEB-DL.ITA.Napisy.PL.x264-GRP", []string{"it"}, []string{"pl"}},
		{"Film.2020.1080p.WEB-DL.ITA.PL.Napisy.x264-GRP", []string{"it"}, []string{"pl"}},
		{"Film.2020.MULTi.PL.EN.1080p.WEB-DL.x264-GRP", []string{"pl", "en"}, nil},
		{"Film.2020.1080p.WEB-DL.AAC2.0.PL.x264-GRP", []string{"pl"}, nil},
		{"Film.2020.MULTi.1080p.WEB-DL.x264-GRP", nil, nil},
	}
	for _, tt := range tests {
		got := Parse(tt.name)
		if !reflect.DeepEqual(got.Audio, tt.audio) || !reflect.DeepEqual(got.Subtitles, tt.subtitles) {
			t.Errorf("%s: audio %v, subtitles %v, want %v and %v", tt.name, got.Audio, got.Subtitles, tt.audio, tt.subtitles)
		}
	}
}

// TestShortAudio checks that ShortAudio lists only the audio languages first
// read from a two-letter code, never subtitles or a longer tag.
func TestShortAudio(t *testing.T) {
	tests := []struct {
		name  string
		audio []string
		short []string
	}{
		{"Big.Fat.Liar.2002.MULTi.IT.EN.1080p.WEB-DL.x264-GRP", []string{"it", "en"}, []string{"it", "en"}},
		{"Big.Fat.Liar.2002.MULTi.ITA.EN.1080p.WEB-DL.x264-GRP", []string{"it", "en"}, []string{"en"}},
		{"Big.Fat.Liar.2002.ITA.AC3.IT.1080p.WEB-DL.x264-GRP", []string{"it"}, nil},
		{"Big.Fat.Liar.2002.1080p.WEB-DL.AAC2.0.EN.SUB.IT.x264-GRP", []string{"en"}, []string{"en"}},
		{"It.2017.1080p.BluRay.x264-GRP", nil, nil},
		// HE-AAC is an audio format (High-Efficiency AAC), not Hebrew next to AAC.
		{"[Ex-torrenti.example]Sex.and.the.City.S03.MULTi.1080p.WEB-DL.HE-AAC2.0.H264-Ralf", nil, nil},
		{"Big.Fat.Liar.2002.MULTi.1080p.WEB-DL.HE-AAC.H264-GRP", nil, nil},
		{"Big.Fat.Liar.2002.MULTi.HE.EN.1080p.WEB-DL.AAC2.0.H264-GRP", []string{"he", "en"}, []string{"he", "en"}},
	}
	for _, tc := range tests {
		got := Parse(tc.name)
		if !reflect.DeepEqual(got.Audio, tc.audio) || !reflect.DeepEqual(got.ShortAudio, tc.short) {
			t.Errorf("%s: audio %v, short %v; want %v, %v", tc.name, got.Audio, got.ShortAudio, tc.audio, tc.short)
		}
	}
}

// A dash followed by a tag the parser reads opens no group (message 490):
// "ITA-ENG.Bluray.1080p.H.264" took "ENG.Bluray.1080p.H.264" for the group
// and lost quality, codec and the English audio in it. A group after the
// tags is still a group, and so is a group named like any word ("-FILM").
func TestDashBeforeATagIsNoGroup(t *testing.T) {
	tests := []struct {
		name    string
		quality Quality
		codec   Codec
		group   string
		audio   []string
	}{
		{"Robin.Hood.Il.prezzo.del.sangue.2026.ITA-ENG.Bluray.1080p.H.264.mkv", Quality{1080, SourceBluray}, CodecH264, "", []string{"it", "en"}},
		{"Film.2026.iTA-ENG.WEBDL.1080p.x264", Quality{1080, SourceWEBDL}, CodecH264, "", []string{"it", "en"}},
		{"Film.2026.1080p.WEBDL.iTA-ENG.x264", Quality{1080, SourceWEBDL}, CodecH264, "", []string{"it", "en"}},
		{"Film.2026.MULTi-ITA.1080p.WEBDL.x265", Quality{1080, SourceWEBDL}, CodecHEVC, "", []string{"it"}},
		{"Film.2026.ITA-1080p.WEBDL.x265", Quality{1080, SourceWEBDL}, CodecHEVC, "", []string{"it"}},
		{"Film.2026.ITA.WEBDL-x265.AAC", Quality{0, SourceWEBDL}, CodecHEVC, "", []string{"it"}},
		{"Film.2026.WEBDL.1080p.ITA-AC3.x264", Quality{1080, SourceWEBDL}, CodecH264, "", []string{"it"}},
		// Unchanged: a group after the tags, and a group that is a plain word.
		{"Robin.Hood.2026.ITA.ENG.Bluray.1080p.H.264.mkv", Quality{1080, SourceBluray}, CodecH264, "", []string{"it", "en"}},
		{"Robin.Hood.2026.ITA-ENG.Bluray.1080p.H.264-NAHOM", Quality{1080, SourceBluray}, CodecH264, "NAHOM", []string{"it", "en"}},
		{"Film.2026.iTA-ENG.WEBDL.1080p.x265-GRUPPO", Quality{1080, SourceWEBDL}, CodecHEVC, "GRUPPO", []string{"it", "en"}},
		{"Film.2026.ITA.WEBDL.1080p.x264-FILM", Quality{1080, SourceWEBDL}, CodecH264, "FILM", []string{"it"}},
	}
	for _, tc := range tests {
		got := Parse(tc.name)
		if got.Quality != tc.quality || got.Codec != tc.codec || got.Group != tc.group || !reflect.DeepEqual(got.Audio, tc.audio) {
			t.Errorf("%s:\n got quality %v codec %v group %q audio %v\nwant quality %v codec %v group %q audio %v",
				tc.name, got.Quality, got.Codec, got.Group, got.Audio, tc.quality, tc.codec, tc.group, tc.audio)
		}
	}
}

func TestEpisodeTitle(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"Serie S01E05 - Il potere del re.mkv", "Il potere del re"},
		{"Serie.S01E03.Through.Many.Miles.ITA.ENG.1080p.DSNP.WEB-DL.DDP5.1.H.264-GRP.mkv", "Through.Many.Miles"},
		{"S01E03 - Titolo della puntata.mkv", "Titolo della puntata"},
		{"1x03 Titolo della puntata.avi", "Titolo della puntata"},
		{"Ep. 03 - Titolo.mkv", "Titolo"},
		{"Serie Stagione 1 Episodio 5 - Titolo.mkv", "Titolo"},
		{"Serie S01 E05 - Titolo.mkv", "Titolo"},
		{"Serie S01E05-E06 - Le nozze & Il re - 1080p.mkv", "Le nozze & Il re"},
		{"Serie S01E05-06 - Le nozze.mkv", "Le nozze"},
		{"Serie S01E05E06 Le nozze.mkv", "Le nozze"},
		{"S01E03 - 24 ore.mkv", "24 ore"},
		{"Serie S01E05 - Doppio gioco [1080p] [ITA].mkv", "Doppio gioco"},
		{"Serie.S01E05.1080p.WEB-DL.ITA.mkv", ""},
		{"Serie S01E05.mkv", ""},
		{"Serie S01 ITA 1080p", ""},
		{"Un film (2024) ITA 1080p.mkv", ""},
		// A word that is a tag too: what follows it tells which it is.
		{"S01E02 - Chi suona alla porta.mkv", "Chi suona alla porta"},
		{"S01E02.Chi.suona.alla.porta.iTA.1080p.WEB-DL.DDP5.1.H.264-GRP", "Chi.suona.alla.porta"},
		{"Serie.S01E02.Titolo.CHI.SUB.ITA.1080p", "Titolo"},
		{"Serie.S01E02.Titolo.CHI.ENG.1080p.mkv", "Titolo"},
		{"Serie.S01E02.Titolo.CHI.mkv", "Titolo"},
		{"Serie.S01E02.Titolo.FRENCH.AMZN.WEB-DL.DDP5.1.H.264-GRP.mkv", "Titolo"},
		{"Serie.S01E02.Titolo.WEB-DL.DDP5.1.H.264-GRP.mkv", "Titolo"},
		{"Serie.S01E02.Titolo.SPANISH.DDP5.1.H.264-GRP.mkv", "Titolo"},
		{"Serie S01E02 - Titolo [Sub Ita Eng].mkv", "Titolo"},
		{"Serie S01E02 - Titolo SUB IT EN.mkv", "Titolo"},
		{"Serie.S01E02.Le.vie.del.signore.ITA.1080p.mkv", "Le.vie.del.signore"},
		{"Serie S01E02 - Il greco, Dan e la web cam di Ron Rossi - 1080p.mkv", "Il greco, Dan e la web cam di Ron Rossi"},
		{"Serie.S01E02.The.French.Lesson.1080p.mkv", "The.French.Lesson"},
		{"Serie.S01E02.Dimmi.chi.ITA.1080p.mkv", "Dimmi"}, // cannot be told from CHI
	} {
		if got := EpisodeTitle(c.name); got != c.want {
			t.Errorf("EpisodeTitle(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}
