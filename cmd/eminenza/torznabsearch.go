package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// runTorznabSearch implements
// `eminenza torznab-search [-kind movie|tv] [-season N] [-episode N] [-v] [-debug] TMDB_ID`:
// a manual check of the release search. It looks the title up on TMDB,
// searches Prowlarr with every name, and prints what each indexer answered
// and how each release is filtered, scored and ranked. Nothing is downloaded.
// Secrets come from the environment and are never printed.
func runTorznabSearch(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("torznab-search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	kind := fs.String("kind", string(tmdb.KindMovie), "movie or tv")
	season := fs.Int("season", 0, "season to search (tv only)")
	episode := fs.Int("episode", 0, "episode to search (tv only; 0 = whole season)")
	verbose := fs.Bool("v", false, "also list releases whose title, year or episode does not match")
	debug := fs.Bool("debug", false, "also list every item dropped before ranking (invalid, duplicate, not matching) with the reason")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: eminenza torznab-search [-kind movie|tv] [-season N] [-episode N] [-v] [-debug] TMDB_ID")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("expected exactly one TMDB id")
	}
	id, err := strconv.Atoi(fs.Arg(0))
	if err != nil || id <= 0 {
		return fmt.Errorf("invalid TMDB id %q", fs.Arg(0))
	}
	tv := tmdb.Kind(*kind) == tmdb.KindShow
	if !tmdb.Kind(*kind).Valid() {
		return fmt.Errorf("invalid -kind %q (want movie or tv)", *kind)
	}
	if tv && *season <= 0 {
		return errors.New("-season is required for tv")
	}
	if !tv && (*season != 0 || *episode != 0) {
		return errors.New("-season and -episode are for tv only")
	}

	cfg, err := withSaved(context.Background(), os.Getenv, stderr)
	if err != nil {
		return err
	}
	if cfg.ProwlarrURL == "" || cfg.ProwlarrAPIKey == "" {
		return errors.New("PROWLARR_URL and PROWLARR_API_KEY must be set")
	}
	profile, err := scoring.Load(cfg.ScoringFile, cfg.MinScore)
	if err != nil {
		return err
	}
	profile.MinSeeders, profile.AllowSD = cfg.MinSeeders, cfg.AllowSD
	profile.AllowRemux, profile.MaxRemuxGB = cfg.AllowRemux, cfg.MaxRemuxGB
	profile = withBitrate(cfg, profile, stderr)
	tc, err := newTMDB(cfg)
	if err != nil {
		return fmt.Errorf("create tmdb client: %w", err)
	}
	px, err := indexer.NewProwlarr(indexer.ProwlarrOptions{
		URL: cfg.ProwlarrURL, APIKey: cfg.ProwlarrAPIKey, Indexers: cfg.ProwlarrIndexers,
		RequestTimeout: cfg.IndexerTimeout, SearchTimeout: cfg.SearchTimeout, Prefer: indexer.Prefer(cfg.GrabPrefer),
	})
	if err != nil {
		return fmt.Errorf("create prowlarr client: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	tmdbCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var d tmdb.Details
	tvdbID, runtime, seasonEpisodes := 0, 0, 0
	if tv {
		s, err := tc.Show(tmdbCtx, id)
		if err != nil {
			return err
		}
		d, tvdbID, runtime = s.Details, s.TVDBID, s.EpisodeRuntime
		// Best effort: the season gives the episode length and count, for the size limits.
		if sd, err := tc.Season(tmdbCtx, id, *season); err != nil {
			fmt.Fprintf(stderr, "avviso: stagione %d non letta da TMDB (%v)\n", *season, err)
		} else {
			seasonEpisodes = len(sd.Episodes)
			if m := sd.Runtime(); m > 0 {
				runtime = m
			}
		}
	} else {
		m, err := tc.Movie(tmdbCtx, id)
		if err != nil {
			return err
		}
		d, runtime = m.Details, m.Runtime
	}
	runtime, fallback := profile.Runtime(runtime, tv)
	q, names := search.Query(d, tv, id, tvdbID, *season, *episode)

	// The search has its own time limits (INDEXER_TIMEOUT, SEARCH_TIMEOUT).
	rels, statuses, err := px.Search(ctx, q)
	if err != nil {
		return err
	}

	r := search.Evaluate(rels, names, d.OriginalLanguage, q, profile, search.Options{NoYear: cfg.AllowNoYear, Runtime: runtime, Animation: d.Animation(), SeasonEpisodes: seasonEpisodes, Italian: []string{d.Title, d.OriginalTitle}})
	r.Indexers, r.RequestTimeout, r.SearchTimeout = statuses, cfg.IndexerTimeout, cfg.SearchTimeout
	r.Thresholds = thresholds(cfg, os.LookupEnv)
	if fallback {
		fmt.Fprintf(stderr, "avviso: durata sconosciuta su TMDB, uso %d minuti per i limiti di dimensione\n", runtime)
	}
	printSearchReport(stdout, r, *verbose || *debug, *debug)
	return nil
}

// maxRejectedShown is how many rejected releases are listed without -v.
const maxRejectedShown = 10

func printSearchReport(w io.Writer, r search.Report, verbose, debug bool) {
	fmt.Fprintf(w, "Nomi cercati:  %s\n", strings.Join(r.Names, " | "))
	if r.Year > 0 {
		fmt.Fprintf(w, "Anno:          %d (le release possono differire di un anno)\n", r.Year)
	}
	fmt.Fprintf(w, "Lingua originale: %s (vale per le release senza tag di lingua)\n", view.OrDash(r.Original))
	if r.Thresholds != "" {
		fmt.Fprintf(w, "Soglie:        %s\n", r.Thresholds)
	}
	printIndexers(w, r)

	var accepted, rejected []scoring.Decision
	for _, d := range r.Decisions {
		if d.Accepted() {
			accepted = append(accepted, d)
		} else {
			rejected = append(rejected, d)
		}
	}
	fmt.Fprintf(w, "\nRelease:       %d distinte, %d passano i filtri, %d accettate, %d scartate\n",
		r.Found, len(r.Decisions), len(accepted), len(rejected))

	if len(accepted) > 0 {
		fmt.Fprintf(w, "\nAccettate, dalla migliore (%d):\n", len(accepted))
		printDecisions(w, r, accepted, true)
	}
	if len(rejected) > 0 {
		shown := rejected
		if !verbose && len(shown) > maxRejectedShown {
			shown = shown[:maxRejectedShown]
		}
		fmt.Fprintf(w, "\nScartate (%d):\n", len(rejected))
		printDecisions(w, r, shown, false)
		if len(shown) < len(rejected) {
			fmt.Fprintf(w, "  ... altre %d (usa -v per vederle tutte)\n", len(rejected)-len(shown))
		}
	}

	if len(r.Unmatched) > 0 {
		fmt.Fprintf(w, "\n%d release ignorate dai filtri (categoria, dimensione, titolo, anno, episodio)", len(r.Unmatched))
		if !verbose {
			fmt.Fprintln(w, " (usa -v o -debug per vederle)")
		} else {
			fmt.Fprintln(w, ":")
			for _, u := range r.Unmatched {
				fmt.Fprintf(w, "  - [%s] %s\n      └ %s\n", strings.Join(u.Indexers(), ", "), u.Title, u.Reason)
			}
		}
	}
	if debug {
		printDropped(w, r.Indexers)
	}
}

func printDecisions(w io.Writer, r search.Report, ds []scoring.Decision, numbered bool) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  #\tQUALITÀ\tPUNTI\tSEED\tDIMENSIONE\tINDEXER\tRELEASE")
	for i, d := range ds {
		pos := "-"
		if numbered {
			pos = strconv.Itoa(i + 1)
		}
		rel := r.Releases[d.ID]
		fmt.Fprintf(tw, "  %s\t%s\t%+d\t%d\t%s\t%s\t%s\n", pos, d.Quality, d.Score, d.Seeders, search.HumanSize(rel.Size),
			strings.Join(rel.Indexers(), ", "), d.Name)
		notes := []string{decisionNote(d), r.Notes[d.ID]}
		if note := strings.Join(slices.DeleteFunc(notes, func(s string) bool { return s == "" }), "; "); note != "" {
			fmt.Fprintf(tw, "  \t\t\t\t\t\t  └ %s\n", note)
		}
	}
	tw.Flush()
}

// thresholds describes the ranking thresholds and where each value comes
// from: the environment, or the default.
func thresholds(cfg config.Config, lookup func(string) (string, bool)) string {
	from := func(key string) string {
		if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
			return "da " + key
		}
		return "default"
	}
	sd := "no"
	if cfg.AllowSD {
		sd = "sì, come ultima scelta"
	}
	remux := "no (" + from("ALLOW_REMUX") + ")"
	if cfg.AllowRemux {
		limit := "senza tetto"
		if cfg.MaxRemuxGB > 0 {
			limit = fmt.Sprintf("fino a %d GiB", cfg.MaxRemuxGB)
		}
		remux = fmt.Sprintf("sì (%s), %s (%s)", from("ALLOW_REMUX"), limit, from("MAX_REMUX_GB"))
	}
	seeders := "nessun minimo"
	if cfg.MinSeeders > 0 {
		seeders = fmt.Sprintf("almeno %d", cfg.MinSeeders)
	}
	noYear := map[string]string{
		config.NoYearFalse: "scartati",
		config.NoYearExact: "solo con titolo esatto e da 600 MiB",
		config.NoYearTrue:  "ammessi",
	}[cfg.AllowNoYear]
	return fmt.Sprintf("punteggio minimo %d (%s), seeder: %s (%s), SD ammesse: %s (%s), Remux ammessi: %s, film senza anno: %s (%s)",
		cfg.MinScore, from("MIN_SCORE"), seeders, from("MIN_SEEDERS"), sd, from("ALLOW_SD"), remux, noYear, from("ALLOW_NO_YEAR"))
}

