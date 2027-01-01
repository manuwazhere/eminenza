package indexer

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// sealedPrefix starts a sealed link.
const sealedPrefix = "sealed:"

// Sealer seals the links of the integrated indexers (Clean): the link of a
// site can carry the key of the user anywhere, and what is saved, shown or
// logged is only the sealed text. The key of the sealer is a file of the
// data folder, never in the database. A nil Sealer seals nothing.
type Sealer struct {
	aead cipher.AEAD
}

// ErrSealedLink is the error of a sealed link that cannot be opened (the key
// of the data folder is another one, or the text is not whole).
var ErrSealedLink = errors.New("il link salvato non si legge più: rifai la ricerca")

// ErrNoneActive is a search with no integrated indexer active.
var ErrNoneActive = errors.New("nessun indexer integrato abilitato")

// ErrOtherSource is the error of a link saved from Prowlarr asked to the
// integrated indexers alone (INDEXERS=embedded).
var ErrOtherSource = errors.New("il link salvato è di Prowlarr, che adesso non è in uso: rifai la ricerca")

// keySize is the length of the key of a Sealer.
const keySize = 32

// LoadSealer reads the key in path, or writes a new one there (0600) when
// there is none. A file of another length (empty, cut by a full disk) is put
// aside with another name and a new key takes its place: the links sealed
// before no longer open, and the program starts.
func LoadSealer(path string) (*Sealer, error) {
	key, err := os.ReadFile(path)
	if err == nil && len(key) != keySize {
		aside := path + ".rovinata"
		if err := os.Rename(path, aside); err != nil {
			return nil, fmt.Errorf("link key: %w", err)
		}
		slog.Warn("the key of the sealed links was not whole: a new one is made, the links saved before need a new search", "bytes", len(key), "kept", aside)
		key, err = nil, fs.ErrNotExist
	}
	if errors.Is(err, fs.ErrNotExist) {
		if key, err = newKey(path); err != nil {
			return nil, fmt.Errorf("link key: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("link key: %w", err)
	}
	return NewSealer(key)
}

// newKey writes a key whole under another name and then gives it its own,
// so that path is never half written; when another process was first, its
// key counts.
func newKey(path string) ([]byte, error) {
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".link-") // 0600
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(key)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	if err := os.Link(f.Name(), path); errors.Is(err, fs.ErrExist) {
		return os.ReadFile(path)
	} else if err != nil {
		return nil, err
	}
	return key, nil
}

// NewSealer returns a Sealer with a key of 32 bytes.
func NewSealer(key []byte) (*Sealer, error) {
	if len(key) != keySize {
		return nil, fmt.Errorf("link key: %d bytes, want %d", len(key), keySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("link key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("link key: %w", err)
	}
	return &Sealer{aead: aead}, nil
}

// Seal returns link sealed; "" and a link already sealed stay as they are.
func (s *Sealer) Seal(link string) string {
	if s == nil || link == "" || Sealed(link) {
		return link
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "" // never the link in clear
	}
	return sealedPrefix + base64.RawURLEncoding.EncodeToString(s.aead.Seal(nonce, nonce, []byte(link), nil))
}

// Open returns the link a sealed text stands for; a text not sealed (the
// links saved before message 488) is returned as it is.
func (s *Sealer) Open(v string) (string, error) {
	if !Sealed(v) {
		return v, nil
	}
	if s == nil {
		return "", ErrSealedLink
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(v, sealedPrefix))
	n := s.aead.NonceSize()
	if err != nil || len(b) < n {
		return "", ErrSealedLink
	}
	out, err := s.aead.Open(nil, b[:n], b[n:], nil)
	if err != nil {
		return "", ErrSealedLink
	}
	return string(out), nil
}

// Sealed reports whether v is a sealed link.
func Sealed(v string) bool { return strings.HasPrefix(v, sealedPrefix) }
