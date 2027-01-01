package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The commands on the table of the indexers (add, list, set, search) are
// free, as settings set: serve reads the table at every search, the last
// write wins. They open the database with OpenExisting.

func openIndexerStore(getenv func(string) string) (config.Config, *store.Store, error) {
	cfg, err := envAlone(getenv)
	if err != nil {
		return cfg, nil, err
	}
	st, err := store.OpenExisting(store.DBPath(cfg.DataDir))
	if err != nil {
		return cfg, nil, err
	}
	return cfg, st, nil
}

// runIndexerAdd implements
// `eminenza indexer add [-base URL] [-set name=value] [-solver auto|always|never] [-timeout 90s] [-disabled] DEFINIZIONE`:
// the definition of the catalog, with the sha of the list, goes whole in
// the table.
func runIndexerAdd(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	fs := flag.NewFlagSet("indexer add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	base := fs.String("base", "", "domain to use instead of the first of links")
	solverMode := fs.String("solver", store.SolverAuto, "auto, always or never")
	timeout := fs.Duration("timeout", 0, "limit of each request (0: INDEXER_TIMEOUT)")
	disabled := fs.Bool("disabled", false, "add it disabled")
	var sets listFlag
	fs.Var(&sets, "set", "a setting of the definition, name=value (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("expected the id of a definition of the catalog")
	}
	switch *solverMode {
	case store.SolverAuto, store.SolverAlways, store.SolverNever:
	default:
		return fmt.Errorf("-solver %q: want auto, always or never", *solverMode)
	}
	cfg, st, err := openIndexerStore(getenv)
	if err != nil {
		return err
	}
	defer st.Close()
	data, entry, err := catalog.Definition(cfg.DataDir, fs.Arg(0))
	if err != nil {
		return err
	}
	if v := catalog.Classify(data); !v.Supported() {
		return fmt.Errorf("definizione %s non supportata (%s): %s", entry.ID, v.Tier, v.Reason)
	}
	def, err := cardigann.Parse(data)
	if err != nil {
		return err
	}
	values, err := setFlags(sets)
	if err != nil {
		return err
	}
	settings, err := integrated.MergeSettings(def, nil, values)
	if err != nil {
		return fmt.Errorf("-set: %w", err)
	}
	ix := store.Indexer{DefID: def.ID, Origin: "catalog", Schema: catalog.Schema, DefSHA: entry.SHA, DefYAML: data, Name: def.Name,
		BaseURL: *base, Settings: settings, Enabled: !*disabled, Solver: *solverMode, Timeout: *timeout}
	// The engine must take it as it will be searched.
	if _, err := cardigann.New(def, cardigann.Options{BaseURL: ix.BaseURL, Settings: ix.Settings}); err != nil {
		return err
	}
	id, err := st.AddIndexer(context.Background(), ix)
	if err != nil {
		return err
	}
	// As the page: a login refused to an indexer deleted before is not of this
	// one, whose credentials would never be tried.
	a := &integrated.Admin{Set: integrated.New(integrated.Options{Store: st, SolverURL: cfg.EnvSolverURL(), LoginFile: integrated.LoginFile(cfg.DataDir)})}
	if err := a.StartAgain(context.Background(), id); err != nil {
		return fmt.Errorf("aggiunto l'indexer %d, ma il suo login non riparte da zero: %w", id, err)
	}
	fmt.Fprintf(stdout, "Aggiunto l'indexer %d: %s (%s, sha %s).\n", id, def.Name, def.ID, entry.SHA)
	return nil
}

// setFlags reads the -set name=value of a command.
func setFlags(sets []string) (map[string]string, error) {
	out := map[string]string{}
	for _, s := range sets {
		k, v, ok := strings.Cut(s, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid -set %q (want name=value)", s)
		}
		out[k] = v
	}
	return out, nil
}

// runIndexerList implements `eminenza indexer list`.
func runIndexerList(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	if len(args) != 0 {
		return errors.New("indexer list takes no arguments")
	}
	cfg, st, err := openIndexerStore(getenv)
	if err != nil {
		return err
	}
	defer st.Close()
	rows, err := st.Indexers(context.Background())
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "Nessun indexer integrato: eminenza indexer add DEFINIZIONE.")
		return nil
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  ID\tDEFINIZIONE\tNOME\tSTATO\tSOLVER\tTIMEOUT\tULTIMA RICERCA")
	for _, ix := range rows {
		state := "attivo"
		if !ix.Enabled {
			state = "disattivato"
		}
		timeout := cfg.IndexerTimeout.String() + " (predefinito)"
		if ix.Timeout > 0 {
			timeout = ix.Timeout.String()
		}
		last := "-"
		if !ix.LastAt.IsZero() {
			last = fmt.Sprintf("%s, %d release", ix.LastAt.Local().Format("2006-01-02 15:04"), ix.LastCount)
			if !ix.LastOK {
				last += ", " + ix.LastError
			}
		}
		fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\t%s\t%s\n", ix.ID, ix.DefID, ix.Name, state, ix.Solver, timeout, last)
	}
	return tw.Flush()
}