// printDropped lists the items an indexer client left out before ranking.
func printDropped(w io.Writer, statuses []indexer.Status) {
	n := 0
	for _, st := range statuses {
		n += len(st.Dropped)
	}
	fmt.Fprintf(w, "\n%d item scartati prima del filtro sul titolo (-debug):\n", n)
	for _, st := range statuses {
		for _, d := range st.Dropped {
			title := d.Title
			if title == "" {
				title = "(senza titolo)"
			}
			reason := "item senza titolo o senza link .torrent/magnet"
			if d.Reason == indexer.DropDuplicate {
				reason = "doppione (stesso info hash o GUID) di " + d.KeptBy
			}
			fmt.Fprintf(w, "  - [%s] %s\n      └ %s\n", st.Indexer, title, reason)
		}
	}
}

// decisionNote explains a rejection, or an ambiguous language, in Italian.
func decisionNote(d scoring.Decision) string {
	var notes []string
	if d.OverLimit {
		notes = append(notes, fmt.Sprintf("sopra il limite: %s contro %.1f GiB%s (scelta solo se non resta nulla entro il limite)", search.HumanSize(int64(d.PerUnitGiB*(1<<30))), d.Limit, d.LimitWhy()))
	}
	if note := d.RejectNote(); note != "" {
		notes = append(notes, note)
	}
	switch {
	case d.UntaggedRule:
		notes = append(notes, "nessun tag di lingua, originale italiano: ITA per regola speciale")
	case d.FromOriginal:
		notes = append(notes, fmt.Sprintf("nessun tag di lingua: vale la lingua originale (%s)", strings.Join(d.Languages, ",")))
	}
	if d.SD && d.Accepted() {
		notes = append(notes, "SD o risoluzione sconosciuta: ultima scelta, dopo tutte le 720p o superiori")
	}
	if d.UnknownSource {
		notes = append(notes, "sorgente sconosciuta: trattata come la meno preferita della risoluzione")
	}
	if d.Ambiguous() && !d.FromOriginal {
		notes = append(notes, "MULTi/DUAL senza italiano indicato")
	}
	return strings.Join(notes, "; ")
}

