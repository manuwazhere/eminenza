package web

import (
	"cmp"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/plan"
	"github.com/manuwazhere/eminenza/internal/player/probe"
)

// infoGroup is a part of the «Informazioni sul video», with what never changes
// while a film is watched. What does change is added by the page.
type infoGroup struct {
	Title string    `json:"title"`
	Rows  []infoRow `json:"rows"`
}

type infoRow struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// about says what a file is. What is not known has no row. name is only the
// name of the file: the page never learns a folder.
func about(name string, f probe.File) []infoGroup {
	file := infoGroup{Title: "File"}
	file.add("Nome", name)
	file.add("Formato", containerName(f.Container), sizeText(f.Size), clockText(f.Duration))
	file.add("Bitrate medio", rateText(average(f)))
	groups := []infoGroup{file}
	if v := f.Video; v != nil {
		video := infoGroup{Title: "Video"}
		video.add("Codec", codecText(*v))
		size, rate, laced := "", "", ""
		if v.Width > 0 && v.Height > 0 {
			size = fmt.Sprintf("%d × %d", v.Width, v.Height)
		}
		if v.FrameRate > 0 {
			rate = number(v.FrameRate, 3) + " fps"
		}
		if v.Interlaced {
			laced = "interlacciato"
		}
		video.add("Risoluzione", size, rate, laced)
		video.add("Colore", colorText(*v)...)
		video.add("Bitrate", rateText(declared(f, v.BitRate)))
		groups = append(groups, video)
	}
	return groups
}

// add writes a row with the parts that are known.
func (g *infoGroup) add(name string, parts ...string) {
	if text := join(parts...); text != "" {
		g.Rows = append(g.Rows, infoRow{name, text})
	}
}

func join(parts ...string) string {
	var known []string
	for _, p := range parts {
		if p != "" {
			known = append(known, p)
		}
	}
	return strings.Join(known, " · ")
}

func containerName(c probe.Container) string {
	name := map[probe.Container]string{
		probe.Matroska: "Matroska", probe.MP4: "MP4", probe.AVI: "AVI", probe.MPEGTS: "MPEG-TS", probe.MPEGPS: "MPEG-PS", probe.ASF: "Windows Media",
	}[c]
	return cmp.Or(name, strings.ToUpper(string(c)))
}

// codecText is «H.265 (HEVC) Main 10, livello 4.0».
func codecText(v probe.Video) string {
	name := map[string]string{
		"h264": "H.264 (AVC)", "hevc": "H.265 (HEVC)", "av1": "AV1", "vp9": "VP9", "vp8": "VP8",
		"mpeg4": "MPEG-4 (DivX/Xvid)", "msmpeg4v3": "DivX 3", "msmpeg4v2": "MS MPEG-4", "mpeg2video": "MPEG-2", "mpeg1video": "MPEG-1",
		"vc1": "VC-1", "wmv3": "WMV 9", "wmv2": "WMV 8", "wmv1": "WMV 7",
	}[v.Codec]
	text := cmp.Or(name, strings.ToUpper(v.Codec))
	if text == "" {
		return ""
	}
	if v.Profile != "" {
		text += " " + v.Profile
	}
	if l := levelText(v); l != "" {
		text += ", livello " + l
	}
	return text
}

// levelText reads the level as each codec writes it: «4.0». The older codecs
// have none that says something.
func levelText(v probe.Video) string {
	n := v.Level
	switch {
	case n <= 0:
		return ""
	case v.Codec == "h264" && n == 9:
		return "1b"
	case v.Codec == "h264":
		return fmt.Sprintf("%d.%d", n/10, n%10)
	case v.Codec == "hevc":
		return fmt.Sprintf("%d.%d", n/30, n%30/3)
	case v.Codec == "av1" && n < 24: // 31 is «no limit»
		return fmt.Sprintf("%d.%d", 2+n/4, n%4)
	}
	return ""
}

func colorText(v probe.Video) []string {
	var parts []string
	if v.Bits > 0 {
		parts = append(parts, fmt.Sprintf("%d bit", v.Bits))
	}
	d := v.DolbyVision
	switch {
	case v.HDR == probe.HDR10:
		parts = append(parts, "HDR10")
	case v.HDR == probe.HLG:
		parts = append(parts, "HDR (HLG)")
	case d == nil || d.Compatible == 2: // else the picture is only for Dolby Vision
		parts = append(parts, "SDR")
	}
	if d != nil {
		parts = append(parts, fmt.Sprintf("Dolby Vision (profilo %d)", d.Profile))
	}
	return parts
}

// audioDetail is «Italiano · AAC 5.1 · 48 kHz · 640 kbit/s».
func audioDetail(f probe.File, a probe.Audio) string {
	sampling := ""
	if a.SampleRate > 0 {
		sampling = number(float64(a.SampleRate)/1000, 3) + " kHz"
	}
	return join(audioLabel(a), sampling, rateText(declared(f, a.BitRate)))
}

func subtitleDetail(language string, forced, deaf bool) string {
	l := languageName(language)
	switch {
	case forced:
		l += ", solo le parti in altre lingue"
	case deaf:
		l += ", per non udenti"
	}
	return l
}

// how says how the film reaches the browser.
func how(m plan.Mode) string {
	switch m {
	case plan.Direct:
		return "il file com'è, niente è convertito"
	case plan.Remux:
		return "cambia solo il contenitore, niente è convertito"
	case plan.Audio:
		return "audio convertito in AAC, il video resta com'è"
	}
	return ""
}

// average is the size divided by the duration, in bits per second.
func average(f probe.File) int64 {
	if f.Size <= 0 || f.Duration <= 0 {
		return 0
	}
	return int64(float64(f.Size) * 8 / f.Duration.Seconds())
}

// declared drops the rate of a track that cannot be: over the one of the whole
// file. A program that converts a film may leave there the number of before.
func declared(f probe.File, rate int64) int64 {
	if all := average(f); all > 0 && float64(rate) > float64(all)*1.05 {
		return 0
	}
	return rate
}

// rateText is «6,3 Mbit/s» or «640 kbit/s».
func rateText(rate int64) string {
	switch {
	case rate <= 0:
		return ""
	case rate >= 999_500:
		return number(float64(rate)/1e6, 1) + " Mbit/s"
	}
	return fmt.Sprintf("%d kbit/s", max((rate+500)/1000, 1))
}

// sizeText is in units of 2^10, as everywhere in Eminenza: «2,93 GiB».
func sizeText(n int64) string {
	const mib, gib = 1 << 20, 1 << 30
	switch {
	case n <= 0:
		return ""
	case n >= gib:
		return fixed(math.Floor(float64(n)/gib*100)/100, 2) + " GiB"
	case n >= mib:
		return fmt.Sprintf("%d MiB", n/mib)
	}
	return fmt.Sprintf("%d KiB", max(n>>10, 1))
}

func clockText(d time.Duration) string {
	s := int(d.Seconds())
	switch {
	case s <= 0:
		return ""
	case s >= 3600:
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func fixed(x float64, places int) string {
	return strings.Replace(strconv.FormatFloat(x, 'f', places, 64), ".", ",", 1)
}

// number has at most places decimals, and no zeros at the end: «23,976», «25».
func number(x float64, places int) string {
	return strings.TrimSuffix(strings.TrimRight(fixed(x, places), "0"), ",")
}
