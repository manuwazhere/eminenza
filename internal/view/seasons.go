package view

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// SeasonChoice is a season of a show with its episodes counted: how many have
// aired and how many have not yet.
type SeasonChoice struct {
	Number  int
	Aired   int
	Unaired int
}

// ShowEnded reports whether TMDB says the show will have no more episodes.
func ShowEnded(status string) bool { return status == "Ended" || status == "Canceled" }

// SeasonChoices counts the episodes of every season (specials left out).
// Only the newest season that has started can be half aired, so it is the
// only one read from TMDB, and only for a show still in production; the
// others count whole or not at all. season reads one season; a failure
// counts that season as aired.
func SeasonChoices(sh tmdb.Show, now time.Time, season func(n int) (tmdb.Season, error)) []SeasonChoice {
	started := func(s tmdb.SeasonSummary) bool { return !s.AirDate.IsZero() && !s.AirDate.After(now) }
	newest := 0
	for _, s := range sh.Seasons {
		if s.Number > newest && started(s) {
			newest = s.Number
		}
	}
	var out []SeasonChoice
	for _, s := range sh.Seasons {
		if s.Number <= 0 {
			continue
		}
		c := SeasonChoice{Number: s.Number}
		switch {
		case !started(s):
			c.Unaired = s.EpisodeCount
		case s.Number == newest && !ShowEnded(sh.Status) && season != nil:
			c.Aired = s.EpisodeCount
			if full, err := season(s.Number); err == nil && len(full.Episodes) > 0 {
				c.Aired = len(full.Aired(now))
				c.Unaired = len(full.Episodes) - c.Aired
			}
		default:
			c.Aired = s.EpisodeCount
		}
		out = append(out, c)
	}
	return out
}

// ReleasedSeasons lists the seasons of a show that have come out (specials
// left out): the ones whose first episode has aired. A season only announced,
// with no date or a date to come, is not among them.
func ReleasedSeasons(sh tmdb.Show, now time.Time) []int {
	var out []int
	for _, s := range sh.Seasons {
		if s.Number > 0 && !s.AirDate.IsZero() && !s.AirDate.After(now) {
			out = append(out, s.Number)
		}
	}
	sort.Ints(out)
	return out
}

// RequestSummary says in Italian what pressing "Richiedi" will do for a show.
// With "Segui" the seasons that come out later are taken on too; ended: the show has no more episodes.
// addable is the number of seasons not yet requested that have episodes out:
// with Segui on and none chosen, the sentence "nothing to ask" is true only when there are none.
func RequestSummary(chosen []SeasonChoice, follow, ended bool, addable int) string {
	if len(chosen) == 0 {
		if follow && addable > 0 {
			return "Scegli le stagioni da aggiungere."
		}
		if follow {
			return "Per ora non c'è niente da chiedere: le stagioni che usciranno verranno prese in carico da sole."
		}
		return "Scegli almeno una stagione."
	}
	aired, unaired := 0, 0
	nums := make([]int, 0, len(chosen))
	for _, c := range chosen {
		aired += c.Aired
		unaired += c.Unaired
		nums = append(nums, c.Number)
	}
	which := "della stagione " + fmt.Sprint(nums[0])
	if len(nums) > 1 {
		which = "delle stagioni " + SeasonRanges(nums)
	}
	var parts []string
	if aired > 0 {
		parts = append(parts, fmt.Sprintf("Verr%s cercat%s subito %d %s %s.", Plural(aired, "à", "anno"), Plural(aired, "o", "i"), aired, Plural(aired, "episodio uscito", "episodi usciti"), which))
	} else {
		parts = append(parts, "Per ora non c'è niente da cercare: nessun episodio è ancora uscito.")
	}
	switch {
	case follow:
		parts = append(parts, "In futuro verranno cercati anche i nuovi episodi e le stagioni che usciranno.")
	case unaired > 0:
		parts = append(parts, fmt.Sprintf("%d %s non %s cercat%s: attiva «Segui» per averli.", unaired, Plural(unaired, "episodio non ancora uscito", "episodi non ancora usciti"), Plural(unaired, "verrà", "verranno"), Plural(unaired, "o", "i")))
	case !ended:
		parts = append(parts, "Gli episodi che usciranno dopo non verranno cercati.")
	}
	if total := aired + unaired; total > LargeRequestEpisodes {
		parts = append(parts, fmt.Sprintf("Attenzione: sono %d episodi in tutto. È una richiesta molto grande: le ricerche e i download andranno avanti a lungo e occuperanno molto spazio.", total))
	}
	return strings.Join(parts, " ")
}

// ThenChoose adds to that sentence, for a title whose releases the person
// chooses, that nothing is taken by itself (message 684).
func ThenChoose(summary string, chosen []SeasonChoice, byHand bool) string {
	if !byHand || !slices.ContainsFunc(chosen, func(c SeasonChoice) bool { return c.Aired > 0 }) {
		return summary
	}
	return summary + " La release la scegli tu: niente si scarica da solo."
}

// LargeRequestEpisodes is the number of episodes above which a request is
// called very large.
const LargeRequestEpisodes = 150

// SeasonRanges writes season numbers with ranges: "1–28", "1–12 e 14–20",
// "1, 3 e 5–7". Only three or more in a row make a range ("1 e 2").
func SeasonRanges(nums []int) string {
	nums = append([]int(nil), nums...)
	sort.Ints(nums)
	var parts []string
	for i := 0; i < len(nums); {
		j := i
		for j+1 < len(nums) && nums[j+1] == nums[j]+1 {
			j++
		}
		if j-i >= 2 {
			parts = append(parts, fmt.Sprintf("%d–%d", nums[i], nums[j]))
		} else {
			for k := i; k <= j; k++ {
				parts = append(parts, fmt.Sprint(nums[k]))
			}
		}
		i = j + 1
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " e " + parts[len(parts)-1]
}