// printIndexers tells what happened on each indexer: every search sent with
// the items it got, timeouts and errors, and how many items survive each
// filter.
func printIndexers(w io.Writer, r search.Report) {
	if len(r.Indexers) == 0 {
		return
	}
	// A release kept from one indexer counts for every indexer that has it.
	matched, accepted := map[string]int{}, map[string]int{}
	for _, d := range r.Decisions {
		for _, ix := range r.Releases[d.ID].Indexers() {
			matched[ix]++
			if d.Accepted() {
				accepted[ix]++
			}
		}
	}
	fmt.Fprintf(w, "Indexer:       %d, in parallelo (timeout %s per richiesta, massimo %s per la ricerca)\n",
		len(r.Indexers), seconds(r.RequestTimeout), seconds(r.SearchTimeout))
	for _, st := range r.Indexers {
		fmt.Fprintf(w, "  %s: %s\n", st.Indexer, indexerOutcome(st))
		for _, qs := range st.Queries {
			switch {
			case errors.As(qs.Err, new(*indexer.DisabledError)):
				fmt.Fprintf(w, "    %s → indexer disabilitato da Prowlarr (HTTP 429)\n", qs.Params)
			case qs.Err != nil:
				fmt.Fprintf(w, "    %s → errore: %v\n", qs.Params, qs.Err)
			case qs.Items >= 100:
				fmt.Fprintf(w, "    %s → %d item in %s (forse troncati dal limite dell'indexer)\n", qs.Params, qs.Items, qs.Elapsed.Round(100*time.Millisecond))
			default:
				fmt.Fprintf(w, "    %s → %d item in %s\n", qs.Params, qs.Items, qs.Elapsed.Round(100*time.Millisecond))
			}
		}
		for _, err := range st.Errors {
			if !slices.ContainsFunc(st.Queries, func(qs indexer.QueryStatus) bool { return qs.Err == err }) {
				fmt.Fprintf(w, "    errore: %v\n", err)
			}
		}
		fmt.Fprintf(w, "    ricevuti %d → validi %d → distinti %d → passano i filtri %d → accettati %d\n",
			st.Items, st.Releases, st.Distinct, matched[st.Indexer], accepted[st.Indexer])
	}
}

