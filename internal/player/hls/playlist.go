package hls

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Playlist is the whole film from the first moment: every piece has its true
// length, whether it exists or not. start is where to begin to watch.
func (x Index) Playlist(start time.Duration) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:%d\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n",
		int(math.Ceil(x.longest().Seconds())))
	if start > 0 {
		fmt.Fprintf(&b, "#EXT-X-START:TIME-OFFSET=%.3f,PRECISE=YES\n", start.Seconds())
	}
	b.WriteString("#EXT-X-MAP:URI=\"init.mp4\"\n")
	for n := range x.Cuts {
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n%d.m4s\n", x.Length(n).Seconds(), n)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}
