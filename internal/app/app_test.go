package app

import (
	"context"
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// The web form and request add-torrent never fetch from qBittorrent or
// FlareSolverr. The addresses are TEST-NET: nothing real answers there.
func TestSourceOptionsRefuseTheServices(t *testing.T) {
	t.Parallel()
	cfg := config.Config{QBTURL: "http://192.0.2.20:8080", FlareSolverrURL: "http://192.0.2.20:8191", ProwlarrURL: "http://192.0.2.30:9696"}
	opts := SourceOptions(cfg, nil)
	if opts.Prowlarr != cfg.ProwlarrURL {
		t.Errorf("prowlarr = %q", opts.Prowlarr)
	}
	for _, link := range []string{cfg.QBTURL + "/api/v2/app/version", cfg.FlareSolverrURL + "/v1"} {
		if _, err := indexer.FetchSource(context.Background(), opts, link); err == nil {
			t.Errorf("%s fetched", link)
		}
	}
}

// The address of the solver saved in the settings is refused at once, with the
// one of the environment under it; also with the configuration of a serve that
// started with another.
func TestSourceOptionsRefuseTheSolverSaved(t *testing.T) {
	t.Parallel()
	env := config.Config{QBTURL: "http://192.0.2.20:8080", FlareSolverrURL: "http://192.0.2.20:8191"}
	started, err := env.WithSettings(map[string]string{config.SolverKey: "http://192.0.2.21:8191"})
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []config.Config{env, started} {
		got := SourceOptions(cfg, map[string]string{config.SolverKey: "http://192.0.2.22:8191"}).Services
		if !slices.Contains(got, "http://192.0.2.22:8191") || !slices.Contains(got, env.FlareSolverrURL) || !slices.Contains(got, env.QBTURL) {
			t.Errorf("services = %v", got)
		}
		if got := SourceOptions(cfg, nil).Services; !slices.Contains(got, env.FlareSolverrURL) || slices.Contains(got, "http://192.0.2.21:8191") {
			t.Errorf("services with nothing saved = %v", got)
		}
	}
}
