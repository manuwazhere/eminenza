package requests

import (
	"context"
	"slices"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// PlanInside is which episodes the files of a torrent of a show have, for the
// plan of a choice by hand (message 558, 2).
type PlanInside struct {
	// Known: the files are known, and Episodes are those of the season they
	// have. Unread is how many videos do not say what they are, and then there
	// may be others.
	Known    bool
	Episodes []int
	Unread   int
	// Gives are those of them the request lacks, and Lacks the aired ones it
	// lacks and that are not there. Asked is false when nothing says what the
	// request lacks (a season not in it yet).
	Asked        bool
	Gives, Lacks []int
	// Takes are the only ones of them that are imported, when they are fewer: a pack
	// chosen for one episode. The others that nobody has are said apart, since they are
	// not missing and not there either: NotOut are not aired yet, NoDate have no
	// date on TMDB, NotAsked are not in the request.
	Takes                    []int
	NotOut, NoDate, NotAsked []int
}

// allInside are the episodes of the season that the files have, and the videos that do
// not say theirs, for a download of g: more than items when g is one episode of a pack.
// What is imported does not change.
func (s *Service) allInside(ctx context.Context, req store.Request, g store.Grab, savePath string, files []library.File, items []library.Item, unread []library.File) (all []library.Item, left []library.File) {
	if g.Episode == 0 {
		return items, unread
	}
	g.Episode = 0
	all, left, _, err := s.readNames(ctx, req, g, savePath, files, false)
	if err != nil || len(itemEpisodes(all)) < len(itemEpisodes(items)) {
		return items, unread // the files as a whole do not say it
	}
	return all, left
}

// seenFiles are the files of a chosen release when its torrent does not say
// them (a magnet) and they were seen before; nil otherwise.
func (s *Service) seenFiles(ar AdoptRequest, hash string) []download.File {
	if ar.Chosen == nil {
		return nil
	}
	files, _ := s.layoutOfRelease(ar.Chosen.ReleaseID, hash)
	return files
}

// planInside is what the files, whose videos are all and unread, have for the
// request of the plan; items are those it imports.
func (s *Service) planInside(ctx context.Context, plan *AdoptPlan, items, all []library.Item, unread []library.File) (*PlanInside, error) {
	in := &PlanInside{Known: true, Episodes: itemEpisodes(all), Unread: len(unread)}
	if takes := itemEpisodes(items); len(takes) < len(in.Episodes) {
		in.Takes = takes
	}
	req, season := plan.Request, plan.Target.Season
	if req.ID == 0 || plan.AddSeason != 0 {
		return in, nil
	}
	asked, err := s.Store.Items(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	eps, err := s.Store.Episodes(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	grabs, err := s.Store.Grabs(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	imports, err := s.Store.Imports(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	for _, e := range eps {
		if e.Season != season || e.Episode <= 0 {
			continue
		}
		wanted := slices.ContainsFunc(asked, func(it store.Item) bool {
			return it.Season == season && (it.Episode == e.Episode || it.Episode == 0 && season > 0)
		})
		aired, inside := EpisodeAired(e, s.now()), slices.Contains(in.Episodes, e.Episode)
		in.Asked = in.Asked || wanted && aired
		if len(coveringGrabs(grabs, imports, targetOf(true, season, []int{e.Episode}), "")) > 0 {
			continue
		}
		switch {
		case wanted && aired && inside:
			in.Gives = append(in.Gives, e.Episode)
		case wanted && aired:
			in.Lacks = append(in.Lacks, e.Episode)
		case !inside:
		case e.AirDate.IsZero():
			in.NoDate = append(in.NoDate, e.Episode)
		case !aired:
			in.NotOut = append(in.NotOut, e.Episode)
		default:
			in.NotAsked = append(in.NotAsked, e.Episode)
		}
	}
	return in, nil
}

// EpisodesText is «la puntata 2», «le puntate 1-3 e 5».
func EpisodesText(eps []int) string { return episodesLabel(eps) }
