package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// requestAdopt links a torrent chosen by hand to a request: `adopt` one that
// is already in our qBittorrent category, `add-torrent` a magnet link,
// .torrent file or URL that is sent first. It shows what will happen and
// asks, unless -yes. No search is made, so Prowlarr is not needed.
func requestAdopt(ctx context.Context, cfg config.Config, st *store.Store, send bool, args []string, in io.Reader, stdout, stderr io.Writer) error {
	name := "request adopt"
	if send {
		name = "request add-torrent"
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	season := fs.Int("season", 0, "shows: the season the torrent holds (0 with -episodes: specials)")
	pack := fs.Bool("pack", false, "shows: the torrent is the whole season (with -season)")
	episodes := fs.String("episodes", "", "shows: the episodes it holds, e.g. 1,2,3 or 1-6 (with -season)")
	replace := fs.Bool("replace", false, "replace the torrent the item already has, if it is not imported yet")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	fs.Usage = func() {
		fmt.Fprintln(stderr, requestUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return errors.New("expected a request id and a " + map[bool]string{false: "torrent hash", true: "magnet, .torrent file or URL"}[send])
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("invalid request id %q", fs.Arg(0))
	}
	seasonGiven := false
	fs.Visit(func(f *flag.Flag) { seasonGiven = seasonGiven || f.Name == "season" })
	target, err := targetFromFlags(*season, seasonGiven, *pack, *episodes)
	if err != nil {
		return err
	}
	if _, err := st.Request(ctx, id); err != nil {
		return missingRequest(err, id)
	}

	ar := requests.AdoptRequest{By: requests.ByPerson, RequestID: id, Target: target, Replace: *replace}
	if send {
		values, err := st.Settings(ctx)
		if err != nil {
			return err
		}
		pl, err := indexer.FetchSource(ctx, app.SourceOptions(cfg, values), fs.Arg(1))
		if err != nil {
			return err
		}
		ar.Payload = &pl
	} else {
		ar.Hash = strings.TrimSpace(fs.Arg(1))
	}

	tc, err := newTMDB(cfg)
	if err != nil {
		return err
	}
	svc, _, err := app.NewBareService(cfg, st, tc, nil)
	if err != nil {
		return err
	}
	plan, err := svc.PlanAdopt(ctx, ar)
	if err != nil {
		return err
	}
	printAdoptPlan(stdout, plan)
	if !*yes && !confirm(in, stdout, "Procedo? [s/N] ") {
		fmt.Fprintln(stdout, "Annullato, nulla è stato cambiato.")
		return nil
	}
	res, err := svc.Adopt(ctx, plan)
	if err != nil {
		return err
	}
	printAdoptResult(stdout, plan, res)
	return nil
}

// targetFromFlags is targetFlags that also reads "-season 0 -episodes 5": the
// specials of a show. That needs -season given as 0 AND -episodes; every other
// combination, "-season 0" alone and "-season 0 -pack" included, is what
// targetFlags says of it (the flag left at its default, as a movie has it).
// Specials are linked one by one: -pack never makes the whole of season 0.
func targetFromFlags(season int, seasonGiven, pack bool, episodes string) (*requests.AdoptTarget, error) {
	if !seasonGiven || season != 0 || pack || episodes == "" {
		return targetFlags(season, pack, episodes)
	}
	eps, err := parseEpisodes(episodes)
	if err != nil {
		return nil, err
	}
	return &requests.AdoptTarget{Episodes: eps, Kind: requests.TargetSpecial}, nil
}

// targetFlags builds the target from the flags; nil when none is given and
// the name of the torrent decides.
func targetFlags(season int, pack bool, episodes string) (*requests.AdoptTarget, error) {
	switch {
	case season == 0 && !pack && episodes == "":
		return nil, nil
	case season <= 0:
		return nil, errors.New("-pack e -episodes vanno con -season")
	case pack && episodes != "":
		return nil, errors.New("-pack e -episodes si escludono")
	case !pack && episodes == "":
		return nil, errors.New("con -season indica -pack (stagione intera) oppure -episodes")
	}
	tg := &requests.AdoptTarget{Season: season}
	if episodes != "" {
		eps, err := parseEpisodes(episodes)
		if err != nil {
			return nil, err
		}
		tg.Episodes = eps
	}
	return tg, nil
}

// parseEpisodes reads "1,2,3", "1-6" or a mix such as "1-3,5".
func parseEpisodes(s string) ([]int, error) {
	eps, err := requests.ParseEpisodes(s)
	if err != nil {
		return nil, fmt.Errorf("%w in -episodes", err)
	}
	return eps, nil
}

func printAdoptPlan(w io.Writer, plan requests.AdoptPlan) {
	printPlan(w, view.AdoptPlanText(plan))
}

func printAdoptResult(w io.Writer, plan requests.AdoptPlan, res requests.AdoptResult) {
	for _, l := range view.AdoptOutcomeText(plan, res) {
		fmt.Fprintln(w, l)
	}
}