// runIndexerSet implements
// `eminenza indexer set [-enable|-disable] [-timeout 90s|-timeout 0] [-solver MODE] [-set NOME=VALORE] ID|DEFINIZIONE`.
func runIndexerSet(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	fs := flag.NewFlagSet("indexer set", flag.ContinueOnError)
	fs.SetOutput(stderr)
	enable := fs.Bool("enable", false, "enable it")
	disable := fs.Bool("disable", false, "disable it")
	timeout := fs.String("timeout", "", "limit of each request, e.g. 90s; 0 goes back to INDEXER_TIMEOUT")
	solverMode := fs.String("solver", "", "auto, always or never")
	var sets listFlag
	fs.Var(&sets, "set", "a setting of the definition, name=value (repeatable); a password empty keeps the one saved")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("expected the id of an indexer, or of its definition")
	}
	if *enable && *disable {
		return errors.New("-enable and -disable together")
	}
	var d time.Duration
	if *timeout != "" {
		var err error
		if d, err = time.ParseDuration(*timeout); err != nil && *timeout != "0" {
			return fmt.Errorf("-timeout %q: %w", *timeout, err)
		}
		if d < 0 {
			return errors.New("-timeout below 0")
		}
	}
	cfg, st, err := openIndexerStore(getenv)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	ix, err := st.FindIndexer(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	var done []string
	if *enable || *disable {
		if err := st.SetIndexerEnabled(ctx, ix.ID, *enable); err != nil {
			return err
		}
		done = append(done, map[bool]string{true: "attivato", false: "disattivato"}[*enable])
	}
	if *timeout != "" {
		if err := st.SetIndexerTimeout(ctx, ix.ID, d); err != nil {
			return err
		}
		if d == 0 {
			done = append(done, "timeout predefinito (INDEXER_TIMEOUT)")
		} else {
			done = append(done, "timeout "+d.String())
		}
	}
	if *solverMode != "" {
		if err := st.SetIndexerSolver(ctx, ix.ID, *solverMode); err != nil {
			return err
		}
		done = append(done, "solver "+*solverMode)
	}
	if len(sets) > 0 {
		values, err := setFlags(sets)
		if err != nil {
			return err
		}
		// As the page: a password left empty keeps the one saved, and the
		// session of the login is forgotten.
		a := &integrated.Admin{Set: integrated.New(integrated.Options{Store: st, SolverURL: cfg.EnvSolverURL(), LoginFile: integrated.LoginFile(cfg.DataDir)})}
		if err := a.SetSettings(ctx, ix.ID, values); err != nil {
			return fmt.Errorf("-set: %w", err)
		}
		done = append(done, "impostazioni cambiate")
	}
	if len(done) == 0 {
		return errors.New("nothing to change: -enable, -disable, -timeout, -solver or -set")
	}
	fmt.Fprintf(stdout, "Indexer %d (%s): %s.\n", ix.ID, ix.Name, strings.Join(done, ", "))
	return nil
}

