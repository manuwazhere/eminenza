package requests

import (
	"encoding/hex"
	"errors"
	"net/url"
	"strings"

	"github.com/manuwazhere/eminenza/internal/store"
)

// ErrNoMagnet is returned by GrabMagnet when the hashes of a grab are not
// enough to make a magnet link of its torrent again.
var ErrNoMagnet = errors.New("dagli hash salvati non si rifà il magnet del torrent")

// GrabMagnet makes again, from the hashes saved on the grab, a magnet link of
// its torrent (D55, 259 §1.2): its source is not saved anywhere, and a torrent
// added by hand is gone with it once removed. The link has no tracker: the
// torrent is found again only through DHT and PEX, so never a private one
// (BEP 27), whose peers are only on its tracker.
//
//   - A grab whose InfoHash is the v2 hash cut to 40 digits (a torrent with no
//     v1, its full v2 in ExtraHashes) gets urn:btmh:1220<v2>, and no btih,
//     which would name another torrent.
//   - Any other 40-digit hex InfoHash is taken as the v1 hash: urn:btih, and
//     urn:btmh too when ExtraHashes has a full v2 (a hybrid torrent). A v2
//     hash cut to 40 digits whose full v2 was never saved cannot be told from
//     a v1 one: it gives a btih that names no torrent, and the client never
//     finds its metadata.
//   - Anything else (no hash, one cut short, not hex) gives ErrNoMagnet.
//
// dn is the title of the grab.
func GrabMagnet(g store.Grab) (string, error) {
	h := strings.ToLower(strings.TrimSpace(g.InfoHash))
	if !isHex(h, 40) {
		return "", ErrNoMagnet
	}
	v2 := ""
	for _, x := range g.ExtraHashes {
		if x = strings.ToLower(strings.TrimSpace(x)); isHex(x, 64) {
			v2 = x
			break
		}
	}
	var xt []string
	if v2 == "" || v2[:40] != h {
		xt = append(xt, "urn:btih:"+h)
	}
	if v2 != "" {
		xt = append(xt, "urn:btmh:1220"+v2)
	}
	var b strings.Builder
	b.WriteString("magnet:?")
	for i, x := range xt {
		if i > 0 {
			b.WriteString("&")
		}
		b.WriteString("xt=" + x)
	}
	if g.Title != "" {
		b.WriteString("&dn=" + url.QueryEscape(g.Title))
	}
	return b.String(), nil
}

// isHex reports whether s is n hex digits.
func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
