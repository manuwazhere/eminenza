package scoring

import "fmt"

// The qualities a title can have (message 654): 0 follows the settings.
const (
	QualityAuto = 0
	Quality1080 = 1080 // never more by itself
	Quality2160 = 2160 // that first, also over the size limit
)

// ParseQuality reads one as the page and the command line write it; "" is auto.
func ParseQuality(s string) (int, error) {
	switch s {
	case "", "auto":
		return QualityAuto, nil
	case "1080p":
		return Quality1080, nil
	case "2160p":
		return Quality2160, nil
	}
	return 0, fmt.Errorf("invalid quality %q (want auto, 1080p or 2160p)", s)
}

// PreferOf is Target.Prefer of a title of quality q: only the one above
// MinResolution goes before the size limit.
func PreferOf(q int) int {
	if q > MinResolution {
		return q
	}
	return 0
}