// runIndexerSearch implements
// `eminenza indexer search [-only ID] [-year N] [-tv -season N -episode N] [-original LANG] "titolo"`:
// a search as the automatic one makes it, with the source of INDEXER (or
// the indexer of -only alone), and the releases ranked by the profile.
func runIndexerSearch(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	fs := flag.NewFlagSet("indexer search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	only := fs.String("only", "", "id of an indexer of the table, or of its definition: that one alone")
	year := fs.Int("year", 0, "year of the movie")
	tv := fs.Bool("tv", false, "search a show")
	season := fs.Int("season", 0, "season (with -tv)")
	episode := fs.Int("episode", 0, "episode (with -tv)")
	original := fs.String("original", "", "original language of the title (TMDB code)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("expected a title")
	}
	cfg, st, err := openIndexerStore(getenv)
	if err != nil {
		return err
	}
	defer st.Close()
	log := app.NewLogger(stderr, cfg.LogLevel)
	var ix indexer.Indexer
	if *only != "" {
		row, err := st.FindIndexer(context.Background(), *only)
		if err != nil {
			return err
		}
		ix = integrated.New(integrated.Options{Store: st, SolverURL: cfg.EnvSolverURL(), Timeout: cfg.IndexerTimeout, SearchTimeout: cfg.SearchTimeout,
			Trackers: cfg.MagnetTrackers, Prefer: indexer.Prefer(cfg.GrabPrefer), Log: log, Only: row.ID, LoginFile: integrated.LoginFile(cfg.DataDir)})
	} else if ix, err = app.NewIndexer(cfg, st, log); err != nil {
		return err
	}
	profile, err := scoring.Load(cfg.ScoringFile, cfg.MinScore)
	if err != nil {
		return err
	}
	profile.MinSeeders, profile.AllowSD = cfg.MinSeeders, cfg.AllowSD
	profile.AllowRemux, profile.MaxRemuxGB = cfg.AllowRemux, cfg.MaxRemuxGB

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	q := indexer.Query{Titles: []string{strings.TrimSpace(fs.Arg(0))}, Year: *year, TV: *tv, Season: *season, Episode: *episode}
	start := time.Now()
	rels, statuses, err := ix.Search(ctx, q)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Ricerca con %s: %d release in %s\n", ix.Name(), len(rels), time.Since(start).Round(time.Millisecond))
	for _, s := range statuses {
		line := fmt.Sprintf("  %s: %d/%d ricerche, %d release, %s", s.Indexer, s.Done, s.Planned, s.Releases, s.Elapsed.Round(time.Millisecond))
		if s.Timeout > 0 {
			line += ", " + s.TimeoutText()
		}
		for _, e := range s.Errors {
			line += ", errore: " + e.Error()
		}
		fmt.Fprintln(stdout, line)
	}
	cands := make([]scoring.Candidate, len(rels))
	for i, r := range rels {
		cands[i] = scoring.Candidate{ID: strconv.Itoa(i), Name: r.Title, Seeders: r.Seeders, Size: r.Size}
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "\n  #\tESITO\tPUNTI\tSEED\tDIMENSIONE\tHASH\tINDEXER\tRELEASE")
	for i, d := range profile.Rank(cands, *original, nil) {
		n, _ := strconv.Atoi(d.ID)
		r := rels[n]
		verdict := "accettata"
		if !d.Accepted() {
			verdict = "scartata"
		}
		hash := r.InfoHash
		if hash == "" {
			hash = "-"
		}
		fmt.Fprintf(tw, "  %d\t%s\t%+d\t%d\t%s\t%s\t%s\t%s\n", i+1, verdict, d.Score, r.Seeders, search.HumanSize(r.Size), hash, strings.Join(r.Indexers(), ", "), r.Title)
	}
	return tw.Flush()
}
