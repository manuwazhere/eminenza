package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// settingsEnv is an environment with the database in a folder of the test.
func settingsEnv(t *testing.T, more map[string]string) (func(string) string, string) {
	dir := migratedDir(t)
	env := map[string]string{"DATA_DIR": dir}
	maps.Copy(env, more)
	return func(k string) string { return env[k] }, filepath.Join(dir, "eminenza.db")
}

func settingsRun(t *testing.T, getenv func(string) string, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := settingsCommand(context.Background(), args, getenv, &out, &errOut)
	return out.String() + errOut.String(), err
}

func dbSettings(t *testing.T, path string) map[string]string {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v, err := st.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// set writes a value, checked and written as the environment has it; the
// list shows each setting with where it comes from; unset gives the one of
// the environment back.
func TestSettingsSetShowUnset(t *testing.T) {
	getenv, db := settingsEnv(t, map[string]string{"TORRENT_UPLOAD_KIB": "200"})
	out, err := settingsRun(t, getenv, "set", "SEED_RATIO_MIN", "1,5")
	if err != nil || !strings.Contains(out, "SEED_RATIO_MIN = 1.5 salvata nel database") {
		t.Fatalf("set = %q, %v", out, err)
	}
	if _, err := settingsRun(t, getenv, "set", "TORRENT_ENCRYPTION", "REQUIRE"); err != nil {
		t.Fatal(err)
	}
	if got := dbSettings(t, db); !maps.Equal(got, map[string]string{"SEED_RATIO_MIN": "1.5", "TORRENT_ENCRYPTION": "require"}) {
		t.Errorf("database = %v", got)
	}
	out, err = settingsRun(t, getenv)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"SEED_RATIO_MIN                1.5          (database)",
		"TORRENT_ENCRYPTION            require      (database)",
		"TORRENT_UPLOAD_KIB            200          (ambiente)",
		"SEED_RATIO_MAX                0            (predefinito)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("list has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "serve non parte") {
		t.Errorf("valid settings told as not valid:\n%s", out)
	}
	out, err = settingsRun(t, getenv, "unset", "TORRENT_ENCRYPTION")
	if err != nil || !strings.Contains(out, "vale quella dell'ambiente (prefer)") {
		t.Errorf("unset = %q, %v", out, err)
	}
	if got := dbSettings(t, db); !maps.Equal(got, map[string]string{"SEED_RATIO_MIN": "1.5"}) {
		t.Errorf("database after unset = %v", got)
	}
}

