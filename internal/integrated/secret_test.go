package integrated

import (
	"reflect"
	"testing"

	"github.com/manuwazhere/eminenza/internal/cardigann"
)

// The keys and cookies of type text are secrets as the passwords (message
// 473): an empty value keeps the saved one, a new one replaces it; the other
// texts are written as they come, empty too.
func TestMergeSettingsKeepsAnEmptySecret(t *testing.T) {
	def, err := cardigann.Parse([]byte("id: k\nname: K\ntype: private\nlinks: [https://k.example/]\nsettings:\n" +
		"  - {name: apikey, type: text, label: APIKey}\n  - {name: cookie, type: text, label: Cookie}\n" +
		"  - {name: password, type: password, label: Password}\n  - {name: username, type: text, label: Username}\n" +
		"  - {name: uploader, type: text, label: Uploader}\n  - {name: info_key, type: info, label: About, default: x}\n" +
		"search:\n  paths: [{path: x}]\n  rows: {selector: li}\n  fields: {title: {selector: a}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		want bool
	}{{"apikey", true}, {"cookie", true}, {"password", true}, {"username", false}, {"uploader", false}, {"info_key", false}} {
		i := 0
		for i < len(def.Settings) && def.Settings[i].Name != c.name {
			i++
		}
		if got := Secret(def.Settings[i]); got != c.want {
			t.Errorf("Secret(%s) = %v, want %v", c.name, got, c.want)
		}
	}
	old := map[string]string{"apikey": "k1", "cookie": "c1", "password": "p1", "username": "u1", "uploader": "x1"}
	got, err := MergeSettings(def, old, map[string]string{"apikey": "", "cookie": "", "password": "", "username": "", "uploader": "x2"})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"apikey": "k1", "cookie": "c1", "password": "p1", "username": "", "uploader": "x2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("empty secrets: %v, want %v", got, want)
	}
	got, err = MergeSettings(def, old, map[string]string{"apikey": "k2", "cookie": "c2"})
	if err != nil {
		t.Fatal(err)
	}
	if got["apikey"] != "k2" || got["cookie"] != "c2" {
		t.Errorf("new secrets: %v", got)
	}
}

// Every name of indexer.SecretNames, of type text and in any case, is a secret
// (messages 473 and 475); the texts with other names are not.
func TestSecretNames(t *testing.T) {
	for _, c := range []struct {
		name string
		want bool
	}{
		{"apikey", true}, {"passkey", true}, {"rsskey", true}, {"cookie", true}, {"token", true},
		{"pin", true}, {"staffpass", true}, {"passan", true}, {"alt2fatoken", true}, {"csrf_token", true},
		{"2facode", true}, {"2fa_code", true}, {"PIN", true}, {"2FA_Code", true},
		{"username", false}, {"email", false}, {"uploader", false}, {"pins", false}, {"sort", false},
	} {
		if got := Secret(cardigann.Setting{Name: c.name, Type: "text"}); got != c.want {
			t.Errorf("Secret(text %s) = %v, want %v", c.name, got, c.want)
		}
	}
	if Secret(cardigann.Setting{Name: "pin", Type: "checkbox"}) {
		t.Error("a checkbox named pin is a secret")
	}
}
