package download

import "testing"

// named is a downloader that says what it is, as the two real ones do.
type named struct{ label, kind, elsewhere string }

func (n named) Label() string     { return n.label }
func (n named) Kind() string      { return n.kind }
func (n named) Elsewhere() string { return n.elsewhere }

// The texts for the user name the downloader as it is, with the article
// and the preposition right in Italian, and a generic name for one that
// does not say it.
func TestTheDownloaderNamedInASentence(t *testing.T) {
	qbt := named{"qBittorrent", "qbittorrent", "in un'altra categoria di qBittorrent"}
	engine := named{"il motore integrato", "embedded", "fra i torrent aggiunti a mano del motore integrato"}
	for _, c := range []struct {
		name                                   string
		d                                      any
		label, labelCap, from, kind, elsewhere string
	}{
		{"qBittorrent", qbt, "qBittorrent", "qBittorrent", "da qBittorrent", "qbittorrent", "in un'altra categoria di qBittorrent"},
		{"engine", engine, "il motore integrato", "Il motore integrato", "dal motore integrato", "embedded", "fra i torrent aggiunti a mano del motore integrato"},
		{"none", nil, "il client torrent", "Il client torrent", "dal client torrent", "", "fuori dai torrent dell'app"},
	} {
		if got := Label(c.d); got != c.label {
			t.Errorf("%s: Label = %q, want %q", c.name, got, c.label)
		}
		if got := LabelCap(c.d); got != c.labelCap {
			t.Errorf("%s: LabelCap = %q, want %q", c.name, got, c.labelCap)
		}
		if got := From(c.d); got != c.from {
			t.Errorf("%s: From = %q, want %q", c.name, got, c.from)
		}
		if got := Kind(c.d); got != c.kind {
			t.Errorf("%s: Kind = %q, want %q", c.name, got, c.kind)
		}
		if got := Elsewhere(c.d); got != c.elsewhere {
			t.Errorf("%s: Elsewhere = %q, want %q", c.name, got, c.elsewhere)
		}
	}
}
