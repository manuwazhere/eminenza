package hls

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// In a film with an open GOP some frames come after a keyframe and are shown
// before it; they want the frames of the piece before. After a jump those are
// not there, and nobody can show them. A decoder may forgive; Chromium 148 (the
// browser of Samsung) does not even keep them, because they are older than the
// piece, and then by the rules of MSE throws away all that follows until
// another keyframe: the film stands still without an error.
//
// So when treat says so they are taken out of the piece. The bytes
// stay where they are: only the moof is written again, in two stretches, the
// keyframe and what comes after them.

type sampleRow struct {
	duration, size, flags uint32
	offset                int32
}

// place is when a frame is decoded, and how much later it is shown.
type place struct {
	decoded int64
	offset  int32
}

// withoutLeading rewrites a moof. late is how much later the keyframe begins,
// to leave room for something before it, at the moment that was its own. ok is
// false when there is nothing to do.
func withoutLeading(moof []byte, late uint32) (out []byte, key place, ok bool) {
	if len(moof) < 8 {
		return nil, key, false
	}
	var body []byte
	done := false
	children(moof[8:], func(kind string, b []byte) {
		if kind == "traf" && !done {
			if t, changed := trafWithoutLeading(b, late, &key); changed {
				body, done = append(body, t...), true
				return
			}
		}
		body = append(body, boxed(kind, b)...)
	})
	if !done {
		return nil, key, false
	}
	out = boxed("moof", body)
	// Everything after the moof has moved by as much as it has grown.
	if !moveData(out, int32(len(out)-len(moof))) {
		return nil, key, false
	}
	return out, key, true
}

func boxed(kind string, body []byte) []byte {
	b := binary.BigEndian.AppendUint32(make([]byte, 0, len(body)+8), uint32(len(body)+8))
	return append(append(b, kind...), body...)
}

// trafWithoutLeading does it for the track of the picture.
func trafWithoutLeading(traf []byte, late uint32, key *place) (out []byte, changed bool) {
	var id uint32
	var usual sampleRow
	var body []byte
	children(traf, func(kind string, b []byte) {
		switch {
		case kind == "tfhd" && len(b) >= 8:
			id = binary.BigEndian.Uint32(b[4:])
			usual = usualSample(b)
		case kind == "trun" && id == videoTrack && !changed:
			if two, ok := splitRun(b, usual, late, key); ok {
				body, changed = append(body, two...), true
				return
			}
		}
		if kind == "tfdt" && id == videoTrack && len(b) >= 8 {
			b = append([]byte(nil), b...)
			if b[0] == 1 && len(b) >= 12 {
				key.decoded = int64(binary.BigEndian.Uint64(b[4:]))
				binary.BigEndian.PutUint64(b[4:], uint64(key.decoded)+uint64(late))
			} else {
				key.decoded = int64(binary.BigEndian.Uint32(b[4:]))
				binary.BigEndian.PutUint32(b[4:], uint32(key.decoded)+late)
			}
		}
		body = append(body, boxed(kind, b)...)
	})
	return boxed("traf", body), changed
}

// usualSample reads the defaults of a tfhd.
func usualSample(b []byte) sampleRow {
	flags := binary.BigEndian.Uint32(b)
	at := 8
	var s sampleRow
	for _, f := range []struct {
		bit  uint32
		size int
		into *uint32
	}{{0x1, 8, nil}, {0x2, 4, nil}, {0x8, 4, &s.duration}, {0x10, 4, &s.size}, {0x20, 4, &s.flags}} {
		if flags&f.bit == 0 {
			continue
		}
		if len(b) < at+f.size {
			return s
		}
		if f.into != nil {
			*f.into = binary.BigEndian.Uint32(b[at:])
		}
		at += f.size
	}
	return s
}

