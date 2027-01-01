package indexer

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// InfoHash returns the lower-case hex info hash of a payload: of its
// .torrent file, or of its magnet link.
func (p Payload) InfoHash() (string, error) {
	h, err := p.Hashes()
	return h.Primary(), err
}

// MagnetInfoHash returns the info hash of a magnet link, in lower-case hex.
// BitTorrent v1 hashes written in hex (40 characters) or base32 (32) are
// understood.
func MagnetInfoHash(magnet string) (string, error) {
	u, err := url.Parse(magnet)
	if err != nil || u.Scheme != "magnet" {
		return "", errors.New("not a magnet link")
	}
	for _, xt := range u.Query()["xt"] {
		h, ok := strings.CutPrefix(strings.ToLower(xt), "urn:btih:")
		if !ok {
			continue
		}
		switch len(h) {
		case 40:
			if _, err := hex.DecodeString(h); err == nil {
				return h, nil
			}
		case 32:
			if b, err := base32.StdEncoding.DecodeString(strings.ToUpper(h)); err == nil {
				return hex.EncodeToString(b), nil
			}
		}
	}
	return "", errors.New("magnet link has no valid info hash")
}

// TorrentInfoHash returns the info hash of a .torrent file: the SHA-1 of the
// bencoded "info" dictionary, in lower-case hex. For both v1 and v2 hashes
// use TorrentHashes.
func TorrentInfoHash(torrent []byte) (string, error) {
	info, err := infoDict(torrent)
	if err != nil {
		return "", err
	}
	sum := sha1.Sum(info)
	return hex.EncodeToString(sum[:]), nil
}

// infoDict returns the bencoded "info" dictionary of a .torrent file.
func infoDict(torrent []byte) ([]byte, error) {
	if len(torrent) == 0 || torrent[0] != 'd' {
		return nil, errors.New("not a bencoded dictionary")
	}
	pos := 1
	for pos < len(torrent) && torrent[pos] != 'e' {
		key, next, err := bencodeString(torrent, pos)
		if err != nil {
			return nil, err
		}
		end, err := bencodeSkip(torrent, next, 0)
		if err != nil {
			return nil, err
		}
		if string(key) == "info" {
			return torrent[next:end], nil
		}
		pos = end
	}
	return nil, errors.New("torrent has no info dictionary")
}

// Hashes are the identifiers of a torrent: the BitTorrent v1 info hash
// (SHA-1, 40 hex digits) and the v2 one (SHA-256, 64). A hybrid torrent has
// both. qBittorrent lists a torrent under its v1 hash or, when it has none,
// under the v2 hash cut to 40 digits, and exposes both in newer versions: a
// torrent is the same whenever any of them is.
type Hashes struct {
	V1 string // lower-case hex, empty when unknown or not in the torrent
	V2 string // lower-case hex, empty when unknown or not in the torrent
}

// Primary is the hash to record for the torrent: v1, otherwise v2 cut to 40.
func (h Hashes) Primary() string {
	if h.V1 != "" {
		return h.V1
	}
	if len(h.V2) >= 40 {
		return h.V2[:40]
	}
	return ""
}

