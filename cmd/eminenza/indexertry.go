package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/solver"
)

// indexerUsage is the usage of `eminenza indexer`.
const indexerUsage = `usage: eminenza indexer try [flags] FILE.yml "query"
       eminenza indexer catalog fetch [-url URL]
       eminenza indexer catalog list [-lang it-IT] [-public] [-supported] [-tier G1]
       eminenza indexer add [-base URL] [-set name=value] [-solver auto|always|never] [-timeout 90s] [-disabled] DEFINIZIONE
       eminenza indexer list
       eminenza indexer set [-enable|-disable] [-timeout 90s|0] [-solver auto|always|never] [-set NOME=VALORE]... ID|DEFINIZIONE
       eminenza indexer search [-only ID] [-year N] [-tv -season N -episode N] [-original LANG] "titolo"`

// runIndexer implements `eminenza indexer …`.
func runIndexer(args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "try":
			return runIndexerTry(args[1:], stdout, stderr, os.Getenv)
		case "catalog":
			return runIndexerCatalog(args[1:], stdout, stderr, os.Getenv)
		case "add":
			return runIndexerAdd(args[1:], stdout, stderr, os.Getenv)
		case "list":
			return runIndexerList(args[1:], stdout, stderr, os.Getenv)
		case "set":
			return runIndexerSet(args[1:], stdout, stderr, os.Getenv)
		case "search":
			return runIndexerSearch(args[1:], stdout, stderr, os.Getenv)
		}
	}
	fmt.Fprintln(stderr, indexerUsage)
	return errors.New("expected: indexer try|catalog|add|list|set|search")
}

// listFlag collects a repeated flag.
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// runIndexerTry implements
// `eminenza indexer try [-base URL] [-solver URL] [-cat N,N] [-tv -season N -episode N] [-set name=value] [-links N] [-original LANG] [-dump DIR] FILE.yml "query"`:
// the spike of M7. It reads a definition from a file (nothing is downloaded
// and nothing touches the database: a free command), searches the site with
// it and prints the releases ranked by the scoring profile, as the search
// would see them. -links N also reads the download link of the first N;
// -dump DIR writes the raw answers of the site there.
func runIndexerTry(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	fs := flag.NewFlagSet("indexer try", flag.ContinueOnError)
	fs.SetOutput(stderr)
	base := fs.String("base", "", "domain to use instead of the first of links")
	solverURL := fs.String("solver", "", "FlareSolverr address (e.g. http://192.168.50.104:8191) for the sites behind a challenge")
	cats := fs.String("cat", "", "Torznab categories, comma separated (default 2000, 5000 with -tv)")
	tv := fs.Bool("tv", false, "search a show")
	season := fs.Int("season", 0, "season (with -tv)")
	episode := fs.Int("episode", 0, "episode (with -tv and -season)")
	original := fs.String("original", "", "original language of the title (TMDB code, e.g. it), for the releases without a language tag")
	links := fs.Int("links", 0, "read the download link of the first N releases (one request each)")
	dump := fs.String("dump", "", "folder where to write the raw answers of the site, one file per request (created if missing); raw, they may contain keys")
	timeout := fs.Duration("timeout", 2*time.Minute, "limit for the whole command")
	var sets listFlag
	fs.Var(&sets, "set", "a setting of the definition, name=value (repeatable)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: eminenza indexer try [flags] FILE.yml \"query\"")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return errors.New("expected a definition file and a query")
	}
	if !*tv && (*season != 0 || *episode != 0) {
		return errors.New("-season and -episode are for -tv only")
	}
	q := cardigann.Query{Keywords: strings.TrimSpace(fs.Arg(1)), TV: *tv, Season: *season, Episode: *episode, Categories: []int{2000}}
	if *tv {
		q.Categories = []int{5000}
	}
	if *cats != "" {
		q.Categories = nil
		for _, c := range strings.Split(*cats, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(c))
			if err != nil || n <= 0 {
				return fmt.Errorf("invalid -cat %q", *cats)
			}
			q.Categories = append(q.Categories, n)
		}
	}
	settings := map[string]string{}
	for _, s := range sets {
		k, v, ok := strings.Cut(s, "=")
		if !ok || k == "" {
			return fmt.Errorf("invalid -set %q (want name=value)", s)
		}
		settings[k] = v
	}

	data, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return fmt.Errorf("read definition: %w", err)
	}
	def, err := cardigann.Parse(data)
	if err != nil {
		return err
	}
	cfg, err := envAlone(getenv)
	if err != nil {
		return err
	}
	opts := cardigann.Options{BaseURL: *base, Settings: settings, Trackers: cfg.MagnetTrackers}
	// Without -solver a challenge is still recognized, and said.
	var sv solver.Solver
	if *solverURL != "" {
		sv = &solver.FlareSolverr{URL: *solverURL}
	}
	if *dump != "" {
		if err := os.MkdirAll(*dump, 0o700); err != nil {
			return fmt.Errorf("dump folder: %w", err)
		}
	}
	// The dump is outside the solver: it writes the answer the engine reads.
	opts.Wrap = func(d cardigann.Doer) cardigann.Doer {
		var c cardigann.Doer = &solver.Client{Base: d, Solver: sv}
		if *dump != "" {
			c = cardigann.Dump(*dump, c)
		}
		return c
	}
	opts.PublicOnly, opts.PrivateLinks = true, append(slices.Clone(def.Links), *base) // the file is the user's
	eng, err := cardigann.New(def, opts)
	if err != nil {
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
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	fmt.Fprintf(stdout, "Definizione:   %s (%s, %s, %s)\n", def.Name, def.ID, def.Type, def.Language)
	start := time.Now()
	rels, err := eng.Search(ctx, q)
	fmt.Fprintf(stdout, "Ricerca:       %q, categorie %v: %d release in %s\n", q.Keywords, q.Categories, len(rels), time.Since(start).Round(time.Millisecond))
	if err != nil {
		if errors.Is(err, solver.ErrChallenge) {
			fmt.Fprintln(stdout, "               verifica del sito non superata (serve -solver, o il solver non ce l'ha fatta)")
		}
		// The engine names the address asked for, path and query too.
		return errors.New(hideLinks(err.Error()))
	}
	printTryReleases(stdout, rels, profile, *original)
	if *links > 0 {
		printTryLinks(ctx, stdout, eng, rels, *links)
	}
	return nil
}

