package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/firstrun"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

const settingsUsage = `usage:
  eminenza settings                    mostra le impostazioni e da dove vengono
  eminenza settings set NOME VALORE    salva un valore nel database (vince sull'ambiente)
  eminenza settings unset NOME         toglie il valore dal database (torna quello dell'ambiente)

Impostazioni: TORRENT_DOWNLOAD_KIB, TORRENT_UPLOAD_KIB, TORRENT_ENCRYPTION, TORRENT_BIND, TORRENT_DNS,
TORRENT_PORT, TORRENT_UPNP, TORRENT_UTP, TORRENT_MAX_CONNS, TORRENT_MAX_CONNS_PER_TORRENT, TORRENT_SEED_CONNS, TORRENT_MAX_ACTIVE,
SEED_RATIO_MIN, SEED_RATIO_MAX, MAX_RESOLUTION_MOVIES, MAX_RESOLUTION_TV, MAX_BITRATE, AUTO_UPGRADE, AUTO_UPGRADE_MIN_FREE_GB, AUTO_UPGRADE_INTERVAL_HOURS, TMDB_REGION,
DISCOVER_LANGUAGE, PLAYER, PLAYER_SPACE_GIB, FFMPEG_PATH, FFPROBE_PATH, UI_THEME, FLARESOLVERR_URL.
E quello che serve per partire: TMDB_READ_TOKEN, DOWNLOADER, INDEXERS, DOWNLOAD_DIR, MOVIES_DIR, TV_DIR; e BACKUP_DIR, la cartella delle copie. La chiave di TMDB
non si mostra mai; con «set TMDB_READ_TOKEN -» si legge dallo standard input, così non resta nella cronologia della shell.
Una cartella si cambia solo se nessun file resta indietro: Eminenza non li sposta.
Con il motore integrato TORRENT_BIND vuole TORRENT_DNS: per mettere un bind prima
TORRENT_DNS, poi TORRENT_BIND; per toglierlo prima TORRENT_BIND, poi TORRENT_DNS.
I valori valgono dal prossimo avvio di serve (il tema subito, l'indirizzo del solver dalla ricerca successiva). Il comando si può usare anche con
serve attivo: la pagina Impostazioni scrive la stessa tabella e vince l'ultima
scrittura. Una pagina già aperta salva solo i campi cambiati lì. Il comando non crea né aggiorna il database: se
manca o è di una versione precedente, avvia serve.`

// runSettings shows, sets and unsets the settings kept in the database. A
// value is checked before it is written, as serve checks it when it starts;
// unset reads no setting, so it also takes away one that is not valid.
func runSettings(args []string, stdout, stderr io.Writer) error {
	return settingsCommand(context.Background(), args, os.Getenv, stdout, stderr)
}

func settingsCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	usage := func(msg string) error {
		fmt.Fprintln(stderr, settingsUsage)
		return errors.New(msg)
	}
	switch {
	case len(args) == 0:
	case args[0] == "set" && len(args) == 3, args[0] == "unset" && len(args) == 2:
		if !slices.Contains(config.SavedKeys(), args[1]) {
			return usage(fmt.Sprintf("%s non è un'impostazione", args[1]))
		}
	default:
		return usage("argomenti non validi")
	}
	cfg, err := envAlone(getenv)
	if err != nil {
		return err
	}
	st, err := store.OpenExisting(store.DBPath(cfg.DataDir))
	if err != nil {
		return err
	}
	defer st.Close()
	// The defaults of a new installation, when it is one (app.ReadSetup).
	setup, serr := app.ReadSetup(ctx, app.Environment(getenv), st, false)
	if serr == nil {
		cfg = setup.Env
	}

	if len(args) > 0 && args[0] == "unset" {
		err := st.Tx(ctx, func(tx *store.Store) error {
			if err := changesNoFolder(ctx, tx, cfg, args[1], nil); err != nil {
				return err
			}
			return tx.UnsetSetting(ctx, args[1])
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s tolta dal database: vale quella dell'ambiente (%s), %s.\n", args[1], cfg.SettingValue(args[1]), countsFrom(args[1]))
		// unset reads no setting before it writes; what is left is told
		// when serve would not start with it (a bind left without its DNS).
		if values, err := st.Settings(ctx); err == nil {
			if now, err := app.CheckSettings(cfg, values); err != nil {
				fmt.Fprintf(stdout, "\nserve non parte con queste impostazioni: %v\nCorreggile con «eminenza settings set» o «eminenza settings unset».\n", err)
			} else if config.MovesTorrentPort(args[1]) && now.CheckTorrentPort() != nil {
				fmt.Fprintln(stdout, portIsWebNote)
			}
		}
		return nil
	}
	values, err := st.Settings(ctx)
	if err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "set" && slices.Contains(firstrun.Keys, args[1]) && config.IsSetup(args[1]) {
		if serr != nil {
			return serr
		}
		return setTried(ctx, setup, st, args[1], args[2], getenv, stdout)
	}
	if len(args) > 0 && args[0] == "set" {
		key := args[1]
		var v string
		// Read, checked and written in one transaction, as the page does: with
		// another value saved meanwhile each would be right alone, and serve
		// would not start with the two.
		err := st.Tx(ctx, func(tx *store.Store) error {
			now, err := tx.Settings(ctx)
			if err != nil {
				return err
			}
			next := maps.Clone(now)
			next[key] = strings.TrimSpace(args[2])
			if key == "UI_THEME" { // the check of the whole never refuses a theme
				if _, err := cfg.SettingAlone(key, next[key]); err != nil {
					return err
				}
			}
			checked, err := app.CheckSettings(cfg, next)
			if err != nil {
				return err
			}
			if config.MovesTorrentPort(key) {
				if err := checked.CheckTorrentPort(); err != nil {
					return err
				}
			}
			v = checked.SettingValue(key)
			if err := changesNoFolder(ctx, tx, cfg, key, &v); err != nil {
				return err
			}
			if err := app.CheckPrograms(cfg, map[string]string{key: v}); err != nil {
				return err
			}
			return tx.SetSetting(ctx, key, v)
		})
		if errors.Is(err, config.ErrBindNeedsDNS) {
			return fmt.Errorf("%w\nprima «eminenza settings set TORRENT_DNS …» (il DNS raggiungibile dal bind), poi TORRENT_BIND; per togliere il bind, prima TORRENT_BIND", err)
		}
		if errors.Is(err, config.ErrPortIsWeb) && key == "TORRENT_BIND" {
			return fmt.Errorf("%w\ncon questo TORRENT_BIND la porta dei peer sarebbe quella della pagina web: cambia prima TORRENT_PORT", err)
		}
		if errors.Is(err, config.ErrPortIsWeb) {
			return fmt.Errorf("%w\nla porta dei peer non può essere quella della pagina web: scegline un'altra", err)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s = %s salvata nel database, %s.\n", key, v, countsFrom(key))
		return nil
	}
	printSettings(stdout, cfg, values, getenv)
	return nil
}

// setTried saves a folder or the key as the page of the first start does: tried
// first, and refused with the same words.
func setTried(ctx context.Context, setup app.Setup, st *store.Store, key, v string, getenv func(string) string, stdout io.Writer) error {
	if key == config.TMDBKey && v == "-" {
		b, err := io.ReadAll(io.LimitReader(stdin, 8192))
		if err != nil {
			return fmt.Errorf("read the key: %w", err)
		}
		v = string(b)
	}
	if strings.TrimSpace(v) == "" {
		return fmt.Errorf("%s: valore vuoto (per toglierla dal database: eminenza settings unset %s)", key, key)
	}
	f := app.NewFirstRun(setup, app.Environment(getenv), st, nil, false)
	f.New, f.TMDBURL, f.Partial = false, tmdbBaseURL, true
	saved, err := f.Save(ctx, map[string]string{key: v})
	if err != nil {
		return err
	}
	if why, ok := saved.Fields[key]; ok {
		return fmt.Errorf("%s: %s", key, why)
	}
	for k, why := range saved.Fields {
		return fmt.Errorf("%s: %s", k, why)
	}
	fmt.Fprintf(stdout, "%s salvata nel database, %s.\n", key, countsFrom(key))
	return nil
}

// changesNoFolder refuses a value of config.SetupKeys (nil: taken away from the
// database) that would leave files behind (firstrun.Stranded). The values are
// taken one by one: another that is not valid does not matter here.
func changesNoFolder(ctx context.Context, tx *store.Store, env config.Config, key string, v *string) error {
	if !config.IsSetup(key) || key == config.TMDBKey {
		return nil
	}
	values, err := tx.Settings(ctx)
	if err != nil {
		return err
	}
	places := func() config.Config {
		c := env
		for _, k := range config.SetupKeys {
			if dv, ok := values[k]; ok {
				if one, err := c.WithSettings(map[string]string{k: dv}); err == nil {
					c = one
				}
			}
		}
		return c
	}
	before := places()
	if delete(values, key); v != nil {
		values[key] = *v
	}
	return firstrun.Stranded(ctx, tx, before, places())
}

// countsFrom is when serve has a value saved here: it reads the theme for
// every page, and the address of the solver for every search.
func countsFrom(key string) string {
	if key == "UI_THEME" {
		return "dalla prossima pagina"
	}
	if key == config.SolverKey {
		return "dalla prossima ricerca"
	}
	if key == config.BackupDirKey {
		return "subito: serve la guarda ogni minuto"
	}
	return "dal prossimo avvio di serve"
}

// printSettings writes each setting with its value and where it comes from.
// With a value of the database that is not valid, it says so: serve would
// not start.
func printSettings(w io.Writer, env config.Config, values map[string]string, getenv func(string) string) {
	inForce, checkErr := app.CheckSettings(env, values)
	for _, k := range config.SavedKeys() {
		v, from := env.SettingValue(k), "predefinito"
		if strings.TrimSpace(getenv(k)) != "" {
			from = "ambiente"
		}
		if dv, ok := values[k]; ok {
			v, from = dv, "database"
			// The value alone; a bind without its DNS is a fault of the
			// two together, told below with the rest.
			if _, err := env.WithSettings(map[string]string{k: dv}); err != nil && !errors.Is(err, config.ErrBindNeedsDNS) {
				from = "database, NON VALIDO"
			}
			if k == config.SolverKey {
				v = view.SafeURL(dv)
			}
			if k == config.TMDBKey {
				v = config.Shown(values)[k]
			}
			if k == "UI_THEME" {
				if _, err := env.SettingAlone(k, dv); err != nil {
					from = "database, sconosciuto: vale " + env.ThemeWith(values)
				}
			}
		}
		fmt.Fprintf(w, "%-29s %-12s (%s)\n", k, v, from)
	}
	if checkErr != nil {
		fmt.Fprintf(w, "\nserve non parte con queste impostazioni: %v\nCorreggile con «eminenza settings set» o «eminenza settings unset».\n", checkErr)
	} else if inForce.CheckTorrentPort() != nil {
		fmt.Fprintln(w, "\n"+portIsWebNote)
	}
}

// portIsWebNote: serve starts, the engine does not.
const portIsWebNote = "TORRENT_PORT è la porta della pagina web (LISTEN_ADDR): serve parte, ma il motore torrent resta fermo finché non la cambi."
