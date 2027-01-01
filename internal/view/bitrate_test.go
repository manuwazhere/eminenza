package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/scoring"
)

func scoringProfile(t *testing.T, sizes string) *scoring.Profile {
	t.Helper()
	file := ""
	if sizes != "" {
		b, err := os.ReadFile("../scoring/default_profile.json")
		if err != nil {
			t.Fatal(err)
		}
		out := strings.Replace(string(b), `"sizeLimits": {`, `"sizeLimits": `+sizes+`, "before": {`, 1)
		if out == string(b) {
			t.Fatal("no sizeLimits in the profile")
		}
		file = filepath.Join(t.TempDir(), "p.json")
		if err := os.WriteFile(file, []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := scoring.Load(file, 1)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func bitrateField(t *testing.T, in SettingsInput) SettingField {
	t.Helper()
	for _, s := range SettingsForm(in) {
		for _, f := range s.Fields {
			if f.Key == "MAX_BITRATE" {
				if s.Title != "Libreria" || !f.Live {
					t.Errorf("in %s, live %v", s.Title, f.Live)
				}
				return f
			}
		}
	}
	t.Fatal("no field")
	return SettingField{}
}

func cells(b *BitrateTable) string {
	var out []string
	for _, r := range b.Rows {
		l := r.Resolution
		for _, c := range r.Cells {
			l += " " + c.Mbit + "/" + c.GiB
		}
		out = append(out, l)
	}
	return strings.Join(out, "; ")
}

// The table is that of the picture of message 644 with 12, the one of the profile
// with nothing, and empty with 0; the default is the one of the profile in use.
func TestBitrateField(t *testing.T) {
	const plain = "720p 6,0/5,0 GiB 3,9/3,3 GiB; 1080p 12,0/10,1 GiB 7,8/6,5 GiB; 2160p 37,5/31,4 GiB 24,4/20,4 GiB"
	const none = "720p —/— —/—; 1080p —/— —/—; 2160p —/— —/—"
	p, noBase := scoringProfile(t, ""), scoringProfile(t, `{"gbPerHour":{"1080":0},"animationFactor":0.7}`)
	for _, c := range []struct {
		name           string
		p              *scoring.Profile
		db, shown      map[string]string
		value, def     string
		table, animate string
	}{
		{"nothing", p, nil, nil, "12", "12", plain, "Per l'animazione, la metà."},
		{"24", p, map[string]string{"MAX_BITRATE": "24"}, nil, "24", "12",
			"720p 12,0/10,1 GiB 7,8/6,5 GiB; 1080p 24,0/20,1 GiB 15,6/13,1 GiB; 2160p 75,0/62,9 GiB 48,8/40,9 GiB", "Per l'animazione, la metà."},
		{"0", p, map[string]string{"MAX_BITRATE": "0"}, nil, "0", "12", none, "Per l'animazione, la metà."},
		{"typed and refused", p, nil, map[string]string{"MAX_BITRATE": "boh"}, "boh", "12", plain, "Per l'animazione, la metà."},
		{"no limit for 1080p", noBase, nil, nil, "", "nessun limite",
			"720p 9,5/8,0 GiB 6,2/5,2 GiB; 1080p —/— —/—; 2160p 59,7/50,0 GiB 38,8/32,5 GiB", "Per l'animazione, il limite × 0,7."},
		{"no limit for 1080p, 12", noBase, map[string]string{"MAX_BITRATE": "12"}, nil, "12", "nessun limite",
			"720p 9,5/8,0 GiB 6,2/5,2 GiB; 1080p 12,0/10,1 GiB 7,8/6,5 GiB; 2160p 59,7/50,0 GiB 38,8/32,5 GiB", "Per l'animazione, il limite × 0,7."},
	} {
		f := bitrateField(t, SettingsInput{Profile: c.p, DB: c.db, Shown: c.shown})
		if f.Value != c.value || f.Default != c.def || cells(f.Bitrate) != c.table || f.Bitrate.Animation != c.animate ||
			f.Bitrate.NoLimit != strings.Contains(c.table, "—") {
			t.Errorf("%s: value %q, default %q, animation %q\n %s", c.name, f.Value, f.Default, f.Bitrate.Animation, cells(f.Bitrate))
		}
		if c.db != nil && (f.Reset != "Usa il predefinito ("+c.def+")" || c.def == "12" && f.Back != "12" || c.def != "12" && f.Back != "") {
			t.Errorf("%s: reset %q, back %q", c.name, f.Reset, f.Back)
		}
	}
	if f := bitrateField(t, SettingsInput{}); f.Bitrate != nil || f.Default != "i limiti del profilo" {
		t.Errorf("no profile: %+v", f)
	}
	three := bitrateField(t, SettingsInput{Profile: scoringProfile(t, `{"codecFactor":{"av1":0.5}}`)}).Bitrate
	if strings.Join(three.Codecs, ",") != "H.264,H.265,AV1" || len(three.Rows[0].Cells) != 3 {
		t.Errorf("AV1 apart: %+v", three)
	}
}

// The number shown for the limits of the profile is those limits: sent back as
// it is, or the field emptied, no rounded value is written.
func TestBitrateSent(t *testing.T) {
	p := scoringProfile(t, "")
	env15, err := config.Config{}.WithSettings(map[string]string{"MAX_BITRATE": "15"})
	if err != nil {
		t.Fatal(err)
	}
	const key = "MAX_BITRATE"
	for _, c := range []struct {
		name  string
		env   config.Config
		db    map[string]string
		sent  string
		set   string // "-" for nothing written
		unset bool
	}{
		{"as shown", config.Config{}, nil, "12", "-", false}, {"with a space", config.Config{}, nil, "12 ", "-", false}, {"empty", config.Config{}, nil, "", "-", false},
		{"12,5", config.Config{}, nil, "12,5", "12.5", false}, {"0", config.Config{}, nil, "0", "0", false},
		{"the same", config.Config{}, map[string]string{key: "12.5"}, "12,5", "-", false},
		{"back to the default", config.Config{}, map[string]string{key: "24"}, "12", "-", true}, {"emptied", config.Config{}, map[string]string{key: "12"}, " ", "-", true},
		{"0 to 5", config.Config{}, map[string]string{key: "0"}, "5", "5", false},
		{"the environment as it is", env15, nil, "15", "-", false}, {"the profile over the environment", env15, nil, "12", "", false},
	} {
		ch := CheckSettingsForm(c.env, p, c.db, map[string]string{key: c.sent}, nil)
		got, ok := ch.Set[key]
		if !ok {
			got = "-"
		}
		if len(ch.Errors) > 0 || got != c.set || (len(ch.Unset) == 1) != c.unset {
			t.Errorf("%s: %+v", c.name, ch)
		}
	}
	if ch := CheckSettingsForm(config.Config{}, p, nil, map[string]string{key: "0,5"}, nil); ch.Errors[key] != "0 (nessun limite) oppure un numero di Mbit/s da 1 a 200, con la virgola o il punto." {
		t.Errorf("0,5: %+v", ch)
	}
}