// All lists every identifier known: v1, v2 and v2 cut to 40 digits.
func (h Hashes) All() []string {
	var out []string
	for _, id := range []string{h.V1, h.V2, h.V2Short()} {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// V2Short is the v2 hash cut to 40 digits, as qBittorrent lists such a torrent.
func (h Hashes) V2Short() string {
	if len(h.V2) >= 40 {
		return h.V2[:40]
	}
	return ""
}

// MagnetHashes returns the hashes of a magnet link: urn:btih: (v1, 40 hex or
// 32 base32) and urn:btmh:1220… (v2, the multihash of a SHA-256: 64 hex after
// the prefix 1220). A hybrid magnet has both.
func MagnetHashes(magnet string) (Hashes, error) {
	u, err := url.Parse(magnet)
	if err != nil || u.Scheme != "magnet" {
		return Hashes{}, errors.New("not a magnet link")
	}
	var h Hashes
	for _, xt := range u.Query()["xt"] {
		xt = strings.ToLower(xt)
		if v1, ok := strings.CutPrefix(xt, "urn:btih:"); ok {
			switch len(v1) {
			case 40:
				if _, err := hex.DecodeString(v1); err == nil && h.V1 == "" {
					h.V1 = v1
				}
			case 32:
				if b, err := base32.StdEncoding.DecodeString(strings.ToUpper(v1)); err == nil && h.V1 == "" {
					h.V1 = hex.EncodeToString(b)
				}
			}
		}
		if v2, ok := strings.CutPrefix(xt, "urn:btmh:1220"); ok && len(v2) == 64 {
			if _, err := hex.DecodeString(v2); err == nil && h.V2 == "" {
				h.V2 = v2
			}
		}
	}
	if h.V1 == "" && h.V2 == "" {
		return Hashes{}, errors.New("magnet link has no valid info hash")
	}
	return h, nil
}

// TorrentHashes returns the hashes of a .torrent file: v1 (SHA-1 of the info
// dictionary) unless the torrent is v2 only (meta version 2 and no pieces),
// and v2 (SHA-256 of the same bytes) when the meta version is 2.
func TorrentHashes(torrent []byte) (Hashes, error) {
	info, err := infoDict(torrent)
	if err != nil {
		return Hashes{}, err
	}
	v, _, err := bdecode(info, 0, 0)
	if err != nil {
		return Hashes{}, err
	}
	dict, _ := v.(map[string]any)
	version, _ := dict["meta version"].(int64)
	_, pieces := dict["pieces"]
	var h Hashes
	if version != 2 || pieces {
		sum := sha1.Sum(info)
		h.V1 = hex.EncodeToString(sum[:])
	}
	if version == 2 {
		sum := sha256.Sum256(info)
		h.V2 = hex.EncodeToString(sum[:])
	}
	return h, nil
}

// Hashes returns every hash the payload tells.
func (p Payload) Hashes() (Hashes, error) {
	if len(p.Torrent) > 0 {
		return TorrentHashes(p.Torrent)
	}
	return MagnetHashes(p.Magnet)
}

// bencodeString reads the byte string at pos and returns it with the
// position after it.
func bencodeString(b []byte, pos int) ([]byte, int, error) {
	colon := pos
	for colon < len(b) && b[colon] >= '0' && b[colon] <= '9' {
		colon++
	}
	if colon == pos || colon >= len(b) || b[colon] != ':' {
		return nil, 0, fmt.Errorf("bencode: string expected at offset %d", pos)
	}
	n, err := strconv.Atoi(string(b[pos:colon]))
	if err != nil || n < 0 || n > len(b)-colon-1 {
		return nil, 0, fmt.Errorf("bencode: bad string length at offset %d", pos)
	}
	return b[colon+1 : colon+1+n], colon + 1 + n, nil
}

const maxBencodeDepth = 64

// bencodeSkip returns the position after the value starting at pos.
func bencodeSkip(b []byte, pos, depth int) (int, error) {
	if pos >= len(b) {
		return 0, errors.New("bencode: unexpected end")
	}
	if depth > maxBencodeDepth {
		return 0, errors.New("bencode: nested too deep")
	}
	switch c := b[pos]; {
	case c == 'i':
		end := pos + 1
		for end < len(b) && b[end] != 'e' {
			end++
		}
		if end >= len(b) {
			return 0, errors.New("bencode: unterminated integer")
		}
		return end + 1, nil
	case c == 'l' || c == 'd':
		pos++
		for pos < len(b) && b[pos] != 'e' {
			var err error
			if c == 'd' {
				if _, pos, err = bencodeString(b, pos); err != nil {
					return 0, err
				}
			}
			if pos, err = bencodeSkip(b, pos, depth+1); err != nil {
				return 0, err
			}
		}
		if pos >= len(b) {
			return 0, errors.New("bencode: unterminated list or dictionary")
		}
		return pos + 1, nil
	case c >= '0' && c <= '9':
		_, end, err := bencodeString(b, pos)
		return end, err
	}
	return 0, fmt.Errorf("bencode: unexpected byte %q at offset %d", b[pos], pos)
}
