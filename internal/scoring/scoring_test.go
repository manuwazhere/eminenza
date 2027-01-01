package scoring

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/release"
)

const repoTestdata = "../../testdata"

func defaultProfileT(t *testing.T) *Profile {
	t.Helper()
	p, err := Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestReleaseNames checks every row of testdata/release_names.tsv: the custom
// format score (Radarr semantics) and, separately, whether MinScore 1 accepts it.
func TestReleaseNames(t *testing.T) {
	p := defaultProfileT(t)
	f, err := os.Open(filepath.Join(repoTestdata, "release_names.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	rows := 0
	sc := bufio.NewScanner(f)
	for line := 1; sc.Scan(); line++ {
		text := sc.Text()
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		cols := strings.Split(text, "\t")
		if len(cols) < 5 {
			t.Fatalf("line %d: want at least 5 tab-separated columns, got %d", line, len(cols))
		}
		label, original, name := cols[0], cols[3], cols[4]
		// The seventh column: the Italian titles on TMDB (it-IT and original,
		// separated by "|"), for the rule on releases with no language tag.
		var italian []string
		if len(cols) >= 7 && cols[6] != "" {
			italian = strings.Split(cols[6], "|")
		}
		switch label {
		case "ita", "non-ita", "edge":
		case "sospeso":
			t.Logf("line %d skipped, waiting for confirmation: %s", line, name)
			continue
		default:
			t.Fatalf("line %d: unknown label %q", line, label)
		}
		wantScore, err := strconv.Atoi(cols[1])
		if err != nil {
			t.Fatalf("line %d: bad score %q", line, cols[1])
		}
		var wantAccepted bool
		switch cols[2] {
		case "sì":
			wantAccepted = true
		case "no":
		default:
			t.Fatalf("line %d: accettata must be sì or no, got %q", line, cols[2])
		}
		rows++

		info := release.Parse(name)
		// "-": the release has language tags, so the original language must not matter.
		originals := []string{original}
		if original == "-" {
			originals = []string{"", "it", "en"}
		}
		for _, orig := range originals {
			res := p.Score(info, orig, italian)
			if res.Score != wantScore {
				t.Errorf("line %d %s (original %q): score %d (formats %v, languages %v, subs %v), want %d",
					line, name, orig, res.Score, res.Formats, res.Languages, info.Subtitles, wantScore)
			}
			d := p.RankTarget([]Candidate{{Name: name}}, Target{Original: orig, Italian: italian})[0]
			if got := d.Score >= p.MinScore; got != wantAccepted {
				t.Errorf("line %d %s (original %q): accepted by MinScore = %v, want %v", line, name, orig, got, wantAccepted)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if rows < 45 {
		t.Errorf("only %d rows read from release_names.tsv", rows)
	}
}

// TestDefaultMatchesExport ensures the built-in custom formats are exactly
// the ones exported from Radarr (testdata/radarr_custom_formats.json, a
// stream of JSON objects), apart from the added scores.
func TestDefaultMatchesExport(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoTestdata, "radarr_custom_formats.json"))
	if err != nil {
		t.Fatal(err)
	}
	var exported []formatFile
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var ff formatFile
		if err := dec.Decode(&ff); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		exported = append(exported, ff)
	}

	var def profileFile
	if err := json.Unmarshal(defaultProfile, &def); err != nil {
		t.Fatal(err)
	}
	if len(def.CustomFormats) != len(exported) {
		t.Fatalf("default has %d formats, export %d", len(def.CustomFormats), len(exported))
	}
	for i, ff := range def.CustomFormats {
		ex := exported[i]
		if ff.Name != ex.Name || len(ff.Specifications) != len(ex.Specifications) {
			t.Fatalf("format %d: default %q, export %q", i, ff.Name, ex.Name)
		}
		for j, s := range ff.Specifications {
			e := ex.Specifications[j]
			if s.Name != e.Name || s.Implementation != e.Implementation || s.Negate != e.Negate || s.Required != e.Required ||
				!jsonEqual(t, s.Fields, e.Fields) {
				t.Errorf("format %q spec %d differs:\n default %+v %s\n export  %+v %s", ff.Name, j, s, s.Fields, e, e.Fields)
			}
		}
	}
	scores := map[string]int{}
	for _, ff := range def.CustomFormats {
		scores[ff.Name] = *ff.Score
	}
	if !reflect.DeepEqual(scores, map[string]int{"ITA": 100, "non-ITA": -10000}) {
		t.Errorf("default scores = %v", scores)
	}
}

func jsonEqual(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(va, vb)
}

// TestSemantics covers the Radarr matching rules on hand-made formats.
func TestSemantics(t *testing.T) {
	const profile = `{
	  "qualities": ["WEBDL-1080p"],
	  "customFormats": [
	    {"name": "it-or-en", "score": 1, "specifications": [
	      {"name": "it", "implementation": "LanguageSpecification", "fields": {"value": 5}},
	      {"name": "en", "implementation": "LanguageSpecification", "fields": {"value": 1}}
	    ]},
	    {"name": "it-and-tag", "score": 10, "specifications": [
	      {"name": "it", "implementation": "LanguageSpecification", "fields": {"value": 5}},
	      {"name": "tag", "implementation": "ReleaseTitleSpecification", "fields": {"value": "\\bTAG\\b"}}
	    ]},
	    {"name": "required-in-group", "score": 100, "specifications": [
	      {"name": "it", "implementation": "LanguageSpecification", "required": true, "fields": {"value": 5}},
	      {"name": "en", "implementation": "LanguageSpecification", "fields": {"value": 1}}
	    ]},
	    {"name": "not-tag", "score": 1000, "specifications": [
	      {"name": "tag", "implementation": "ReleaseTitleSpecification", "negate": true, "fields": {"value": "\\bTAG\\b"}}
	    ]},
	    {"name": "other-than-it", "score": 10000, "specifications": [
	      {"name": "x", "implementation": "LanguageSpecification", "fields": {"value": 5, "exceptLanguage": true}}
	    ]}
	  ]
	}`
	p, err := Parse([]byte(profile), 0)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		want []string
	}{
		// Same type, non-required: OR.
		{"Film.2020.ENG.1080p.WEB-DL-GRP", []string{"it-or-en", "not-tag", "other-than-it"}},
		// Different types: AND; regex is case-insensitive.
		{"Film.2020.ITA.tag.1080p.WEB-DL-GRP", []string{"it-or-en", "it-and-tag", "required-in-group"}},
		// A required spec must match even if another in its group does.
		{"Film.2020.ENG.TAG.1080p.WEB-DL-GRP", []string{"it-or-en", "other-than-it"}},
		// Nothing matches in a group: the format does not apply.
		{"Film.2020.1080p.WEB-DL-GRP", []string{"not-tag"}},
		{"Film.2020.ITA.ENG.1080p.WEB-DL-GRP", []string{"it-or-en", "required-in-group", "not-tag", "other-than-it"}},
	}
	for _, tt := range tests {
		got := p.Score(release.Parse(tt.name), "", nil).Formats
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: formats %v, want %v", tt.name, got, tt.want)
		}
	}
}

// testItalianTitles are the Italian titles of the titles of TestOriginalLanguage:
// each name there is of its own Italian title.
var testItalianTitles = []string{"La dolce vita", "Gomorra", "Il Gattopardo", "Il buono, il brutto, il cattivo"}

// TestUntaggedRuleNeedsTheItalianTitle: the untaggedOriginalLanguage rule
// applies to a release with no language tag only when its name is of the
// Italian title or has MULTi or DUAL, and never with letters of another
// script (deviation 1, message 392). Il silenzio dei prosciutti
// (1994), original language Italian on TMDB: the English and Russian
// releases scored 100 and now score 0, as in Radarr.
func TestUntaggedRuleNeedsTheItalianTitle(t *testing.T) {
	p := defaultProfileT(t)
	hams := []string{"Il silenzio dei prosciutti", "Il silenzio dei prosciutti"}
	tests := []struct {
		name    string
		italian []string
		score   int
		rule    bool
	}{
		// Foreign title, no tag, no MULTi/DUAL: Radarr's 0.
		{"The Silence of the Hams 1994 1080p BluRay x265 RALBG", hams, 0, false},
		{"The Silence Of The Hams (1994) (1080p) [BluRay] [5 1] [YQS MX]", hams, 0, false},
		// Letters of another script: never, even with the Italian title in the name.
		{"Молчание ветчины Il silenzio dei prosciutti 1994 BDRip 1080p", hams, 0, false},
		{"Молчание ветчины (Il silenzio dei prosciutti) 1994 BDRip 1080p", hams, 0, false},
		{"Il silenzio dei prosciutti 1994 MULTi 1080p BluRay x264 ΕΛΛΗΝΙΚΑ", hams, 0, false},
		// The tag decides: the rule is not needed.
		{"Il Silenzio Dei Prosciutti 1994 1080p BDMux x264 ITA ENG AC3 SUB", hams, 100, false},
		// The Italian title, no tag: the rule.
		{"Il.Silenzio.Dei.Prosciutti.1994.1080p.BluRay.x264-GRP", hams, 100, true},
		{"La.Dolce.Vita.1960.1080p.BluRay.x264-GRP", []string{"La dolce vita"}, 100, true},
		{"Il.Buono.Il.Brutto.Il.Cattivo.1966.1080p.BluRay.x264-GRP", []string{"Il buono, il brutto, il cattivo"}, 100, true},
		{"Gomorra.S01E01.1080p.WEB-DL.H264-GRP", []string{"Gomorra"}, 100, true},
		// A foreign title with DUAL or MULTi: it may have the Italian track.
		{"The.Leopard.S01E01.Episode.1.1080p.NF.WEB-DL.DUAL.DDP5.1.H.264-FLUX.mkv", []string{"Il Gattopardo"}, 100, true},
		{"The Silence of the Hams 1994 MULTi 1080p BluRay x264", hams, 100, true},
		// No Italian title known: only MULTi or DUAL.
		{"La.Dolce.Vita.1960.1080p.BluRay.x264-GRP", nil, 0, false},
		{"Gomorra.S02.MULTi.1080p.BluRay.x264-GRP", nil, 100, true},
	}
	for _, tt := range tests {
		r := p.Score(release.Parse(tt.name), "it", tt.italian)
		if r.Score != tt.score || r.UntaggedRule != tt.rule {
			t.Errorf("%s (Italian titles %q) = %+v, want score %d rule %v", tt.name, tt.italian, r, tt.score, tt.rule)
		}
		d := p.RankTarget([]Candidate{{Name: tt.name}}, Target{Original: "it", Italian: tt.italian})[0]
		if d.Score != tt.score {
			t.Errorf("%s: ranked with score %d, want %d", tt.name, d.Score, tt.score)
		}
	}
}

// TestOriginalLanguage covers releases without language tags: they get the
// original language from TMDB, and the untaggedOriginalLanguage rule.
func TestOriginalLanguage(t *testing.T) {
	p := defaultProfileT(t)
	tests := []struct {
		name, original string
		score          int
		formats        []string
		fromOriginal   bool
		rule           bool
	}{
		// No tag, original Italian: the special rule applies ITA.
		{"La.Dolce.Vita.1960.1080p.BluRay.x264-GRP", "it", 100, []string{"ITA"}, true, true},
		{"Gomorra.S01E01.1080p.WEB-DL.H264-GRP", "it", 100, []string{"ITA"}, true, true},
		{"Gomorra.S02.MULTi.1080p.BluRay.x264-GRP", "it", 100, []string{"ITA"}, true, true},
		{"The.Leopard.S01E01.Episode.1.1080p.NF.WEB-DL.DUAL.DDP5.1.H.264-FLUX.mkv", "it", 100, []string{"ITA"}, true, true},
		// No tag, original English: English, so non-ITA.
		{"The.Matrix.1999.1080p.BluRay.x264-GRP", "en", -10000, []string{"non-ITA"}, true, false},
		// "Italian" in the title: the regex only sees the tags after the title.
		{"The.Italian.Job.2003.1080p.BluRay.x264-GRP", "en", -10000, []string{"non-ITA"}, true, false},
		{"The.Italian.Job.2003.ITA.1080p.BluRay.x264-GRP", "en", 100, []string{"ITA"}, false, false},
		// No title end found: the regex sees the whole name.
		{"Italian Stories", "", 0, nil, false, false},
		// Original unknown: no language at all.
		{"La.Dolce.Vita.1960.1080p.BluRay.x264-GRP", "", -10000, []string{"non-ITA"}, false, false},
		// An explicit tag wins over the original language.
		{"Il.Buono.Il.Brutto.Il.Cattivo.1966.ENG.1080p.BluRay.x264-GRP", "it", -10000, []string{"non-ITA"}, false, false},
		{"The.Matrix.1999.iTA.1080p.BluRay.x264-GRP", "en", 100, []string{"ITA"}, false, false},
		// Subtitle tags are language tags: no fallback, and the regex sees ITA.
		{"Gomorra.S01E01.SUB.ITA.1080p.WEB-DL.H264-GRP", "it", 0, nil, false, false},
	}
	for _, tt := range tests {
		r := p.Score(release.Parse(tt.name), tt.original, testItalianTitles)
		if r.Score != tt.score || !slices.Equal(r.Formats, tt.formats) || r.FromOriginal != tt.fromOriginal || r.UntaggedRule != tt.rule {
			t.Errorf("%s (original %q) = %+v, want score %d formats %v fromOriginal %v rule %v",
				tt.name, tt.original, r, tt.score, tt.formats, tt.fromOriginal, tt.rule)
		}
	}

	// Without the rule in the profile, Radarr semantics: Italian but no tag
	// matching the regex, so neither format applies.
	var pf profileFile
	if err := json.Unmarshal(defaultProfile, &pf); err != nil {
		t.Fatal(err)
	}
	pf.UntaggedOriginal = nil
	data, _ := json.Marshal(pf)
	radarr, err := Parse(data, 1)
	if err != nil {
		t.Fatal(err)
	}
	if r := radarr.Score(release.Parse("La.Dolce.Vita.1960.1080p.BluRay.x264-GRP"), "it", testItalianTitles); r.Score != 0 || r.UntaggedRule {
		t.Errorf("without the rule: %+v, want score 0", r)
	}
}

func TestParseErrors(t *testing.T) {
	format := func(spec string) string {
		return `{"qualities": ["WEBDL-1080p"], "customFormats": [{"name": "f", "score": 1, "specifications": [` + spec + `]}]}`
	}
	tests := []struct {
		name, json, want string
	}{
		{"no qualities", `{"customFormats": []}`, "no qualities"},
		{"unknown quality", `{"qualities": ["WEB-1080p"]}`, `unknown quality "WEB-1080p"`},
		{"duplicate quality", `{"qualities": ["WEBDL-1080p", "WEBDL-1080p"]}`, "listed twice"},
		{"missing score", `{"qualities": ["WEBDL-1080p"], "customFormats": [{"name": "f", "specifications": []}]}`, "missing score"},
		{"no specs", format(""), "no specifications"},
		{"implementation", format(`{"name": "s", "implementation": "SizeSpecification", "fields": {}}`), `unsupported implementation "SizeSpecification"`},
		{"language id", format(`{"name": "s", "implementation": "LanguageSpecification", "fields": {"value": 999}}`), "unsupported language id 999"},
		{"language fields", format(`{"name": "s", "implementation": "LanguageSpecification", "fields": [{"name": "value", "value": 5}]}`), "fields must be"},
		{"regex", format(`{"name": "s", "implementation": "ReleaseTitleSpecification", "fields": {"value": "(?<!SUB)ITA"}}`), "invalid regex"},
		{"rule language", `{"qualities": ["WEBDL-1080p"], "untaggedOriginalLanguage": {"language": "xx", "format": "f"}}`, `unsupported language "xx"`},
		{"rule format", `{"qualities": ["WEBDL-1080p"], "untaggedOriginalLanguage": {"language": "it", "format": "ITA"}}`, `unknown custom format "ITA"`},
		{"duplicate format", `{"qualities": ["WEBDL-1080p"], "customFormats": [
			{"name": "f", "score": 1, "specifications": [{"name": "s", "implementation": "ReleaseTitleSpecification", "fields": {"value": "x"}}]},
			{"name": "f", "score": 1, "specifications": [{"name": "s", "implementation": "ReleaseTitleSpecification", "fields": {"value": "y"}}]}]}`, "defined twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.json), 1)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestLoadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, []byte(`{"qualities": ["WEBRip-720p"], "customFormats": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	if p.MinScore != 5 || len(p.qualities) != 1 || len(p.formats) != 0 {
		t.Errorf("profile = %+v", p)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.json"), 1); err == nil {
		t.Error("missing file: no error")
	}
}