// printTryReleases lists the releases ranked by the profile, best first,
// with the fields the definition read.
func printTryReleases(w io.Writer, rels []indexer.Release, p *scoring.Profile, original string) {
	cands := make([]scoring.Candidate, len(rels))
	byID := map[string]indexer.Release{}
	for i, r := range rels {
		cands[i] = scoring.Candidate{ID: strconv.Itoa(i), Name: r.Title, Seeders: r.Seeders, Size: r.Size}
		byID[cands[i].ID] = r
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "\n  #\tESITO\tQUALITÀ\tPUNTI\tSEED\tLEECH\tDIMENSIONE\tDATA\tCAT\tRELEASE")
	for i, d := range p.Rank(cands, original, nil) {
		r := byID[d.ID]
		verdict := "accettata"
		if !d.Accepted() {
			verdict = "scartata"
		}
		leech := "-"
		if r.Leechers != nil {
			leech = strconv.Itoa(*r.Leechers)
		}
		date := "-"
		if !r.Published.IsZero() {
			date = r.Published.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "  %d\t%s\t%s\t%+d\t%d\t%s\t%s\t%s\t%v\t%s\n", i+1, verdict, d.Quality, d.Score, r.Seeders, leech,
			search.HumanSize(r.Size), date, r.Categories, r.Title)
		link := r.MagnetURL
		if link == "" {
			link = r.DownloadURL
		}
		note := tryLinkNote(r, link)
		if dn := decisionNote(d); dn != "" {
			note = dn + "; " + note
		}
		fmt.Fprintf(tw, "  \t\t\t\t\t\t\t\t\t  └ %s\n", note)
	}
	tw.Flush()
}

func tryLinkNote(r indexer.Release, link string) string {
	parts := []string{}
	if r.Details != "" {
		parts = append(parts, "pagina "+hostOnly(r.Details))
	}
	switch {
	case r.InfoHash != "":
		parts = append(parts, "hash "+r.InfoHash)
	case strings.HasPrefix(link, "magnet:"):
		parts = append(parts, "magnet")
	case link != "" && link != r.Details:
		parts = append(parts, "link "+hostOnly(link))
	}
	if len(parts) == 0 {
		return "nessun link"
	}
	return strings.Join(parts, "; ")
}

// printTryLinks reads the download link of the first n releases.
func printTryLinks(ctx context.Context, w io.Writer, eng *cardigann.Engine, rels []indexer.Release, n int) {
	fmt.Fprintf(w, "\nLink di download (prime %d, nell'ordine del sito):\n", min(n, len(rels)))
	for i, r := range rels {
		if i >= n {
			break
		}
		link := r.MagnetURL
		if link == "" {
			link = r.DownloadURL
		}
		got, err := eng.Download(ctx, link)
		switch {
		case err != nil:
			fmt.Fprintf(w, "  %d. %s\n     errore: %s\n", i+1, r.Title, hideLinks(err.Error()))
		case strings.HasPrefix(got, "magnet:"):
			h, herr := indexer.MagnetInfoHash(got)
			if herr != nil {
				h = "hash non letto"
			}
			fmt.Fprintf(w, "  %d. %s\n     magnet, %s, %d tracker\n", i+1, r.Title, h, magnetTrackers(got))
		default:
			fmt.Fprintf(w, "  %d. %s\n     %s\n", i+1, r.Title, hostOnly(got))
		}
	}
}

// magnetTrackers counts the trackers (tr) of a magnet link.
func magnetTrackers(link string) int {
	q, err := url.ParseQuery(strings.TrimPrefix(link, "magnet:?"))
	if err != nil {
		return 0
	}
	return len(q["tr"])
}

// hostOnly prints a link as its scheme and host only: a key may be in its
// path too, not only in the query or the user.
func hostOnly(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "(link non leggibile)"
	}
	s := u.Scheme + "://" + u.Host
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		s += "/…"
	}
	return s
}

// reAddress is an address inside a text, a magnet too.
var reAddress = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://|magnet:)[^\s"'<>]+`)

// hideLinks prints a text, as an error of the engine, with every address in
// it as hostOnly prints it.
func hideLinks(text string) string {
	return reAddress.ReplaceAllStringFunc(text, func(link string) string {
		if strings.HasPrefix(strings.ToLower(link), "magnet:") {
			return "magnet:…"
		}
		return hostOnly(link)
	})
}
