package cardigann

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// dotnetTokens maps the tokens of a .NET date layout to Go, longest first.
var dotnetTokens = []struct{ net, go_ string }{
	{"yyyy", "2006"}, {"yy", "06"},
	{"MMMM", "January"}, {"MMM", "Jan"}, {"MM", "01"}, {"M", "1"},
	{"dddd", "Monday"}, {"ddd", "Mon"}, {"dd", "02"}, {"d", "2"},
	{"HH", "15"}, {"H", "15"}, {"hh", "03"}, {"h", "3"},
	{"mm", "04"}, {"m", "4"}, {"ss", "05"}, {"s", "5"},
	{"tt", "PM"}, {"zzz", "-07:00"}, {"zz", "-07"},
}

// goLayout turns a .NET custom date layout ("dd/MM/yyyy HH:mm") into a Go
// one. Quoted text and \x escapes are literals.
func goLayout(net string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(net); {
		c := net[i]
		switch {
		case c == '\'' || c == '"':
			end := strings.IndexByte(net[i+1:], c)
			if end < 0 {
				return "", fmt.Errorf("layout %q: unterminated quote", net)
			}
			b.WriteString(net[i+1 : i+1+end])
			i += end + 2
			continue
		case c == '\\' && i+1 < len(net):
			b.WriteByte(net[i+1])
			i += 2
			continue
		case c == 'f' || c == 'F' || c == 'K' || c == 'g':
			return "", fmt.Errorf("layout %q: token %c not supported", net, c)
		}
		matched := false
		for _, t := range dotnetTokens {
			if strings.HasPrefix(net[i:], t.net) {
				b.WriteString(t.go_)
				i += len(t.net)
				matched = true
				break
			}
		}
		if !matched {
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), nil
}

// parseLayout reads value with a .NET layout. A layout without the year
// takes the current one, or the one before when the date would be ahead.
func parseLayout(net, value string, now time.Time) (time.Time, error) {
	layout, err := goLayout(net)
	if err != nil {
		return time.Time{}, err
	}
	t, err := time.ParseInLocation(layout, strings.TrimSpace(value), now.Location())
	if err != nil {
		return time.Time{}, fmt.Errorf("date %q: %w", value, err)
	}
	if !strings.Contains(net, "y") {
		t = t.AddDate(now.Year()-t.Year(), 0, 0)
		if t.After(now.Add(24 * time.Hour)) {
			t = t.AddDate(-1, 0, 0)
		}
	}
	return t, nil
}

var agoPart = regexp.MustCompile(`\b(\d+(?:[.,]\d+)?|an?)\s*([a-z]+)`)

// timeAgo reads a relative time ("2 hours ago", "1 day, 3 hours", "a week").
func timeAgo(value string, now time.Time) (time.Time, error) {
	s := strings.ToLower(strings.TrimSpace(plainSpaces(value)))
	if s == "now" || s == "just now" {
		return now, nil
	}
	s = strings.NewReplacer(",", " ", " and ", " ", "ago", "").Replace(s)
	parts := agoPart.FindAllStringSubmatch(s, -1)
	if len(parts) == 0 {
		return time.Time{}, fmt.Errorf("relative time %q", value)
	}
	t := now
	for _, p := range parts {
		n := 1.0
		if p[1] != "a" && p[1] != "an" {
			var err error
			if n, err = strconv.ParseFloat(strings.ReplaceAll(p[1], ",", "."), 64); err != nil {
				return time.Time{}, fmt.Errorf("relative time %q: %w", value, err)
			}
		}
		u := p[2]
		var d time.Duration
		switch {
		case strings.HasPrefix(u, "s"):
			d = time.Second
		case strings.HasPrefix(u, "mo"):
			t = t.AddDate(0, -int(n), 0)
			continue
		case strings.HasPrefix(u, "mi"), u == "m":
			d = time.Minute
		case strings.HasPrefix(u, "h"):
			d = time.Hour
		case strings.HasPrefix(u, "d"):
			d = 24 * time.Hour
		case strings.HasPrefix(u, "w"):
			d = 7 * 24 * time.Hour
		case strings.HasPrefix(u, "y"):
			t = t.AddDate(-int(n), 0, 0)
			continue
		default:
			return time.Time{}, fmt.Errorf("relative time %q: unit %q", value, u)
		}
		t = t.Add(-time.Duration(n * float64(d)))
	}
	return t, nil
}

var fuzzyLayouts = []string{
	time.RFC3339, time.RFC1123Z, time.RFC1123, time.RFC850, time.ANSIC,
	"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02",
	// A date of a JSON answer as Json.NET gives it (jsonDate), read as
	// DateTimeUtil.FromUnknown of Prowlarr does: the invariant culture, so
	// the month first.
	"01/02/2006 15:04:05",
	"02-01-2006 15:04", "02-01-2006", "02.01.2006 15:04", "02.01.2006", "02/01/2006 15:04", "02/01/2006",
	"Jan 2, 2006 15:04", "Jan 2, 2006", "Jan. 2, 2006", "2 Jan 2006 15:04", "2 Jan 2006", "02 Jan 2006",
	"January 2, 2006", "2 January 2006", "Mon, 02 Jan 2006 15:04:05 -0700",
}

var dayWord = regexp.MustCompile(`^(today|yesterday|tomorrow)[,\s]*(?:at\s*)?(\d{1,2}):(\d{2})(?::(\d{2}))?$`)

// fuzzyTime reads a date in an unknown form: relative words, a Unix time, a
// usual layout, a relative time.
func fuzzyTime(value string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(plainSpaces(value))
	l := strings.ToLower(s)
	switch l {
	case "now", "just now":
		return now, nil
	case "today":
		return day(now, 0), nil
	case "yesterday":
		return day(now, -1), nil
	case "tomorrow":
		return day(now, 1), nil
	}
	if m := dayWord.FindStringSubmatch(l); m != nil {
		off := map[string]int{"today": 0, "yesterday": -1, "tomorrow": 1}[m[1]]
		h, _ := strconv.Atoi(m[2])
		mi, _ := strconv.Atoi(m[3])
		sec, _ := strconv.Atoi(m[4])
		return day(now, off).Add(time.Duration(h)*time.Hour + time.Duration(mi)*time.Minute + time.Duration(sec)*time.Second), nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && len(s) >= 9 && len(s) <= 10 {
		return time.Unix(n, 0).In(now.Location()), nil
	}
	for _, layout := range fuzzyLayouts {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			return t, nil
		}
	}
	if t, err := timeAgo(s, now); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("date %q not recognized", value)
}

func day(now time.Time, off int) time.Time {
	y, m, d := now.Date()
	return time.Date(y, m, d+off, 0, 0, 0, 0, now.Location())
}
