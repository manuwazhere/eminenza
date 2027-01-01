package tmdb

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
)

// GroupSummary is one episode group of a show, as /tv/{id}/episode_groups
// lists it. Type is TMDB's: 1 original air date, 2 absolute, 3 DVD, 4
// digital, 5 story arc, 6 production, 7 TV. The right group for a pack is
// chosen by its number of episodes, not by its type ("Joined Order" is a 1).
type GroupSummary struct {
	ID           string
	Name         string
	Type         int
	EpisodeCount int
	GroupCount   int
}

// GroupEpisode is an entry of an episode group: an episode of the show's
// regular list, named by its season and number.
type GroupEpisode struct {
	Season  int
	Number  int
	Name    string
	AirDate string // as TMDB gives it, "" when unknown
}

// EpisodeGroup is an episode group with its entries in TMDB's order: the
// groups by their order, and the episodes of each group by theirs. The n-th
// entry of Episodes is the absolute episode n+1.
type EpisodeGroup struct {
	ID       string
	Name     string
	Type     int
	Episodes []GroupEpisode
}

// EpisodeGroups lists the episode groups of show id.
func (c *Client) EpisodeGroups(ctx context.Context, id int) ([]GroupSummary, error) {
	var dto struct {
		Results []struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Type         int    `json:"type"`
			EpisodeCount int    `json:"episode_count"`
			GroupCount   int    `json:"group_count"`
		} `json:"results"`
	}
	if err := c.get(ctx, "tv/"+strconv.Itoa(id)+"/episode_groups", nil, "", &dto); err != nil {
		return nil, fmt.Errorf("get tmdb tv %d episode groups: %w", id, err)
	}
	out := make([]GroupSummary, 0, len(dto.Results))
	for _, r := range dto.Results {
		out = append(out, GroupSummary{ID: r.ID, Name: r.Name, Type: r.Type, EpisodeCount: r.EpisodeCount, GroupCount: r.GroupCount})
	}
	return out, nil
}

// EpisodeGroup returns episode group gid with its entries in order.
func (c *Client) EpisodeGroup(ctx context.Context, gid string) (EpisodeGroup, error) {
	var dto struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Type   int    `json:"type"`
		Groups []struct {
			Order    int `json:"order"`
			Episodes []struct {
				Season  int    `json:"season_number"`
				Number  int    `json:"episode_number"`
				Order   int    `json:"order"`
				Name    string `json:"name"`
				AirDate string `json:"air_date"`
			} `json:"episodes"`
		} `json:"groups"`
	}
	if err := c.get(ctx, "tv/episode_group/"+url.PathEscape(gid), nil, "", &dto); err != nil {
		return EpisodeGroup{}, fmt.Errorf("get tmdb episode group %s: %w", gid, err)
	}
	g := EpisodeGroup{ID: dto.ID, Name: dto.Name, Type: dto.Type}
	sort.SliceStable(dto.Groups, func(i, j int) bool { return dto.Groups[i].Order < dto.Groups[j].Order })
	for _, gr := range dto.Groups {
		eps := gr.Episodes
		sort.SliceStable(eps, func(i, j int) bool { return eps[i].Order < eps[j].Order })
		for _, e := range eps {
			g.Episodes = append(g.Episodes, GroupEpisode{Season: e.Season, Number: e.Number, Name: e.Name, AirDate: e.AirDate})
		}
	}
	return g, nil
}

// SeasonIn is Season with the names in language lang (for example "en-US").
func (c *Client) SeasonIn(ctx context.Context, id, number int, lang string) (Season, error) {
	return c.season(ctx, id, number, lang)
}
