package tmdb

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// maxCast is how many people of the cast are kept: the billing order of TMDB
// puts the main ones first.
const maxCast = 20

// Name is a person as a page says them: who directed a film, who created a show.
type Name struct {
	ID   int    `json:"id"` // for their page; 0 when TMDB does not say
	Name string `json:"name"`
}

// Credits is who made a title.
type Credits struct {
	Cast      []CastMember // the main cast, in billing order
	Directors []Name       // of a movie
}

// names drops who has no name and who is there twice.
func names(list []Name) []Name {
	var out []Name
	for _, n := range list {
		n.Name = strings.TrimSpace(n.Name)
		if n.Name != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// CastMember is an actor with the part they play.
type CastMember struct {
	ID          int // the person, for their page
	Name        string
	Character   string
	ProfilePath string // an image path for ImageURL; empty when TMDB has none
}

// Credits returns the main cast of a movie or a show, and who directed it. Of a
// show it is that of all its seasons (aggregate_credits: the plain credits are
// those of the last one), each with the part of more episodes.
func (c *Client) Credits(ctx context.Context, kind Kind, id int) (Credits, error) {
	type member struct {
		ID          int    `json:"id"`
		Name        string `json:"name"`
		Character   string `json:"character"`
		ProfilePath string `json:"profile_path"`
		Order       int    `json:"order"`
		Roles       []struct {
			Character string `json:"character"`
			Episodes  int    `json:"episode_count"`
		} `json:"roles"`
	}
	var dto struct {
		Cast []member `json:"cast"`
		Crew []struct {
			Name
			Job string `json:"job"`
		} `json:"crew"`
	}
	what := "/credits"
	if kind == KindShow {
		what = "/aggregate_credits"
	}
	path := string(kind) + "/" + strconv.Itoa(id) + what
	if err := c.get(ctx, path, nil, "", &dto); err != nil {
		return Credits{}, fmt.Errorf("get tmdb %s %d credits: %w", kind, id, err)
	}
	if kind == KindShow {
		slices.SortStableFunc(dto.Cast, func(a, b member) int { return cmp.Compare(a.Order, b.Order) })
	}
	var out Credits
	for _, m := range dto.Cast {
		most := 0
		for _, r := range m.Roles {
			if r.Episodes > most && strings.TrimSpace(r.Character) != "" {
				m.Character, most = r.Character, r.Episodes
			}
		}
		if strings.TrimSpace(m.Name) == "" {
			continue
		}
		out.Cast = append(out.Cast, CastMember{ID: m.ID, Name: m.Name, Character: m.Character, ProfilePath: m.ProfilePath})
		if len(out.Cast) == maxCast {
			break
		}
	}
	var directors []Name
	for _, m := range dto.Crew {
		if m.Job == "Director" {
			directors = append(directors, m.Name)
		}
	}
	out.Directors = names(directors)
	return out, nil
}

// Video is a clip of a title on a video site.
type Video struct {
	Key      string // id on the site
	Name     string
	Site     string // "YouTube"...
	Type     string // "Trailer", "Teaser"...
	Official bool
	Language string // ISO 639-1; empty when unknown
}

// URL is the page of the video, or "" for a site other than YouTube (the
// only one linked).
func (v Video) URL() string {
	if v.Site != "YouTube" || v.Key == "" {
		return ""
	}
	return "https://www.youtube.com/watch?v=" + url.QueryEscape(v.Key)
}

// Videos returns the clips of a movie or a show, in Italian when there are
// any and otherwise in English or without a language.
func (c *Client) Videos(ctx context.Context, kind Kind, id int) ([]Video, error) {
	var dto struct {
		Results []struct {
			Key      string `json:"key"`
			Name     string `json:"name"`
			Site     string `json:"site"`
			Type     string `json:"type"`
			Official bool   `json:"official"`
			Language string `json:"iso_639_1"`
		} `json:"results"`
	}
	lang, _, _ := strings.Cut(c.language, "-")
	q := url.Values{"include_video_language": {lang + ",en,null"}}
	path := string(kind) + "/" + strconv.Itoa(id) + "/videos"
	if err := c.get(ctx, path, q, "", &dto); err != nil {
		return nil, fmt.Errorf("get tmdb %s %d videos: %w", kind, id, err)
	}
	var out []Video
	for _, v := range dto.Results {
		out = append(out, Video{Key: v.Key, Name: v.Name, Site: v.Site, Type: v.Type, Official: v.Official, Language: v.Language})
	}
	return out, nil
}

// Trailer picks the clip to link: an official YouTube trailer if there is
// one, in Italian before English before the rest; else a teaser. It reports
// false when there is nothing to link.
func Trailer(videos []Video, language string) (Video, bool) {
	lang, _, _ := strings.Cut(language, "-")
	best, bestRank := Video{}, 0
	for _, v := range videos {
		if v.URL() == "" {
			continue
		}
		rank := 0
		switch v.Type {
		case "Trailer":
			rank = 100
		case "Teaser":
			rank = 50
		default:
			continue
		}
		if v.Official {
			rank += 20
		}
		switch v.Language {
		case lang:
			rank += 10
		case "en":
			rank += 5
		}
		if rank > bestRank {
			best, bestRank = v, rank
		}
	}
	return best, bestRank > 0
}

// Language is the language the client asks TMDB for, e.g. "it-IT".
func (c *Client) Language() string { return c.language }

// Image is a picture of a title as TMDB lists it.
type Image struct {
	FilePath    string // an image path for ImageURL
	Language    string // "" for a picture with no writing on it
	VoteAverage float64
	VoteCount   int
	Width       int
	Height      int
}

// Backdrops returns the wide pictures of a movie or a show that have no
// language: the ones without writing on them (titles, logos), which TMDB
// lists with a null language.
func (c *Client) Backdrops(ctx context.Context, kind Kind, id int) ([]Image, error) {
	var dto struct {
		Backdrops []struct {
			FilePath    string  `json:"file_path"`
			Language    *string `json:"iso_639_1"`
			VoteAverage float64 `json:"vote_average"`
			VoteCount   int     `json:"vote_count"`
			Width       int     `json:"width"`
			Height      int     `json:"height"`
		} `json:"backdrops"`
	}
	q := url.Values{"include_image_language": {"null"}}
	if err := c.get(ctx, string(kind)+"/"+strconv.Itoa(id)+"/images", q, "", &dto); err != nil {
		return nil, fmt.Errorf("get tmdb %s %d images: %w", kind, id, err)
	}
	var out []Image
	for _, b := range dto.Backdrops {
		if b.FilePath == "" || (b.Language != nil && *b.Language != "") { // the filter is TMDB's; this is a second look
			continue
		}
		out = append(out, Image{FilePath: b.FilePath, VoteAverage: b.VoteAverage, VoteCount: b.VoteCount, Width: b.Width, Height: b.Height})
	}
	return out, nil
}

// BestBackdrop picks the most voted picture, then the one with more votes,
// then the widest. It reports false when there is none.
func BestBackdrop(images []Image) (Image, bool) {
	best, ok := Image{}, false
	for _, im := range images {
		better := !ok ||
			im.VoteAverage > best.VoteAverage ||
			im.VoteAverage == best.VoteAverage && (im.VoteCount > best.VoteCount || im.VoteCount == best.VoteCount && im.Width > best.Width)
		if better {
			best, ok = im, true
		}
	}
	return best, ok
}
