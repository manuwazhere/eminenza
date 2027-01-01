package downloadtest

import (
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// HybridTorrent is a valid hybrid (v1 and v2) .torrent of one file, name, with
// content data of at most one 16 KiB block: one v1 piece, and a v2 merkle
// tree of one leaf, so the pieces root is the SHA-256 of the data (BEP 52)
// and no piece layers are needed.
func HybridTorrent(name string, data []byte) ([]byte, error) {
	const pieceLength = 16384
	if len(data) == 0 || len(data) > pieceLength {
		return nil, errors.New("hybrid torrent: data must be 1 to 16384 bytes")
	}
	v1 := sha1.Sum(data)
	root := sha256.Sum256(data)
	info := map[string]any{
		"file tree": map[string]any{
			name: map[string]any{"": map[string]any{"length": len(data), "pieces root": string(root[:])}},
		},
		"length":       len(data),
		"meta version": 2,
		"name":         name,
		"piece length": pieceLength,
		"pieces":       string(v1[:]),
	}
	return bencode(map[string]any{"info": info, "piece layers": map[string]any{}})
}

// bencode encodes strings, ints and dictionaries with string keys, the
// keys sorted as bencoding requires.
func bencode(v any) ([]byte, error) {
	var b strings.Builder
	var enc func(v any) error
	enc = func(v any) error {
		switch v := v.(type) {
		case string:
			fmt.Fprintf(&b, "%d:%s", len(v), v)
		case int:
			fmt.Fprintf(&b, "i%de", v)
		case map[string]any:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			b.WriteByte('d')
			for _, k := range keys {
				enc(k)
				if err := enc(v[k]); err != nil {
					return err
				}
			}
			b.WriteByte('e')
		default:
			return fmt.Errorf("bencode: cannot encode %T", v)
		}
		return nil
	}
	if err := enc(v); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}
