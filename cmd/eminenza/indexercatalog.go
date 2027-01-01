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
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/config"
)

// runIndexerCatalog implements `eminenza indexer catalog fetch|list`.
//
// fetch downloads the catalog into DATA_DIR/catalogo/v11 and takes
// serve.lock: it changes the data folder (the page of serve will do the same
// inside serve). list only reads it and is free.
func runIndexerCatalog(args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	if len(args) == 0 || (args[0] != "fetch" && args[0] != "list") {
		fmt.Fprintln(stderr, indexerUsage)
		return errors.New("expected: indexer catalog fetch|list")
	}
	cfg, err := envAlone(getenv)
	if err != nil {
		return err
	}
	if args[0] == "fetch" {
		return catalogFetch(args[1:], cfg, stdout, stderr)
	}
	return catalogList(args[1:], cfg, stdout, stderr)
}

func catalogFetch(args []string, cfg config.Config, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("indexer catalog fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	src := fs.String("url", cfg.IndexerCatalogURL, "source of the catalog (INDEXER_CATALOG_URL)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("indexer catalog fetch takes no arguments")
	}
	release, err := app.LockCommand(cfg.DataDir)
	if err != nil {
		return err
	}
	defer release()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	res, err := catalog.Fetch(ctx, catalog.FetchOptions{URL: *src, Timeout: cfg.IndexerCatalogTimeout}, cfg.DataDir)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Catalogo v%d scaricato in %s: %d definizioni nell'elenco, %d scritte con lo sha dell'elenco.\n",
		catalog.Schema, catalog.Folder(cfg.DataDir), res.Entries, res.Written)
	ids := make([]string, 0, len(res.Rejected))
	for id := range res.Rejected {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Fprintf(stdout, "  non usata: %s (%s)\n", id, res.Rejected[id])
	}
	return nil
}

func catalogList(args []string, cfg config.Config, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("indexer catalog list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	lang := fs.String("lang", "", "only this language (e.g. it-IT)")
	public := fs.Bool("public", false, "only the public ones")
	supported := fs.Bool("supported", false, "only the ones that can be added")
	tier := fs.String("tier", "", "only this tier (G1, G2, G3, \"G3 captcha\", fuori)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("indexer catalog list takes no arguments")
	}
	items, err := catalog.Load(cfg.DataDir)
	if errors.Is(err, catalog.ErrNoCatalog) {
		return errors.New("catalogo non scaricato: eminenza indexer catalog fetch")
	}
	if err != nil {
		return err
	}
	var shown []catalog.Item
	for _, it := range items {
		if (*lang != "" && !strings.EqualFold(it.Language, *lang)) || (*public && it.Type != "public") ||
			(*supported && !it.Usable()) || (*tier != "" && !strings.EqualFold(string(it.Tier), *tier)) {
			continue
		}
		shown = append(shown, it)
	}
	printCatalogSummary(stdout, shown)
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "\n  ID\tNOME\tTIPO\tLINGUA\tGRADINO\tSOLVER\tNOTE")
	for _, it := range shown {
		tierText, note := string(it.Tier), "supportata"
		switch {
		case it.Unusable != "":
			tierText, note = "-", "non usabile: "+it.Unusable
		case !it.Supported():
			note = "non supportata: " + it.Reason
		}
		sv := ""
		if it.Solver {
			sv = "sì"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\n", it.ID, it.Name, it.Type, it.Language, tierText, sv, note)
	}
	return tw.Flush()
}

// printCatalogSummary counts the items by tier, as the table of the esito 448 §6.
func printCatalogSummary(w io.Writer, items []catalog.Item) {
	type count struct{ all, public, it, solver int }
	order := []string{string(catalog.TierG1), string(catalog.TierG2), string(catalog.TierG3), string(catalog.TierCaptcha), string(catalog.TierOut), "non usabili"}
	counts := map[string]*count{}
	for _, k := range order {
		counts[k] = &count{}
	}
	var total count
	for _, it := range items {
		k := string(it.Tier)
		if it.Unusable != "" {
			k = "non usabili"
		}
		for _, c := range []*count{counts[k], &total} {
			c.all++
			if it.Type == "public" {
				c.public++
			}
			if strings.EqualFold(it.Language, "it-IT") {
				c.it++
			}
			if it.Solver {
				c.solver++
			}
		}
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "GRADINO\tDEFINIZIONI\tPUBBLICHE\tIT-IT\tSOLVER\t")
	for _, k := range order {
		c := counts[k]
		if c.all == 0 && !slices.Contains([]string{"G1", "G2"}, k) {
			continue
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t\n", k, c.all, c.public, c.it, c.solver)
	}
	fmt.Fprintf(tw, "totale\t%d\t%d\t%d\t%d\t\n", total.all, total.public, total.it, total.solver)
	tw.Flush()
}
