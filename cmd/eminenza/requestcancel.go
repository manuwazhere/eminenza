package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// requestCancelReplacement cancels the choice of a release that replaces
// another one (D55): the download of the grab goes, its release is discarded
// and the download it replaced comes back. It shows the plan and asks,
// unless -yes; -dry-run shows the plan only.
func requestCancelReplacement(ctx context.Context, cfg config.Config, st *store.Store, args []string, in io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("request cancel-replacement", flag.ContinueOnError)
	fs.SetOutput(stderr)
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	dry := fs.Bool("dry-run", false, "show the plan only, change nothing")
	fs.Usage = func() {
		fmt.Fprintln(stderr, requestUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return errors.New("expected a request id and a grab id")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("invalid request id %q", fs.Arg(0))
	}
	grab, err := strconv.ParseInt(fs.Arg(1), 10, 64)
	if err != nil || grab <= 0 {
		return fmt.Errorf("invalid grab id %q", fs.Arg(1))
	}
	if _, err := st.Request(ctx, id); err != nil {
		return missingRequest(err, id)
	}
	svc, _, err := app.NewBareService(cfg, st, nil, nil)
	if err != nil {
		return err
	}
	plan, err := svc.PlanCancel(ctx, id, grab)
	if err != nil {
		return err
	}
	printPlan(stdout, view.CancelPlanText(plan))
	if *dry {
		return nil
	}
	if !*yes && !confirm(in, stdout, "Procedo? [s/N] ") {
		fmt.Fprintln(stdout, "Annullato, nulla è stato cambiato.")
		return nil
	}
	res, err := svc.CancelReplacement(ctx, id, grab, plan)
	if errors.Is(err, requests.ErrCancelChanged) {
		return fmt.Errorf("%w (rilancia il comando per vedere il piano nuovo)", err)
	}
	if err != nil {
		return err
	}
	for _, l := range view.CancelOutcomeText(res) {
		fmt.Fprintln(stdout, l)
	}
	return nil
}
