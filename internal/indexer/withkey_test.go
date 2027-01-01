package indexer

import "testing"

// The API key goes back into the links of Prowlarr however its address is
// written in the settings, and into no other (review of message 548, 6).
func TestTheKeyGoesBackIntoTheLinksOfProwlarr(t *testing.T) {
	for _, c := range []struct {
		base, link string
		ours       bool
	}{
		{"http://prowlarr.lan:9696", "http://prowlarr.lan:9696/1/download?link=a", true},
		{"http://Prowlarr.lan:9696", "http://prowlarr.lan:9696/1/download?link=a", true},
		{"http://prowlarr.lan:80", "http://prowlarr.lan/1/download?link=a", true},
		{"http://prowlarr.lan", "http://prowlarr.lan:80/1/download?link=a", true},
		{"https://casa.lan/prowlarr", "https://casa.lan/prowlarr/1/download?link=a", true},
		{"https://casa.lan/prowlarr", "https://casa.lan/prowlarr2/1/download?link=a", false},
		{"https://casa.lan/prowlarr", "http://casa.lan/prowlarr/1/download?link=a", false},
		{"http://prowlarr.lan:9696", "http://prowlarr.lan:9697/1/download?link=a", false},
		{"http://prowlarr.lan:9696", "http://prowlarr.lan.example:9696/1/download?link=a", false},
		{"http://prowlarr.lan:9696", "http://prowlarr.lan:9696@altro.example/1/download?link=a", false},
	} {
		p, err := NewProwlarr(ProwlarrOptions{URL: c.base, APIKey: apiKey})
		if err != nil {
			t.Fatal(err)
		}
		want := c.link
		if c.ours {
			want = c.link[:len(c.link)-len("link=a")] + "apikey=" + apiKey + "&link=a"
		}
		if got := p.withKey(c.link); got != want {
			t.Errorf("%s, link %s = %s, want %s", c.base, c.link, got, want)
		}
	}
}
