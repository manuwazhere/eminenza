package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/player/tools"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Settings keeps the settings of the Settings page in the database and
// applies those that can be at once to the engine. The database wins over
// the environment (the rule of eminenza settings): Env is the configuration
// of the environment alone, which the page shows as the origin of a value
// and falls back to when a setting is removed.
type Settings struct {
	Env    config.Config
	Store  *store.Store
	Engine download.Controller // nil with qBittorrent: nothing to apply
}

// NewSettings is the backend of the Settings page of serve; env is the
// configuration of the environment, before the settings of the database.
func NewSettings(env config.Config, st *store.Store, d download.Downloader) *Settings {
	s := &Settings{Env: env, Store: st}
	if c, ok := d.(download.Controller); ok {
		s.Engine = c
	}
	return s
}

// Environment is the configuration of the environment alone.
func (s *Settings) Environment() config.Config { return s.Env }

// InUse is what is in use now: start, the configuration serve started with, and
// over it what the engine took since (ApplySettings), as the engine has it. With
// the engine down there is only start: the engine starts from there.
func (s *Settings) InUse(start config.Config) config.Config {
	if s.Engine == nil || s.EngineDown() != "" {
		return start
	}
	start.TorrentDownloadLimit, start.TorrentUploadLimit = s.Engine.RateLimits()
	start.SeedRatioMin, start.SeedRatioMax = s.Engine.SeedRatios()
	start.TorrentMaxActive = s.Engine.MaxActive()
	return start
}

// Settings returns the settings of the database.
func (s *Settings) Settings(ctx context.Context) (map[string]string, error) {
	return s.Store.Settings(ctx)
}

// CheckPrograms refuses the paths of ffmpeg and ffprobe in the folders of the
// downloads, of the library and of the data, before they are saved. At the
// start it is NewPlayer that does not use them: a link made later must not
// keep serve from starting.
func CheckPrograms(cfg config.Config, set map[string]string) error {
	for _, k := range []string{"FFMPEG_PATH", "FFPROBE_PATH"} {
		if v := set[k]; v != "" && tools.Inside(v, cfg.OthersFolders()) {
			return fmt.Errorf("%s: %s is in the downloads, in the library or in DATA_DIR, and no program is run from there", k, v)
		}
	}
	return nil
}

// SaveSettings writes and removes settings in one transaction, after
// checking the whole of them as serve checks them at the start
// (CheckSettings): a set of values serve would refuse is never written.
func (s *Settings) SaveSettings(ctx context.Context, set map[string]string, unset []string) error {
	if err := CheckPrograms(s.Env, set); err != nil {
		return err
	}
	return s.Store.Tx(ctx, func(tx *store.Store) error {
		values, err := tx.Settings(ctx)
		if err != nil {
			return err
		}
		next := maps.Clone(values)
		if next == nil {
			next = map[string]string{}
		}
		maps.Copy(next, set)
		for _, k := range unset {
			delete(next, k)
		}
		for k := range next {
			if !config.IsSaved(k) {
				return fmt.Errorf("unknown setting %s", k)
			}
		}
		cfg, err := CheckSettings(s.Env, next)
		if err != nil {
			return err
		}
		// Only when the save touches it: a port saved before LISTEN_ADDR
		// changed must not refuse the other settings.
		if slices.ContainsFunc(slices.AppendSeq(slices.Clone(unset), maps.Keys(set)), config.MovesTorrentPort) {
			if err := cfg.CheckTorrentPort(); err != nil {
				return err
			}
		}
		for _, k := range config.SettingKeys {
			if v, ok := set[k]; ok {
				if err := tx.SetSetting(ctx, k, v); err != nil {
					return err
				}
			}
		}
		for _, k := range unset {
			if err := tx.UnsetSetting(ctx, k); err != nil {
				return err
			}
		}
		return nil
	})
}

// EngineDown is why the embedded engine does not run, as the person reads it
// (EngineDownMessage); empty when it runs, or with qBittorrent. It asks
// nothing: the engine has the answer ready.
func (s *Settings) EngineDown() string {
	e, ok := s.Engine.(interface{ Down() error })
	if !ok {
		return ""
	}
	msg, _ := EngineDownMessage(e.Down())
	return msg
}

// DNS are the servers the engine that runs asks for the names, and whether they
// are those of the system; none with the engine down, or with qBittorrent.
func (s *Settings) DNS(ctx context.Context) (servers []string, system bool) {
	e, ok := s.Engine.(interface {
		DNS(context.Context) ([]string, bool)
	})
	if !ok {
		return nil, false
	}
	return e.DNS(ctx)
}

// ApplySettings applies at once, to the engine, the settings that can be:
// the speed limits, the seeding ratios and the queue, from cfg (the
// environment with the settings saved). The encryption waits for the next
// start. Nothing to apply without the engine. An error leaves the values
// saved: they are in force from the next start.
func (s *Settings) ApplySettings(ctx context.Context, cfg config.Config) error {
	if s.Engine == nil {
		return nil
	}
	var errs []error
	if err := s.Engine.SetRateLimits(ctx, cfg.TorrentDownloadLimit, cfg.TorrentUploadLimit); err != nil {
		errs = append(errs, fmt.Errorf("speed limits: %w", err))
	}
	if err := s.Engine.SetSeedRatios(ctx, cfg.SeedRatioMin, cfg.SeedRatioMax); err != nil {
		errs = append(errs, fmt.Errorf("seeding ratios: %w", err))
	}
	if err := s.Engine.SetMaxActive(ctx, cfg.TorrentMaxActive); err != nil {
		errs = append(errs, fmt.Errorf("downloads at once: %w", err))
	}
	return errors.Join(errs...)
}
