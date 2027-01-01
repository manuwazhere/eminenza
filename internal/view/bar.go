package view

import (
	"fmt"
	"strings"

	"github.com/manuwazhere/eminenza/internal/store"
)

// Bar is the progress of the downloads of a request, for a progress bar: the
// percentage, the speed and the time left when qBittorrent gave them, and the
// same in words for people who do not see the bar.
type Bar struct {
	Show    bool   // a download is in progress (or blocked)
	Percent int    // the average of the downloads in progress
	Speed   string // "4,2 MiB/s"; empty when unknown or still
	ETA     string // "tra 12 min"; empty when unknown
	Text    string // "12%, 4,2 MiB/s, tra 12 min"
	Blocked bool
}

// SpeedText is a speed in bytes per second as people read it, or "" when it
// is zero.
func SpeedText(bps int64) string {
	switch {
	case bps <= 0:
		return ""
	case bps >= 1<<20:
		return strings.Replace(fmt.Sprintf("%.1f MiB/s", float64(bps)/(1<<20)), ".", ",", 1)
	case bps >= 1<<10:
		return fmt.Sprintf("%d KiB/s", bps>>10)
	}
	return fmt.Sprintf("%d B/s", bps)
}

// ETAText is a time left in seconds as people read it, or "" when it is not
// known.
func ETAText(sec int64) string {
	switch {
	case sec <= 0:
		return ""
	case sec < 60:
		return "meno di un minuto"
	case sec < 3600:
		return fmt.Sprintf("tra %d min", (sec+30)/60)
	case sec < 86400:
		h, m := sec/3600, (sec%3600+30)/60
		if m == 60 {
			h, m = h+1, 0
		}
		if m == 0 {
			return fmt.Sprintf("tra %d h", h)
		}
		return fmt.Sprintf("tra %d h %d min", h, m)
	}
	d := (sec + 43200) / 86400
	return fmt.Sprintf("tra %d %s", d, Plural(int(d), "giorno", "giorni"))
}

// BarOf builds the bar of a request from its downloads as they are shown
// (grabs, already overlaid with the live state) and the live reading, which
// holds the speed and the time left.
func BarOf(grabs []store.Grab, lv Live) Bar {
	var sum float64
	var n int
	var speed, eta int64
	blocked := false
	for _, g := range grabs {
		switch g.State {
		case store.GrabDownloading, store.GrabStalled, store.GrabReserved:
		default:
			continue
		}
		n++
		sum += g.Progress
		blocked = blocked || g.State == store.GrabStalled
		if !lv.OK {
			continue
		}
		for i := range lv.Torrents {
			t := &lv.Torrents[i]
			if t.Has(g.IDs()...) {
				speed += t.DLSpeed
				if t.ETA > 0 && t.ETA > eta {
					eta = t.ETA
				}
				break
			}
		}
	}
	if n == 0 {
		return Bar{}
	}
	b := Bar{Show: true, Percent: Percent(sum / float64(n)), Blocked: blocked}
	if !blocked {
		b.Speed, b.ETA = SpeedText(speed), ETAText(eta)
	}
	parts := []string{fmt.Sprintf("%d%%", b.Percent)}
	if blocked {
		parts[0] = fmt.Sprintf("bloccato al %d%%", b.Percent)
	}
	for _, p := range []string{b.Speed, b.ETA} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	b.Text = strings.Join(parts, ", ")
	return b
}