// set refuses a value that is not valid before it writes it, with the
// message serve stops with; also a maximum not above the minimum of the
// environment, and a name that is not a setting.
// Two commands at once, each with a value that is right alone: one of them is
// refused, and what is left is what serve starts with (review of message 548,
// 6).
func TestTwoSettingsSetAtOnceLeaveWhatServeTakes(t *testing.T) {
	getenv, db := settingsEnv(t, nil)
	cfg, err := config.Load(getenv)
	if err != nil {
		t.Fatal(err)
	}
	for round := range 40 {
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, c := range [][2]string{{"SEED_RATIO_MIN", "3"}, {"SEED_RATIO_MAX", "2"}} {
			wg.Go(func() {
				var out bytes.Buffer
				errs[i] = settingsCommand(context.Background(), []string{"set", c[0], c[1]}, getenv, &out, &out)
			})
		}
		wg.Wait()
		values := dbSettings(t, db)
		if _, err := app.CheckSettings(cfg, values); err != nil || (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("round %d: %v in the database (%v), errors %v; want one of the two refused", round, values, err, errs)
		}
		for k := range values {
			if _, err := settingsRun(t, getenv, "unset", k); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestSettingsSetRefuses(t *testing.T) {
	getenv, db := settingsEnv(t, map[string]string{"SEED_RATIO_MIN": "2"})
	cfg, err := config.Load(getenv)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"SEED_RATIO_MIN", "0.5"}, {"SEED_RATIO_MAX", "1.5"}, {"TORRENT_DOWNLOAD_KIB", "tanto"}} {
		_, err := settingsRun(t, getenv, "set", c[0], c[1])
		_, serveErr := app.CheckSettings(cfg, map[string]string{c[0]: c[1]})
		if err == nil || serveErr == nil || err.Error() != serveErr.Error() {
			t.Errorf("set %s %s = %v; want the message of serve: %v", c[0], c[1], err, serveErr)
		}
	}
	if got := dbSettings(t, db); len(got) != 0 {
		t.Errorf("database after refused sets = %v, want empty", got)
	}
	if _, err := settingsRun(t, getenv, "set", "DATA_DIR", "/d"); err == nil || !strings.Contains(err.Error(), "DATA_DIR non è un'impostazione") {
		t.Errorf("set of a variable that is not a setting: %v", err)
	}
	for _, args := range [][]string{{"set", "SEED_RATIO_MIN"}, {"unset"}, {"get", "SEED_RATIO_MIN"}} {
		if _, err := settingsRun(t, getenv, args...); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}

// A value not valid in the database (written by hand): the list says so
// and that serve would not start, and unset takes it away without reading
// the settings.
func TestSettingsUnsetNotValid(t *testing.T) {
	getenv, db := settingsEnv(t, nil)
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	st.SetSetting(context.Background(), "SEED_RATIO_MIN", "0.5")
	st.Close()
	out, err := settingsRun(t, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "SEED_RATIO_MIN                0.5          (database, NON VALIDO)") || !strings.Contains(out, "serve non parte con queste impostazioni: the settings of the database: invalid settings: SEED_RATIO_MIN") {
		t.Errorf("list with a value not valid:\n%s", out)
	}
	if out, err := settingsRun(t, getenv, "unset", "SEED_RATIO_MIN"); err != nil {
		t.Errorf("unset of a value not valid = %q, %v", out, err)
	}
	if got := dbSettings(t, db); len(got) != 0 {
		t.Errorf("database after unset = %v", got)
	}
}

// The three settings of the automatic upgrades from the command: set writes
// them as the environment has them, the list shows them with where they come
// from (the long names stay on their line), and a value serve would refuse
// is refused with the message of serve.
func TestSettingsAutoUpgrade(t *testing.T) {
	getenv, db := settingsEnv(t, map[string]string{"AUTO_UPGRADE_MIN_FREE_GB": "30"})
	if out, err := settingsRun(t, getenv, "set", "AUTO_UPGRADE", "ON"); err != nil || !strings.Contains(out, "AUTO_UPGRADE = on salvata nel database") {
		t.Fatalf("set = %q, %v", out, err)
	}
	if _, err := settingsRun(t, getenv, "set", "AUTO_UPGRADE_INTERVAL_HOURS", "48"); err != nil {
		t.Fatal(err)
	}
	if got := dbSettings(t, db); !maps.Equal(got, map[string]string{"AUTO_UPGRADE": "on", "AUTO_UPGRADE_INTERVAL_HOURS": "48"}) {
		t.Errorf("database = %v", got)
	}
	out, err := settingsRun(t, getenv)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"AUTO_UPGRADE                  on           (database)",
		"AUTO_UPGRADE_MIN_FREE_GB      30           (ambiente)",
		"AUTO_UPGRADE_INTERVAL_HOURS   48           (database)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("list has no %q:\n%s", want, out)
		}
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"AUTO_UPGRADE", "true"}, {"AUTO_UPGRADE_MIN_FREE_GB", "-1"}, {"AUTO_UPGRADE_INTERVAL_HOURS", "23"}} {
		_, err := settingsRun(t, getenv, "set", c[0], c[1])
		_, serveErr := app.CheckSettings(cfg, map[string]string{c[0]: c[1]})
		if err == nil || serveErr == nil || err.Error() != serveErr.Error() {
			t.Errorf("set %s %s = %v; want the message of serve: %v", c[0], c[1], err, serveErr)
		}
	}
	if out, err := settingsRun(t, getenv, "unset", "AUTO_UPGRADE"); err != nil || !strings.Contains(out, "vale quella dell'ambiente (off)") {
		t.Errorf("unset = %q, %v", out, err)
	}
	if got := dbSettings(t, db); !maps.Equal(got, map[string]string{"AUTO_UPGRADE_INTERVAL_HOURS": "48"}) {
		t.Errorf("database after unset = %v", got)
	}
	if out, _ := settingsRun(t, getenv, "set"); !strings.Contains(out, "AUTO_UPGRADE_INTERVAL_HOURS") {
		t.Errorf("the usage does not name the settings of the library:\n%s", out)
	}
}