func indexerOutcome(st indexer.Status) string {
	searches := fmt.Sprintf("%d/%d ricerche", st.Done, st.Planned)
	switch {
	case st.Disabled != "":
		return fmt.Sprintf("disabilitato da Prowlarr per errori recenti, non più interrogato in questa ricerca (%s completate): %s", searches, st.Disabled)
	case st.SearchTimedOut:
		return fmt.Sprintf("interrotto dal tempo massimo della ricerca (%s), %s completate, %d release", seconds(st.Timeout), searches, st.Releases)
	case st.Timeout > 0:
		return fmt.Sprintf("timeout dopo %s (%s completate, %d release)", seconds(st.Timeout), searches, st.Releases)
	case len(st.Errors) > 0:
		return fmt.Sprintf("%d errori (%s completate, %d release)", len(st.Errors), searches, st.Releases)
	}
	return fmt.Sprintf("ok, %s, %d release in %s", searches, st.Releases, st.Elapsed.Round(100*time.Millisecond))
}

// seconds formats a duration as whole seconds ("60s"), or as is when shorter.
func seconds(d time.Duration) string {
	if d >= time.Second {
		return fmt.Sprintf("%ds", int(d.Round(time.Second)/time.Second))
	}
	return d.String()
}

// withBitrate is the profile with the size limits of now (MAX_BITRATE): the
// value of the database, or of the environment when there is no database to
// read, and it says so.
func withBitrate(cfg config.Config, p *scoring.Profile, stderr io.Writer) *scoring.Profile {
	var values map[string]string
	st, err := store.OpenExisting(store.DBPath(cfg.DataDir))
	if err == nil {
		values, err = st.Settings(context.Background())
		st.Close()
	}
	if err != nil {
		fmt.Fprintf(stderr, "impostazioni del database non lette, valgono quelle dell'ambiente: %v\n", err)
	}
	if b := cfg.BitrateWith(values); b.Set {
		return p.WithMaxBitrate(b.Mbit)
	}
	return p
}
