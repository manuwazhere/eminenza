//go:build spikeprobe

package embedded

import (
	"bytes"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// TestHybridProbe: anacrolix reads the hybrid .torrent of the contract and
// finds the same v1 and v2 hashes as the indexer.
func TestHybridProbe(t *testing.T) {
	data, err := downloadtest.HybridTorrent("ibrido.mkv", []byte("contenuto di prova"))
	if err != nil {
		t.Fatal(err)
	}
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		t.Fatal(err)
	}
	hs, _ := indexer.TorrentHashes(data)
	m, err := mi.MagnetV2()
	if err != nil {
		t.Fatal(err)
	}
	v2 := m.V2InfoHash.Value
	t.Logf("v1 %s v2 %x hasV1 %v hasV2 %v", mi.HashInfoBytes().HexString(), v2[:], info.HasV1(), info.HasV2())
	if mi.HashInfoBytes().HexString() != hs.V1 || !bytes.Equal(v2[:], mustHex(t, hs.V2)) || !info.HasV1() || !info.HasV2() {
		t.Errorf("anacrolix and indexer disagree: indexer %+v", hs)
	}
}

func mustHex(t *testing.T, s string) []byte {
	var b []byte
	for i := 0; i+1 < len(s); i += 2 {
		var v byte
		for _, c := range s[i : i+2] {
			v <<= 4
			switch {
			case c >= '0' && c <= '9':
				v |= byte(c - '0')
			default:
				v |= byte(c-'a') + 10
			}
		}
		b = append(b, v)
	}
	return b
}