// eminenza schedule reads the settings of the database as serve does: a
// value saved that serve would refuse stops the command too, with a dry run
// as without.
func TestScheduleReadsTheSettingsOfTheDatabase(t *testing.T) {
	for _, dry := range []bool{true, false} {
		dir := migratedDir(t)
		t.Setenv("DATA_DIR", dir)
		t.Setenv("TMDB_READ_TOKEN", "")
		st, err := store.Open(filepath.Join(dir, "eminenza.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetSetting(context.Background(), "AUTO_UPGRADE_INTERVAL_HOURS", "5"); err != nil {
			t.Fatal(err)
		}
		st.Close()
		args := []string{}
		if dry {
			args = append(args, "-dry-run")
		}
		var out bytes.Buffer
		err = runSchedule(args, &out, &out)
		if err == nil || !strings.Contains(err.Error(), "AUTO_UPGRADE_INTERVAL_HOURS") || !strings.Contains(err.Error(), "the settings of the database") {
			t.Errorf("dry run %v with an interval of 5 hours saved: %v, want the refusal of serve", dry, err)
		}
	}
}

// With the embedded engine a bind needs its DNS, one key at a time: set
// TORRENT_BIND before TORRENT_DNS is refused (nothing written) and says the
// order; after TORRENT_DNS it is saved, and the list shows the two. An unset
// that leaves the bind without its DNS is done (unset reads nothing) and
// says that serve would not start.
func TestSettingsBindNeedsDNS(t *testing.T) {
	getenv, db := settingsEnv(t, map[string]string{"DOWNLOADER": "embedded", "DOWNLOAD_DIR": "/dl"})
	_, err := settingsRun(t, getenv, "set", "TORRENT_BIND", "wg0")
	if !errors.Is(err, config.ErrBindNeedsDNS) || !strings.Contains(err.Error(), "prima «eminenza settings set TORRENT_DNS …»") {
		t.Fatalf("set TORRENT_BIND without TORRENT_DNS = %v", err)
	}
	if got := dbSettings(t, db); len(got) != 0 {
		t.Errorf("database after the refused set = %v, want empty", got)
	}
	if _, err := settingsRun(t, getenv, "set", "TORRENT_DNS", "10.128.0.1"); err != nil {
		t.Fatal(err)
	}
	out, err := settingsRun(t, getenv, "set", "TORRENT_BIND", "wg0")
	if err != nil || !strings.Contains(out, "TORRENT_BIND = wg0 salvata nel database") {
		t.Fatalf("set TORRENT_BIND after TORRENT_DNS = %q, %v", out, err)
	}
	if got := dbSettings(t, db); !maps.Equal(got, map[string]string{"TORRENT_BIND": "wg0", "TORRENT_DNS": "10.128.0.1"}) {
		t.Errorf("database = %v", got)
	}
	out, err = settingsRun(t, getenv)
	if err != nil || !strings.Contains(out, "TORRENT_BIND                  wg0          (database)") || !strings.Contains(out, "TORRENT_DNS                   10.128.0.1   (database)") {
		t.Errorf("list = %q, %v", out, err)
	}
	if _, err := settingsRun(t, getenv, "set", "TORRENT_DNS", ""); !errors.Is(err, config.ErrBindNeedsDNS) {
		t.Errorf("set TORRENT_DNS empty under the bind = %v, want ErrBindNeedsDNS", err)
	}
	out, err = settingsRun(t, getenv, "unset", "TORRENT_DNS")
	if err != nil || !strings.Contains(out, "serve non parte con queste impostazioni") || !strings.Contains(out, "TORRENT_BIND needs TORRENT_DNS") {
		t.Errorf("unset TORRENT_DNS under the bind = %q, %v", out, err)
	}
	out, err = settingsRun(t, getenv, "unset", "TORRENT_BIND")
	if err != nil || strings.Contains(out, "serve non parte") {
		t.Errorf("unset TORRENT_BIND = %q, %v", out, err)
	}
}

// The port of the web interface is refused by «settings set»; one that is
// there already is told, and does not stop the other settings.
func TestSettingsSetPortOfTheWebInterface(t *testing.T) {
	dir := t.TempDir()
	path := store.DBPath(dir)
	dbSettings(t, path) // makes the database
	environ := map[string]string{"DATA_DIR": dir, "LISTEN_ADDR": "127.0.0.1:9797"}
	getenv := func(k string) string { return environ[k] }
	if _, err := settingsRun(t, getenv, "set", "TORRENT_PORT", "9797"); !errors.Is(err, config.ErrPortIsWeb) {
		t.Fatalf("the port of the web interface: %v", err)
	}
	if _, err := settingsRun(t, getenv, "set", "TORRENT_PORT", "36001"); err != nil {
		t.Fatal(err)
	}
	environ["LISTEN_ADDR"] = ":36001"
	if _, err := settingsRun(t, getenv, "set", "TORRENT_UPNP", "1"); err != nil {
		t.Fatal(err)
	}
	out, err := settingsRun(t, getenv)
	if err != nil || !strings.Contains(out, portIsWebNote) || strings.Contains(out, "serve non parte") {
		t.Errorf("settings: %v\n%s", err, out)
	}
	if v := dbSettings(t, path); v["TORRENT_PORT"] != "36001" || v["TORRENT_UPNP"] != "true" {
		t.Errorf("saved = %v", v)
	}
}

// An interface of its own makes the port of the web interface good; it cannot
// then be taken away with «set» before the port, and «unset» tells it.
func TestSettingsPortAndInterfaceTogether(t *testing.T) {
	dir := t.TempDir()
	path := store.DBPath(dir)
	dbSettings(t, path) // makes the database
	environ := map[string]string{"DATA_DIR": dir, "LISTEN_ADDR": "127.0.0.1:9797"}
	getenv := func(k string) string { return environ[k] }
	for _, kv := range [][2]string{{"TORRENT_DNS", "192.0.2.1"}, {"TORRENT_BIND", "192.0.2.7"}, {"TORRENT_PORT", "9797"}} {
		if out, err := settingsRun(t, getenv, "set", kv[0], kv[1]); err != nil {
			t.Fatalf("set %v: %v\n%s", kv, err, out)
		}
	}
	if _, err := settingsRun(t, getenv, "set", "TORRENT_BIND", ""); !errors.Is(err, config.ErrPortIsWeb) || !strings.Contains(err.Error(), "cambia prima TORRENT_PORT") {
		t.Errorf("the interface taken away: %v", err)
	}
	if _, err := settingsRun(t, getenv, "set", "TORRENT_SEED_CONNS", "10001"); err == nil || !strings.Contains(err.Error(), "from 1 to 10000") {
		t.Errorf("too many connections: %v", err)
	}
	out, err := settingsRun(t, getenv, "unset", "TORRENT_BIND")
	if err != nil || !strings.Contains(out, portIsWebNote) {
		t.Errorf("unset TORRENT_BIND: %v\n%s", err, out)
	}
}

// The Status page says that the port is taken, and that the engine tries
// again.
func TestStatusPageWithThePortTaken(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	cfg := config.Config{
		Downloader: config.DownloaderEmbedded, DownloadDir: t.TempDir(), TorrentStateDir: filepath.Join(t.TempDir(), "state"),
		TorrentBind: "127.0.0.1", TorrentDNS: "127.0.0.1:1", TorrentEncryption: config.EncryptionPrefer, TorrentMaxConnsPerOne: 50, TorrentPort: port,
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dl, closeDL, err := app.OpenDownloader(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDL()
	want := fmt.Sprintf("Motore torrent non avviato: la porta %d è già occupata da un altro programma. Riprova da solo ogni mezzo minuto; se non basta, cambiala in Impostazioni e riavvia.", port)
	for _, c := range webChecks(cfg, nil, dl, nil, nil) {
		if c.Name != "Motore torrent" {
			continue
		}
		_, err := c.Run(context.Background())
		if msg, ok := svcerr.Message(err); !ok || msg != want {
			t.Errorf("status = %q (%v), want %q", msg, err, want)
		}
		return
	}
	t.Fatal("no line of the engine")
}

// UI_THEME: one that is not there is refused before it is saved; found in the
// database (of a later version) it is told, and serve starts all the same.
func TestSettingsTheme(t *testing.T) {
	getenv, db := settingsEnv(t, nil)
	if out, err := settingsRun(t, getenv, "set", "UI_THEME", "Prugna"); err != nil || !strings.Contains(out, "UI_THEME = prugna salvata nel database, dalla prossima pagina.") {
		t.Fatalf("set = %q, %v", out, err)
	}
	if _, err := settingsRun(t, getenv, "set", "UI_THEME", "fucsia"); err == nil || !strings.Contains(err.Error(), "UI_THEME") || dbSettings(t, db)["UI_THEME"] != "prugna" {
		t.Errorf("an unknown theme: %v", err)
	}
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(t.Context(), "UI_THEME", "fucsia"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	out, err := settingsRun(t, getenv)
	if err != nil || !strings.Contains(out, "(database, sconosciuto: vale blu-notte)") || strings.Contains(out, "serve non parte") {
		t.Errorf("list = %q, %v", out, err)
	}
}

// FLARESOLVERR_URL from the command line: tidied, refused without saying a
// password, empty saved as none, removed for the one of the environment.
func TestSettingsSolver(t *testing.T) {
	getenv, db := settingsEnv(t, map[string]string{"FLARESOLVERR_URL": "http://u:segreto@192.0.2.4:8191"})
	out, err := settingsRun(t, getenv, "set", "FLARESOLVERR_URL", " http://192.0.2.5:8191/ ")
	if err != nil || !strings.Contains(out, "FLARESOLVERR_URL = http://192.0.2.5:8191 salvata nel database, dalla prossima ricerca.") {
		t.Fatalf("set = %q, %v", out, err)
	}
	if out, err := settingsRun(t, getenv, "set", "FLARESOLVERR_URL", "http://u:segreto@192.0.2.6"); err == nil || strings.Contains(out+err.Error(), "segreto") || dbSettings(t, db)["FLARESOLVERR_URL"] != "http://192.0.2.5:8191" {
		t.Errorf("with a password: %q, %v", out, err)
	}
	if _, err := settingsRun(t, getenv, "set", "FLARESOLVERR_URL", ""); err != nil {
		t.Fatal(err)
	}
	if v, ok := dbSettings(t, db)["FLARESOLVERR_URL"]; !ok || v != "" {
		t.Errorf("none saved as %q, %v", v, ok)
	}
	out, err = settingsRun(t, getenv, "unset", "FLARESOLVERR_URL")
	if err != nil || !strings.Contains(out, "vale quella dell'ambiente (http://192.0.2.4:8191), dalla prossima ricerca.") {
		t.Errorf("unset = %q, %v", out, err)
	}
	if out, _ = settingsRun(t, getenv); strings.Contains(out, "segreto") || !strings.Contains(out, "http://192.0.2.4:8191 (ambiente)") {
		t.Errorf("list = %q", out)
	}
}
