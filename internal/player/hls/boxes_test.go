package hls

import (
	"bytes"
	"io"
	"testing"
	"time"
)

// Whatever comes out of the pipe, split ends with an error or without, and
// never asks for more memory than its limits.
func FuzzSplit(f *testing.F) {
	f.Add([]byte("\x00\x00\x00\x08ftyp\x00\x00\x00\x08moov"))
	f.Add([]byte("\x00\x00\x00\x01mdat\x00\x00\x00\x00\x00\x00\x00\x12ab"))
	moov := box("moov", box("trak", box("tkhd", make([]byte, 12), []byte{0, 0, 0, 1}, make([]byte, 64)), box("mdia", box("mdhd", make([]byte, 12), []byte{0, 0, 3, 0xE8}, make([]byte, 8)))))
	moof := box("moof", box("traf", box("tfhd", make([]byte, 4), []byte{0, 0, 0, 1}), box("tfdt", []byte{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 7, 0xD0}),
		box("trun", []byte{1, 0, 8, 0, 0, 0, 0, 1, 0, 0, 0, 5})))
	f.Add(bytes.Join([][]byte{box("ftyp"), moov, moof, box("mdat", []byte("x"))}, nil))
	f.Fuzz(func(t *testing.T, in []byte) {
		_ = split(bytes.NewReader(in), time.Second, func([]byte) error { return nil }, func(fragment) (io.Writer, error) { return io.Discard, nil })
	})
}

func box(kind string, body ...[]byte) []byte {
	b := bytes.Join(body, nil)
	n := len(b) + 8
	return append([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n), kind[0], kind[1], kind[2], kind[3]}, b...)
}

func TestSplit(t *testing.T) {
	track := func(id byte, scale []byte) []byte {
		return box("trak", box("tkhd", make([]byte, 12), []byte{0, 0, 0, id}, make([]byte, 64)), box("mdia", box("mdhd", make([]byte, 12), scale, make([]byte, 8))))
	}
	traf := func(id byte, at uint64, more []byte) []byte {
		b := []byte{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
		for i := range 8 {
			b[11-i] = byte(at >> (8 * i))
		}
		return box("traf", box("tfhd", make([]byte, 4), []byte{0, 0, 0, id}), box("tfdt", b), more)
	}
	// A picture 80 units before its time (1000 a second), a sound at 48000.
	shown := box("trun", []byte{1, 0, 8, 0, 0, 0, 0, 1, 0, 0, 0, 80})
	stream := bytes.Join([][]byte{
		box("ftyp"), box("moov", track(1, []byte{0, 0, 3, 0xE8}), track(2, []byte{0, 0, 0xBB, 0x80})),
		box("moof", traf(1, 2920, shown), traf(2, 48000, nil)), box("mdat", []byte("one")),
		box("moof", traf(2, 480000, nil)), box("mdat", []byte("two")),
		box("mfra", []byte("zzz")),
	}, nil)
	var out bytes.Buffer
	var got []fragment
	err := split(bytes.NewReader(stream), 2*time.Second, func(h []byte) error {
		if !bytes.HasPrefix(stream, h) {
			t.Errorf("head %q", h)
		}
		return nil
	}, func(f fragment) (io.Writer, error) { got = append(got, f); return &out, nil })
	if err != nil || len(got) != 2 {
		t.Fatalf("%v, %d fragments", err, len(got))
	}
	if !got[0].onKey || got[0].at != 3*time.Second || got[1].onKey {
		t.Errorf("got %v %v, %v", got[0].at, got[0].onKey, got[1].onKey)
	}
	// The picture moved back by two seconds; the sound at 1 second stays at 0.
	for _, want := range [][]byte{box("moof", traf(1, 920, shown), traf(2, 0, nil)), box("mdat", []byte("one")), box("moof", traf(2, 384000, nil))} {
		if !bytes.Contains(out.Bytes(), want) {
			t.Errorf("no %q in the output", want)
		}
	}
	for name, bad := range map[string][]byte{"cut": stream[:len(stream)-3], "moof first": box("moof"), "no size": {0, 0, 0, 2, 'f', 't', 'y', 'p'}} {
		if err := split(bytes.NewReader(bad), 0, func([]byte) error { return nil }, func(fragment) (io.Writer, error) { return nil, nil }); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