// splitRun reads a trun that begins with a keyframe and writes two: the
// keyframe, which lasts also for the frames taken away, and the rest.
func splitRun(b []byte, usual sampleRow, late uint32, key *place) ([]byte, bool) {
	if len(b) < 12 {
		return nil, false
	}
	flags, count := binary.BigEndian.Uint32(b)&0xFFFFFF, int(binary.BigEndian.Uint32(b[4:]))
	if flags&0x1 == 0 || flags&0x800 == 0 {
		return nil, false
	}
	data := int32(binary.BigEndian.Uint32(b[8:]))
	at, first := 12, usual.flags
	if flags&0x4 != 0 {
		if len(b) < at+4 {
			return nil, false
		}
		first = binary.BigEndian.Uint32(b[at:])
		at += 4
	}
	width := 0
	for _, bit := range []uint32{0x100, 0x200, 0x400, 0x800} {
		if flags&bit != 0 {
			width += 4
		}
	}
	if count < 2 || count > (len(b)-at)/width {
		return nil, false
	}
	rows := make([]sampleRow, count)
	for i := range rows {
		s := usual
		if i == 0 {
			s.flags = first
		}
		for _, f := range []struct {
			bit  uint32
			into *uint32
		}{{0x100, &s.duration}, {0x200, &s.size}, {0x400, &s.flags}} {
			if flags&f.bit != 0 {
				*f.into = binary.BigEndian.Uint32(b[at:])
				at += 4
			}
		}
		s.offset = int32(binary.BigEndian.Uint32(b[at:]))
		at += 4
		rows[i] = s
	}
	if rows[0].flags&notSync != 0 {
		return nil, false
	}
	// The ones shown before the keyframe follow it at once.
	shown, lost := int64(rows[0].offset), int64(0)
	time := int64(rows[0].duration)
	n, earliest := 1, shown
	for ; n < count && time+int64(rows[n].offset) < shown; n++ {
		earliest = min(earliest, time+int64(rows[n].offset))
		time += int64(rows[n].duration)
		lost += int64(rows[n].size)
		rows[0].duration += rows[n].duration
	}
	if n == count || n == 1 && late == 0 || rows[0].duration <= late {
		return nil, false
	}
	rows[0].duration -= late
	if late > 0 {
		// In the middle of the film: the keyframe is shown a little sooner, in
		// the place of the frames taken away, or there would be a hole.
		rows[0].offset = int32(earliest)
	}
	key.offset = rows[0].offset
	write := func(data int32, rows []sampleRow) []byte {
		t := binary.BigEndian.AppendUint32(nil, 1<<24|0xF01)
		t = binary.BigEndian.AppendUint32(t, uint32(len(rows)))
		t = binary.BigEndian.AppendUint32(t, uint32(data))
		for _, r := range rows {
			for _, v := range []uint32{r.duration, r.size, r.flags, uint32(r.offset)} {
				t = binary.BigEndian.AppendUint32(t, v)
			}
		}
		return boxed("trun", t)
	}
	return append(write(data, rows[:1]), write(data+int32(rows[0].size)+int32(lost), rows[n:])...), true
}

// moveData adds to where every trun of a moof finds its data.
func moveData(moof []byte, by int32) bool {
	ok := true
	children(moof[8:], func(kind string, traf []byte) {
		if kind != "traf" {
			return
		}
		children(traf, func(kind string, b []byte) {
			if kind != "trun" {
				return
			}
			if len(b) < 12 || b[3]&0x1 == 0 {
				ok = false
				return
			}
			binary.BigEndian.PutUint32(b[8:], uint32(int32(binary.BigEndian.Uint32(b[8:]))+by))
		})
	})
	return ok
}

// afterJump gives a piece as it goes after a jump; with first, which may be
// nil, before its picture.
func afterJump(f *os.File, first *opening) (io.ReadSeeker, error) {
	var top []byte
	for {
		kind, size, header, err := boxHeader(f)
		if err != nil {
			return nil, fmt.Errorf("a piece: %w", err)
		}
		if kind == "mdat" {
			return nil, errors.New("a piece without its moof")
		}
		b, err := whole(f, header, size-int64(len(header)), maxMoof)
		if err != nil {
			return nil, err
		}
		if kind != "moof" {
			top = append(top, b...)
			continue
		}
		skip := int64(len(top) + len(b))
		var late uint32
		if first != nil {
			late = uint32(first.units())
		}
		if out, key, ok := withoutLeading(b, late); ok {
			b = out
			if first != nil {
				top = append(top, first.before(key)...)
			}
		}
		info, err := f.Stat()
		if err != nil {
			return nil, fmt.Errorf("a piece: %w", err)
		}
		front := append(top, b...)
		return &joined{front: front, file: f, skip: skip, size: int64(len(front)) + info.Size() - skip}, nil
	}
}

// joined reads some bytes and then a file, from a point on, as one.
type joined struct {
	front []byte
	file  *os.File
	skip  int64
	size  int64 // of all
	at    int64
}

func (j *joined) Read(p []byte) (int, error) {
	if j.at < int64(len(j.front)) {
		n := copy(p, j.front[j.at:])
		j.at += int64(n)
		return n, nil
	}
	n, err := j.file.ReadAt(p, j.at-int64(len(j.front))+j.skip)
	j.at += int64(n)
	if n > 0 && errors.Is(err, io.EOF) {
		err = nil
	}
	return n, err
}

func (j *joined) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += j.at
	case io.SeekEnd:
		offset += j.size
	}
	if offset < 0 {
		return 0, errors.New("before the beginning")
	}
	j.at = offset
	return offset, nil
}

// treat reports whether piece n of a session has to be changed, and what goes
// in front of it, nil for nothing. In a film with an open GOP it has to after a
// jump, when the piece given last is not the one before. The browser of
// opening.go wants it always: it throws away what was seen more than some ten
// seconds ago, and what it cannot throw away in part, from an IDR to the next,
// goes all together, with what is still to be seen.
func (m *Manager) treat(id string, n int) (first *opening, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, found := m.sessions[id]
	if !found || !s.index.OpenGOP {
		return nil, false
	}
	jump := s.given != n-1
	s.given = n
	return s.first, n > 0 && (jump || s.first != nil)
}
