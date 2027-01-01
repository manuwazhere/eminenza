package hls

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

func sec(s ...float64) []time.Duration {
	var out []time.Duration
	for _, x := range s {
		out = append(out, time.Duration(x*1000)*time.Millisecond)
	}
	return out
}

func TestCut(t *testing.T) {
	for _, c := range []struct {
		name string
		keys []time.Duration
		end  float64
		want []time.Duration
	}{
		{"every second", sec(0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13), 15, sec(0, 6, 12)},
		{"every ten", sec(0, 10, 20), 25, sec(0, 10, 20)},
		{"uneven", sec(0, 3.3, 4.1, 17.7, 31.2, 31.9), 40, sec(0, 4.1, 17.7, 31.2)},
		{"the nearest, not the first", sec(0, 0.7, 6.5), 12, sec(0, 6.5)},
		{"out of order and twice", sec(6, 0, 6), 12, sec(0, 6)},
		{"a crumb at the end", sec(0, 6, 12), 12.5, sec(0, 6)},
		{"one keyframe", sec(1.5), 100, sec(1.5)},
	} {
		x, ok := cut(slices.Clone(c.keys), sec(c.end)[0], 0)
		if !ok || !slices.Equal(x.Cuts, c.want) {
			t.Errorf("%s: %v, want %v", c.name, x.Cuts, c.want)
		}
	}
	if _, ok := cut(nil, time.Hour, 0); ok {
		t.Error("no keyframes: ok")
	}
	// Whatever the keyframes, the pieces are keyframes, grow, and add up to
	// the film.
	for range 2000 {
		var keys []time.Duration
		at := time.Duration(rand.IntN(3000)) * time.Millisecond
		for range 1 + rand.IntN(60) {
			keys = append(keys, at)
			at += time.Duration(1+rand.IntN(15000)) * time.Millisecond
		}
		x, ok := cut(slices.Clone(keys), at, 0)
		if !ok {
			t.Fatal(keys)
		}
		var sum time.Duration
		for n, c := range x.Cuts {
			if !slices.Contains(keys, c) || x.Length(n) <= 0 || x.At(c) != n || x.At(c+x.Length(n)-10*time.Millisecond) != n && x.Length(n) > 20*time.Millisecond {
				t.Fatalf("piece %d of %v from %v", n, x.Cuts, keys)
			}
			sum += x.Length(n)
		}
		if sum != x.Duration() {
			t.Fatalf("%v, not %v", sum, x.Duration())
		}
	}
}

func TestPlaylist(t *testing.T) {
	x := Index{Cuts: sec(1.5, 7.5, 11.75), End: 14 * time.Second}
	want := `#EXTM3U
#EXT-X-VERSION:7
#EXT-X-TARGETDURATION:6
#EXT-X-PLAYLIST-TYPE:VOD
#EXT-X-INDEPENDENT-SEGMENTS
#EXT-X-MAP:URI="init.mp4"
#EXTINF:6.000000,
0.m4s
#EXTINF:4.250000,
1.m4s
#EXTINF:2.250000,
2.m4s
#EXT-X-ENDLIST
`
	if got := x.Playlist(0); got != want {
		t.Errorf("got\n%s", got)
	}
	if got := x.Playlist(8 * time.Second); !strings.Contains(got, "#EXT-X-START:TIME-OFFSET=8.000,PRECISE=YES\n") {
		t.Errorf("got\n%s", got)
	}
}

// The film is as long as its picture: the last piece was a few frames, and the
// page said that the film was over seconds before.
func TestTheEndOfTheIndex(t *testing.T) {
	for name, want := range map[string]time.Duration{"minute.mkv": time.Minute, "minute.mp4": time.Minute, "minute.ts": time.Minute, "ten.mkv": 10 * time.Minute} {
		f := film(t, name)
		x, err := findIndex(t.Context(), films.ffprobe, f.Path, f.File)
		if err != nil {
			t.Fatal(err)
		}
		if (x.Duration() - want).Abs() > 100*time.Millisecond {
			t.Errorf("%s: %v, want %v", name, x.Duration(), want)
		}
	}
}
