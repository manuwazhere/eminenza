package tmdb

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const appendToResponse = "external_ids,alternative_titles,translations"

type detailsDTO struct {
	ID            int        `json:"id"`
	Title         string     `json:"title"`
	Name          string     `json:"name"`
	OriginalTitle string     `json:"original_title"`
	OriginalName  string     `json:"original_name"`
	OriginalLang  string     `json:"original_language"`
	Overview      string     `json:"overview"`
	PosterPath    string     `json:"poster_path"`
	BackdropPath  string     `json:"backdrop_path"`
	ReleaseDate   string     `json:"release_date"`
	FirstAirDate  string     `json:"first_air_date"`
	Genres        []genreDTO `json:"genres"`
	CreatedBy     []Name     `json:"created_by"` // shows
	Collection    *struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"belongs_to_collection"`
	Popularity  float64 `json:"popularity"`
	VoteAverage float64 `json:"vote_average"`

	// movies
	Runtime int `json:"runtime"`
	// shows
	EpisodeRunTime   []int  `json:"episode_run_time"`
	NumberOfSeasons  int    `json:"number_of_seasons"`
	NumberOfEpisodes int    `json:"number_of_episodes"`
	Status           string `json:"status"`
	Seasons          []struct {
		Number       int    `json:"season_number"`
		Name         string `json:"name"`
		EpisodeCount int    `json:"episode_count"`
		AirDate      string `json:"air_date"`
	} `json:"seasons"`

	ExternalIDs struct {
		IMDbID string `json:"imdb_id"`
		TVDBID int    `json:"tvdb_id"`
	} `json:"external_ids"`
	AlternativeTitles struct {
		Titles  []altTitleDTO `json:"titles"`  // movies
		Results []altTitleDTO `json:"results"` // shows
	} `json:"alternative_titles"`
	Translations struct {
		Translations []translationDTO `json:"translations"`
	} `json:"translations"`
}

type translationDTO struct {
	Language string `json:"iso_639_1"`
	Country  string `json:"iso_3166_1"`
	Data     struct {
		Title string `json:"title"` // movies
		Name  string `json:"name"`  // shows
	} `json:"data"`
}

// englishTitle returns the English translation of the title, preferring the
// US one, or "" when there is none.
func englishTitle(ts []translationDTO) string {
	best, bestRank := "", 0
	for _, t := range ts {
		if t.Language != "en" {
			continue
		}
		title := strings.TrimSpace(t.Data.Title)
		if title == "" {
			title = strings.TrimSpace(t.Data.Name)
		}
		if title == "" {
			continue
		}
		rank := 1
		switch t.Country {
		case "US":
			rank = 3
		case "GB":
			rank = 2
		}
		if rank > bestRank {
			best, bestRank = title, rank
		}
	}
	return best
}

// Movie returns the details of a movie. When TMDB has no Italian overview,
// the overview (and title, if empty) is taken from the fallback language.
func (c *Client) Movie(ctx context.Context, id int) (Movie, error) {
	dto, lang, err := c.details(ctx, KindMovie, id)
	if err != nil {
		return Movie{}, err
	}
	d := baseDetails(dto)
	d.OverviewLanguage = lang
	d.Title, d.OriginalTitle = dto.Title, dto.OriginalTitle
	d.ReleaseDate = parseDate(dto.ReleaseDate)
	d.Year = yearOf(d.ReleaseDate)
	d.AlternativeTitles = altTitles(dto.AlternativeTitles.Titles)
	m := Movie{Details: d, Runtime: dto.Runtime}
	if dto.Collection != nil && dto.Collection.ID > 0 {
		m.Collection = CollectionRef{ID: dto.Collection.ID, Name: dto.Collection.Name}
	}
	return m, nil
}

// Show returns the details of a TV show, with the same language fallback as Movie.
func (c *Client) Show(ctx context.Context, id int) (Show, error) {
	dto, lang, err := c.details(ctx, KindShow, id)
	if err != nil {
		return Show{}, err
	}
	d := baseDetails(dto)
	d.OverviewLanguage = lang
	d.Title, d.OriginalTitle = dto.Name, dto.OriginalName
	d.ReleaseDate = parseDate(dto.FirstAirDate)
	d.Year = yearOf(d.ReleaseDate)
	d.AlternativeTitles = altTitles(dto.AlternativeTitles.Results)

	s := Show{
		Details:          d,
		TVDBID:           dto.ExternalIDs.TVDBID,
		NumberOfSeasons:  dto.NumberOfSeasons,
		NumberOfEpisodes: dto.NumberOfEpisodes,
		Status:           dto.Status,
	}
	if len(dto.EpisodeRunTime) > 0 {
		s.EpisodeRuntime = dto.EpisodeRunTime[0]
	}
	for _, sd := range dto.Seasons {
		s.Seasons = append(s.Seasons, SeasonSummary{Number: sd.Number, Name: sd.Name, EpisodeCount: sd.EpisodeCount, AirDate: parseDate(sd.AirDate)})
	}
	return s, nil
}

// Season returns season number of the show id with its episodes, their air
// dates and lengths.
func (c *Client) Season(ctx context.Context, id, number int) (Season, error) {
	return c.season(ctx, id, number, "")
}

func (c *Client) season(ctx context.Context, id, number int, lang string) (Season, error) {
	var dto struct {
		Number   int    `json:"season_number"`
		Name     string `json:"name"`
		AirDate  string `json:"air_date"`
		Episodes []struct {
			Number  int    `json:"episode_number"`
			Name    string `json:"name"`
			AirDate string `json:"air_date"`
			Runtime int    `json:"runtime"`
		} `json:"episodes"`
	}
	path := "tv/" + strconv.Itoa(id) + "/season/" + strconv.Itoa(number)
	if err := c.get(ctx, path, nil, lang, &dto); err != nil {
		return Season{}, fmt.Errorf("get tmdb tv %d season %d: %w", id, number, err)
	}
	s := Season{Number: dto.Number, Name: dto.Name, AirDate: parseDate(dto.AirDate)}
	for _, e := range dto.Episodes {
		s.Episodes = append(s.Episodes, Episode{Number: e.Number, Name: e.Name, AirDate: parseDate(e.AirDate), Runtime: e.Runtime})
	}
	return s, nil
}

func baseDetails(dto detailsDTO) Details {
	return Details{
		ID:           dto.ID,
		Overview:     dto.Overview,
		PosterPath:   dto.PosterPath,
		BackdropPath: dto.BackdropPath,
		Genres:       genreNames(dto.Genres),
		Creators:     names(dto.CreatedBy),
		GenreList:    genreList(dto.Genres),
		Popularity:   dto.Popularity,
		VoteAverage:  dto.VoteAverage,
		IMDbID:       dto.ExternalIDs.IMDbID,

		OriginalLanguage: dto.OriginalLang,
		EnglishTitle:     englishTitle(dto.Translations.Translations),
	}
}

// details fetches a movie or show and fills a missing overview or title from
// the fallback language with one extra call. It also returns the language the
// overview ended up in ("" if there is none).
func (c *Client) details(ctx context.Context, kind Kind, id int) (detailsDTO, string, error) {
	path := string(kind) + "/" + strconv.Itoa(id)
	var dto detailsDTO
	q := url.Values{"append_to_response": {appendToResponse}}
	if err := c.get(ctx, path, q, "", &dto); err != nil {
		return detailsDTO{}, "", fmt.Errorf("get tmdb %s %d: %w", kind, id, err)
	}

	title := dto.Title
	if kind == KindShow {
		title = dto.Name
	}
	hasOverview := strings.TrimSpace(dto.Overview) != ""
	overviewLang := ""
	if hasOverview {
		overviewLang = c.language
	}
	if (hasOverview && strings.TrimSpace(title) != "") || c.fallback == c.language {
		return dto, overviewLang, nil
	}

	var fb detailsDTO
	if err := c.get(ctx, path, nil, c.fallback, &fb); err != nil {
		if ctx.Err() != nil {
			return detailsDTO{}, "", fmt.Errorf("get tmdb %s %d (%s fallback): %w", kind, id, c.fallback, err)
		}
		return dto, overviewLang, nil // the fallback is best effort
	}
	if !hasOverview && strings.TrimSpace(fb.Overview) != "" {
		dto.Overview = fb.Overview
		overviewLang = c.fallback
	}
	if strings.TrimSpace(dto.Title) == "" {
		dto.Title = fb.Title
	}
	if strings.TrimSpace(dto.Name) == "" {
		dto.Name = fb.Name
	}
	return dto, overviewLang, nil
}
