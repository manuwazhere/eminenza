package hls

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"time"
)

// ffmpeg writes one endless MP4 in fragments, each beginning on a keyframe:
//
//	ftyp moov (moof mdat) (moof mdat) …
//
// split gives the head apart and the fragments one by one, with their times
// moved so that the film begins at zero.

const (
	maxHead = 4 << 20
	maxMoof = 32 << 20
)

// fragment is a moof. onKey says that its picture begins with a keyframe, and
// at when, by the clock of the file. The others go on with the piece before:
// the middle of a long stretch without keyframes, or the last bit of sound
// after the picture ends.
type fragment struct {
	moof  []byte
	at    time.Duration
	onKey bool
}

// Lead is how much later than in the file everything happens in the pieces.
// The sound begins a little before the picture (AAC has 21 milliseconds of
// nothing at its start), and a time cannot go below zero: held at zero, the
// first fragment of sound would end after the second begins, and Chrome, when
// the time goes back, throws the picture away until the next keyframe.
const Lead = 50 * time.Millisecond

// split reads the stream. head is called once; put is called for each
// fragment and says where to write it, nil to throw it away.
func split(r io.Reader, zero time.Duration, head func([]byte) error, put func(fragment) (io.Writer, error)) error {
	in := bufio.NewReaderSize(r, 256<<10)
	var top []byte
	var scales map[uint32]uint32
	var to io.Writer
	for {
		kind, size, header, err := boxHeader(in)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		body := size - int64(len(header))
		switch kind {
		case "ftyp", "moov":
			b, err := whole(in, header, body, maxHead)
			if err != nil {
				return err
			}
			top = append(top, b...)
			if kind == "moov" {
				if scales = timescales(b); scales[videoTrack] == 0 {
					return errors.New("no video track in the moov")
				}
				if err := head(top); err != nil {
					return err
				}
			}
		case "moof":
			if scales == nil {
				return errors.New("a moof before the moov")
			}
			b, err := whole(in, header, body, maxMoof)
			if err != nil {
				return err
			}
			f, err := readMoof(b, scales, zero)
			if err != nil {
				return err
			}
			if to, err = put(f); err != nil {
				return err
			}
			if to != nil {
				if _, err := to.Write(f.moof); err != nil {
					return err
				}
			}
		case "mdat":
			w := to
			if w == nil {
				w = io.Discard
			} else if _, err := w.Write(header); err != nil {
				return err
			}
			if _, err := io.CopyN(w, in, body); err != nil {
				return fmt.Errorf("read a fragment: %w", err)
			}
			to = nil
		default: // mfra, free
			if _, err := io.CopyN(io.Discard, in, body); err != nil {
				return fmt.Errorf("read box %q: %w", kind, err)
			}
		}
	}
}

// videoTrack is the number of the track of the picture: the first of -map.
const videoTrack = 1

func boxHeader(r io.Reader) (kind string, size int64, header []byte, err error) {
	header = make([]byte, 8, 16)
	if _, err := io.ReadFull(r, header); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			err = fmt.Errorf("cut in a box: %w", err)
		}
		return "", 0, nil, err
	}
	size = int64(binary.BigEndian.Uint32(header))
	if size == 1 {
		header = header[:16]
		if _, err := io.ReadFull(r, header[8:]); err != nil {
			return "", 0, nil, fmt.Errorf("cut in a box: %w", io.ErrUnexpectedEOF)
		}
		size = int64(binary.BigEndian.Uint64(header[8:]))
	}
	if size < int64(len(header)) {
		return "", 0, nil, fmt.Errorf("a box of %d bytes", size)
	}
	return string(header[4:8]), size, header, nil
}

func whole(r io.Reader, header []byte, body, limit int64) ([]byte, error) {
	if body > limit {
		return nil, fmt.Errorf("a box %q of %d bytes", header[4:8], body)
	}
	b := make([]byte, int64(len(header))+body)
	copy(b, header)
	if _, err := io.ReadFull(r, b[len(header):]); err != nil {
		return nil, fmt.Errorf("cut in a box: %w", io.ErrUnexpectedEOF)
	}
	return b, nil
}

// children calls do for every box inside b, which has no header.
func children(b []byte, do func(kind string, body []byte)) {
	for len(b) >= 8 {
		size := int(binary.BigEndian.Uint32(b))
		if size < 8 || size > len(b) {
			return
		}
		do(string(b[4:8]), b[8:size])
		b = b[size:]
	}
}

