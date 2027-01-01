package hls

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An ffmpeg that ends in the middle of a piece, for the disk gives an error or
// because it is killed, does not leave it as if it were whole: it is made again
// by the next one. And a complaint alone takes no piece away, not even the last
// one of the film, which has none after it (message 670, 2).
func TestHalfAPiece(t *testing.T) {
	f := film(t, "minute.mkv")
	const disk = "echo '[in#0/matroska,webm @ 0x55d0c0] Error during demuxing: Input/output error' >&2"
	for _, c := range []struct {
		name  string
		after time.Duration // what there is of the film, 0 all of it
		ends  string
		stays bool // the complaint, also of the ones after
	}{
		{"error of the disk", 24 * time.Second, disk, false},
		{"killed", 24 * time.Second, "kill -9 $$", false},
		{"error of the disk in the last piece", 58 * time.Second, disk, false},
		{"killed in the last piece", 58 * time.Second, "kill -9 $$", false},
		{"only a complaint", 0, "echo 'something is wrong in this film' >&2", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, _ := manager(t, Limits{})
			bad, wrapper := filepath.Join(t.TempDir(), "bad"), filepath.Join(t.TempDir(), "ffmpeg")
			part := ""
			if c.after > 0 {
				part = fmt.Sprintf("-t %.2f", c.after.Seconds())
			}
			script := fmt.Sprintf("#!/bin/sh\n[ -e '%s' ] || exec '%s' \"$@\"\n'%[2]s' %s \"$@\"\n%s\n", bad, films.ffmpeg, part, c.ends)
			for name, text := range map[string]string{bad: "", wrapper: script} {
				if err := os.WriteFile(name, []byte(text), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			m.ffmpeg = wrapper
			id, err := m.Open(t.Context(), f, 0)
			if err != nil {
				t.Fatal(err)
			}
			s := m.sessions[id]
			until(t, "the end of ffmpeg", locked(m, func() bool { return s.run != nil && s.run.done }))
			if c.stays { // it got to the end: the pieces before may still be prepared
				m.mu.Lock()
				if err := s.run.err; err != nil {
					t.Errorf("an ffmpeg that only complained ended with %v", err)
				}
				m.mu.Unlock()
			}
			if !c.stays { // the disk is well again
				if err := os.Remove(bad); err != nil {
					t.Fatal(err)
				}
			}
			for n := range s.index.Len() {
				got, want := len(times(t, "v", s.head, read(t, m, id, n))), int(s.index.Length(n).Seconds()*25+.5)
				if got != want {
					t.Errorf("piece %d of %d is given with %d frames of %d", n, s.index.Len(), got, want)
				}
			}
		})
	}
}
