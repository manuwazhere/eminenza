package tmdb

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Person is an actor, a director...
type Person struct {
	ID          int
	Name        string
	Biography   string
	BioLanguage string // language of Biography ("it-IT", or the fallback); empty when there is none
	Birthday    time.Time
	Deathday    time.Time
	Birthplace  string
	ProfilePath string
	KnownFor    string // "Acting", "Directing"...
}

// Person returns a person. When TMDB has no biography in Italian the English
// one is used (one more call), and BioLanguage says which.
func (c *Client) Person(ctx context.Context, id int) (Person, error) {
	type dto struct {
		ID          int    `json:"id"`
		Name        string `json:"name"`
		Biography   string `json:"biography"`
		Birthday    string `json:"birthday"`
		Deathday    string `json:"deathday"`
		Birthplace  string `json:"place_of_birth"`
		ProfilePath string `json:"profile_path"`
		KnownFor    string `json:"known_for_department"`
	}
	path := "person/" + strconv.Itoa(id)
	var d dto
	if err := c.get(ctx, path, nil, "", &d); err != nil {
		return Person{}, fmt.Errorf("get tmdb person %d: %w", id, err)
	}
	p := Person{ID: d.ID, Name: d.Name, Biography: strings.TrimSpace(d.Biography), Birthday: parseDate(d.Birthday), Deathday: parseDate(d.Deathday),
		Birthplace: d.Birthplace, ProfilePath: d.ProfilePath, KnownFor: d.KnownFor}
	if p.Biography != "" {
		p.BioLanguage = c.language
	} else if c.fallback != c.language {
		var fb dto
		if err := c.get(ctx, path, nil, c.fallback, &fb); err != nil {
			if ctx.Err() != nil {
				return Person{}, fmt.Errorf("get tmdb person %d (%s fallback): %w", id, c.fallback, err)
			}
		} else if bio := strings.TrimSpace(fb.Biography); bio != "" {
			p.Biography, p.BioLanguage = bio, c.fallback
		}
	}
	return p, nil
}

// Credit is a movie or a show a person is in.
type Credit struct {
	SearchResult
	Character string // the part, for an actor
	Job       string // for the crew: "Director"...
	Episodes  int    // shows: episodes the person is in; 0 when unknown
}

// Filmography is what a person appears in, the newest first.
type Filmography struct {
	Cast     []Credit // as an actor
	Directed []Credit // as a director
}

// PersonCredits returns the movies and shows of a person, as an actor and as
// a director, the newest first; the ones without a date come last. Shows the
// person only appears in as themselves (talk shows, news) are left out.
func (c *Client) PersonCredits(ctx context.Context, id int) (Filmography, error) {
	type creditDTO struct {
		resultDTO
		Character    string `json:"character"`
		Job          string `json:"job"`
		EpisodeCount int    `json:"episode_count"`
		GenreIDs     []int  `json:"genre_ids"`
	}
	var dto struct {
		Cast []creditDTO `json:"cast"`
		Crew []creditDTO `json:"crew"`
	}
	path := "person/" + strconv.Itoa(id) + "/combined_credits"
	if err := c.get(ctx, path, url.Values{}, "", &dto); err != nil {
		return Filmography{}, fmt.Errorf("get tmdb person %d credits: %w", id, err)
	}
	const talk, news = 10767, 10763
	convert := func(in []creditDTO, keep func(creditDTO) bool) []Credit {
		var out []Credit
		seen := map[string]bool{}
		for _, d := range in {
			if !keep(d) {
				continue
			}
			r, ok := resultOf("", d.resultDTO)
			key := string(r.Kind) + ":" + strconv.Itoa(r.ID)
			if !ok || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, Credit{SearchResult: r, Character: d.Character, Job: d.Job, Episodes: d.EpisodeCount})
		}
		sort.SliceStable(out, func(i, j int) bool {
			a, b := out[i].ReleaseDate, out[j].ReleaseDate
			if a.IsZero() != b.IsZero() {
				return !a.IsZero()
			}
			return a.After(b)
		})
		return out
	}
	hasGenre := func(d creditDTO, ids ...int) bool {
		for _, g := range d.GenreIDs {
			for _, id := range ids {
				if g == id {
					return true
				}
			}
		}
		return false
	}
	return Filmography{
		Cast: convert(dto.Cast, func(d creditDTO) bool {
			self := strings.HasPrefix(strings.ToLower(strings.TrimSpace(d.Character)), "self") || strings.EqualFold(strings.TrimSpace(d.Character), "himself") || strings.EqualFold(strings.TrimSpace(d.Character), "herself")
			return !(d.MediaType == "tv" && (hasGenre(d, talk, news) || self))
		}),
		Directed: convert(dto.Crew, func(d creditDTO) bool { return d.Job == "Director" }),
	}, nil
}