// timescales reads how many units a second has in each track.
func timescales(moov []byte) map[uint32]uint32 {
	scales := map[uint32]uint32{}
	children(moov[8:], func(kind string, trak []byte) {
		if kind != "trak" {
			return
		}
		var id, scale uint32
		children(trak, func(kind string, b []byte) {
			switch {
			case kind == "tkhd" && len(b) >= 24 && b[0] == 1:
				id = binary.BigEndian.Uint32(b[20:])
			case kind == "tkhd" && len(b) >= 16:
				id = binary.BigEndian.Uint32(b[12:])
			case kind == "mdia":
				children(b, func(kind string, b []byte) {
					switch {
					case kind == "mdhd" && len(b) >= 24 && b[0] == 1:
						scale = binary.BigEndian.Uint32(b[20:])
					case kind == "mdhd" && len(b) >= 16:
						scale = binary.BigEndian.Uint32(b[12:])
					}
				})
			}
		})
		if scale > 0 {
			scales[id] = scale
		}
	})
	return scales
}

// readMoof finds when the picture of a fragment begins, and moves every track
// back by zero, in place.
func readMoof(moof []byte, scales map[uint32]uint32, zero time.Duration) (fragment, error) {
	f := fragment{moof: moof}
	var bad error
	children(moof[8:], func(kind string, traf []byte) {
		if kind != "traf" || bad != nil {
			return
		}
		var scale, id, flags uint32
		var base int64
		first := true
		children(traf, func(kind string, b []byte) {
			switch {
			case kind == "tfhd" && len(b) >= 8:
				id = binary.BigEndian.Uint32(b[4:])
				scale = scales[id]
				flags = defaultFlags(b)
			case kind == "tfdt" && scale > 0 && len(b) >= 12 && b[0] == 1:
				base = int64(binary.BigEndian.Uint64(b[4:]))
				binary.BigEndian.PutUint64(b[4:], uint64(shift(base, zero, scale)))
			case kind == "tfdt" && scale > 0 && len(b) >= 8 && b[0] == 0:
				base = int64(int32(binary.BigEndian.Uint32(b[4:])))
				binary.BigEndian.PutUint32(b[4:], uint32(shift(base, zero, scale)))
			case kind == "trun" && scale > 0 && first:
				first = false
				if id == videoTrack {
					f.onKey = firstFlags(b, flags)&notSync == 0
					f.at = time.Duration(math.Round(float64(base+firstOffset(b)) / float64(scale) * 1e9))
				}
			}
		})
		if scale == 0 {
			bad = fmt.Errorf("a fragment of track %d, which is not in the moov", id)
		}
	})
	return f, bad
}

// shift moves a time back by zero, never below 0.
func shift(t int64, zero time.Duration, scale uint32) int64 {
	return max(t-int64(math.Round(zero.Seconds()*float64(scale))), 0)
}

// notSync is the flag of a sample that is not a keyframe.
const notSync = 0x10000

// defaultFlags are the flags of the samples of a traf that has none of its own.
func defaultFlags(tfhd []byte) uint32 {
	flags := binary.BigEndian.Uint32(tfhd) & 0xFFFFFF
	at := 8
	for _, field := range []struct {
		bit  uint32
		size int
	}{{0x1, 8}, {0x2, 4}, {0x8, 4}, {0x10, 4}} {
		if flags&field.bit != 0 {
			at += field.size
		}
	}
	if flags&0x20 == 0 || len(tfhd) < at+4 {
		return 0
	}
	return binary.BigEndian.Uint32(tfhd[at:])
}

// firstFlags are the flags of the first sample of a trun.
func firstFlags(b []byte, otherwise uint32) uint32 {
	if len(b) < 8 {
		return otherwise
	}
	flags := binary.BigEndian.Uint32(b) & 0xFFFFFF
	at := 8
	if flags&0x1 != 0 {
		at += 4
	}
	if flags&0x4 == 0 {
		if flags&0x400 == 0 {
			return otherwise
		}
		for _, bit := range []uint32{0x100, 0x200} {
			if flags&bit != 0 {
				at += 4
			}
		}
	}
	if len(b) < at+4 {
		return otherwise
	}
	return binary.BigEndian.Uint32(b[at:])
}

// firstOffset is the composition offset of the first sample of a trun: the
// picture is shown that much after its decoding time.
func firstOffset(b []byte) int64 {
	if len(b) < 8 {
		return 0
	}
	flags := binary.BigEndian.Uint32(b) & 0xFFFFFF
	if flags&0x800 == 0 {
		return 0
	}
	at := 8
	for _, bit := range []uint32{0x1, 0x4, 0x100, 0x200, 0x400} {
		if flags&bit != 0 {
			at += 4
		}
	}
	if len(b) < at+4 {
		return 0
	}
	return int64(int32(binary.BigEndian.Uint32(b[at:])))
}
