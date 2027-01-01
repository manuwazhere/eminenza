package hls

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

// Chromium up to 148 (Samsung Internet 31) begins a film, or what follows a
// jump, only on a full keyframe, an IDR: it looks inside the frames and does
// not believe the container. 149 does. An H.264 film with an open GOP
// has one alone, the first frame, so after a jump that browser keeps nothing
// and stands still, without an error. For it the first frame of the film goes
// in front of a piece, for a millisecond: the browser begins on it, and the
// true keyframe covers it at once.

// opening is the first frame of a film.
type opening struct {
	sample []byte
	scale  uint32 // units of time in a second of its track
}

// readOpening takes the first frame out of the first piece. ok is false when
// it is not an IDR: a recording may begin anywhere.
func readOpening(piece io.Reader, head []byte) (o opening, ok bool, err error) {
	children(head, func(kind string, b []byte) {
		if kind == "moov" {
			o.scale = timescales(append(make([]byte, 8), b...))[videoTrack]
		}
	})
	for {
		kind, size, header, err := boxHeader(piece)
		if err != nil {
			return o, false, fmt.Errorf("the first piece: %w", err)
		}
		if kind != "moof" {
			if _, err := io.CopyN(io.Discard, piece, size-int64(len(header))); err != nil {
				return o, false, fmt.Errorf("the first piece: %w", err)
			}
			continue
		}
		moof, err := whole(piece, header, size-int64(len(header)), maxMoof)
		if err != nil {
			return o, false, err
		}
		offset, length := firstSample(moof)
		offset -= int64(len(moof))
		if length <= 0 || length > maxMoof || offset < 8 {
			return o, false, errors.New("the first piece: no first frame")
		}
		if _, err := io.CopyN(io.Discard, piece, offset); err != nil {
			return o, false, fmt.Errorf("the first piece: %w", err)
		}
		o.sample = make([]byte, length)
		if _, err := io.ReadFull(piece, o.sample); err != nil {
			return o, false, fmt.Errorf("the first piece: %w", err)
		}
		return o, o.scale > 0 && isIDR(o.sample), nil
	}
}

// firstSample finds the first frame of the picture in a fragment: where it is
// from the beginning of the moof, and how long.
func firstSample(moof []byte) (offset, length int64) {
	children(moof[8:], func(kind string, traf []byte) {
		if kind != "traf" {
			return
		}
		var id uint32
		var usual int64
		children(traf, func(kind string, b []byte) {
			switch {
			case kind == "tfhd" && len(b) >= 8:
				id = binary.BigEndian.Uint32(b[4:])
				flags, at := binary.BigEndian.Uint32(b)&0xFFFFFF, 8
				for _, f := range []struct{ bit, size int }{{0x1, 8}, {0x2, 4}, {0x8, 4}} {
					if int(flags)&f.bit != 0 {
						at += f.size
					}
				}
				if flags&0x10 != 0 && len(b) >= at+4 {
					usual = int64(binary.BigEndian.Uint32(b[at:]))
				}
			case kind == "trun" && id == videoTrack && length == 0 && len(b) >= 12:
				flags, at := binary.BigEndian.Uint32(b)&0xFFFFFF, 8
				if flags&0x1 == 0 {
					return
				}
				offset = int64(int32(binary.BigEndian.Uint32(b[at:])))
				at += 4
				for _, bit := range []uint32{0x4, 0x100} {
					if flags&bit != 0 {
						at += 4
					}
				}
				length = usual
				if flags&0x200 != 0 && len(b) >= at+4 {
					length = int64(binary.BigEndian.Uint32(b[at:]))
				}
			}
		})
	})
	return offset, length
}

// isIDR looks for a slice of type 5 among the units of an H.264 frame.
func isIDR(sample []byte) bool {
	for len(sample) > 4 {
		n := int(binary.BigEndian.Uint32(sample))
		if n <= 0 || n > len(sample)-4 {
			return false
		}
		if sample[4]&0x1F == 5 {
			return true
		}
		sample = sample[4+n:]
	}
	return false
}

// cover is how long the first frame of the film is on the screen.
const cover = time.Millisecond

// before writes the fragment that goes in front of a piece, at the moment its
// keyframe had. The order in which the frames are decoded may not go back, or
// the browser begins to look for a keyframe again.
func (o opening) before(key place) []byte {
	u32 := func(n int64) []byte { return binary.BigEndian.AppendUint32(nil, uint32(n)) }
	moof := func(offset int64) []byte {
		return boxed("moof", bytes.Join([][]byte{
			boxed("mfhd", append(u32(0), u32(1)...)),
			boxed("traf", bytes.Join([][]byte{
				boxed("tfhd", append(u32(0x020000), u32(videoTrack)...)),
				boxed("tfdt", binary.BigEndian.AppendUint64(u32(1<<24), uint64(key.decoded))),
				boxed("trun", bytes.Join([][]byte{u32(1<<24 | 0xF01), u32(1), u32(offset), u32(o.units()), u32(int64(len(o.sample))), u32(0x02000000), u32(int64(key.offset))}, nil)),
			}, nil)),
		}, nil))
	}
	return append(moof(int64(len(moof(0))+8)), boxed("mdat", o.sample)...)
}

// units is cover in the units of the track.
func (o opening) units() int64 { return max(int64(float64(o.scale)*cover.Seconds()), 1) }
