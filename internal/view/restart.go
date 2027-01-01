package view

import (
	"fmt"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

// The restart asked from the Settings page (message 682, 4).

// ofEngine tells the settings that only the embedded engine reads.
func ofEngine(key string) bool {
	return strings.HasPrefix(key, "TORRENT_") || strings.HasPrefix(key, "SEED_RATIO_")
}

// settingName is the name of a setting inside a sentence.
func settingName(key string) string {
	l := settingInfos[key].Label
	if n, ok := setupNames[key]; ok {
		l = n
	}
	return strings.ToLower(l[:1]) + l[1:]
}

// setupNames are the names of config.SetupKeys, which are not fields of the form.
var setupNames = map[string]string{config.TMDBKey: "Chiave di TMDB", config.DownloaderKey: "Programma dei download", config.IndexersKey: "Indexer usati",
	config.DownloadDirKey: "Cartella dei download", config.MoviesDirKey: "Cartella dei film", config.TVDirKey: "Cartella delle serie", config.BackupDirKey: "Cartella delle copie"}

// liveSetup are those of them that serve reads at each use: none waits for a restart.
var liveSetup = map[string]bool{config.BackupDirKey: true}

// SettingNames is the list of the names of the settings of keys.
func SettingNames(keys []string) string {
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = settingName(k)
	}
	return strings.Join(names, ", ")
}

// SettingsWaiting are the settings whose saved value is not the one in use,
// and that a restart puts in use. Nobody remembers them: they are the
// difference between the two, whoever wrote the saved ones. Those read at each
// use never wait; those of the engine only when there is one.
func SettingsWaiting(saved, inUse config.Config) []string {
	var out []string
	for _, k := range config.SavedKeys() {
		if ofEngine(k) && saved.Downloader != config.DownloaderEmbedded || !ofEngine(k) && settingInfos[k].Live || liveSetup[k] {
			continue
		}
		if saved.SavedValue(k) != inUse.SavedValue(k) {
			out = append(out, k)
		}
	}
	return out
}

// NextPort is the port found on the router while the engine runs on another,
// that a restart puts in use with the settings saved; 0 when there is none.
func NextPort(st upnp.Status, saved config.Config) int {
	if saved.Downloader != config.DownloaderEmbedded || !saved.TorrentUPnP || saved.TorrentBind != "" || saved.TorrentPort != 0 {
		return 0
	}
	return st.Next
}

// WaitingNames is what waits for the restart: the settings of keys and port,
// from NextPort.
func WaitingNames(keys []string, port int) string {
	var next string
	if port != 0 {
		next = fmt.Sprintf("la porta %d trovata sul router", port)
	}
	return JoinNonEmpty(", ", SettingNames(keys), next)
}

// SettingsInUse are the settings saved as they are in use now.
func SettingsInUse(saved, inUse config.Config) map[string]bool {
	out := map[string]bool{}
	for _, k := range config.SavedKeys() {
		if saved.SavedValue(k) == inUse.SavedValue(k) {
			out[k] = true
		}
	}
	return out
}

// RestartInput is what the page of the restart knows. A part that could not be
// read says so, and stops nothing.
type RestartInput struct {
	Waiting []string // SettingsWaiting
	Port    int      // NextPort
	// Unread: the settings could not be read. Refused: the saved ones are not
	// good, and the start would stop on them.
	Unread, Refused bool
	// Typed are the settings written in the page and not saved, as its script
	// says: without it nobody knows.
	Typed []string

	Embedded   bool   // the engine is ours
	EngineDown string // why it does not run
	Torrents   []DownloadItem
	Counted    bool // Torrents were read

	Player *PlayerStatus // nil: there is no player

	Searches, Imports int
	Now               time.Time
}

// RestartLines are what a restart does and stops, a sentence each.
func RestartLines(in RestartInput) []string {
	var out []string
	switch {
	case in.Unread:
		out = append(out, "Non si riesce a leggere quali impostazioni aspettano il riavvio.")
	case in.Refused:
		out = append(out, "Attenzione: le impostazioni salvate non vanno bene insieme, e con queste Eminenza non riparte. Correggile prima di riavviare.")
	case len(in.Waiting) == 0 && in.Port != 0, len(in.Waiting) == 1 && in.Port == 0:
		out = append(out, "Entra in uso: "+WaitingNames(in.Waiting, in.Port)+".")
	case len(in.Waiting) > 0:
		out = append(out, "Entrano in uso: "+WaitingNames(in.Waiting, in.Port)+".")
	default:
		out = append(out, "Nessuna impostazione aspetta il riavvio.")
	}
	if len(in.Typed) > 0 {
		out = append(out, "Valori scritti e non salvati: "+SettingNames(in.Typed)+". Il riavvio li perde: per tenerli torna indietro e premi «Salva».")
	}
	out = append(out, restartTorrents(in))
	if in.Player != nil {
		out = append(out, restartFilms(in.Player.Watching))
	}
	switch {
	case in.Searches > 0 && in.Imports > 0:
		out = append(out, "Ci sono una ricerca e un import in corso: si interrompono. L'import e le ricerche automatiche riprendono dopo il riavvio, una ricerca fatta a mano va rifatta.")
	case in.Searches > 0:
		out = append(out, "C'è una ricerca in corso: si interrompe. Quelle automatiche riprendono dopo il riavvio, una fatta a mano va rifatta.")
	case in.Imports > 0:
		out = append(out, "C'è un import in corso: si interrompe e riprende dopo il riavvio.")
	default:
		out = append(out, "Nessuna ricerca e nessun import in corso.")
	}
	return out
}

func restartTorrents(in RestartInput) string {
	switch {
	case !in.Embedded:
		return "I torrent sono in qBittorrent, che resta acceso."
	case in.EngineDown != "":
		return "Il motore dei torrent adesso è fermo: il riavvio prova a farlo partire."
	case !in.Counted:
		return "Non si riesce a leggere quanti torrent sono al lavoro: si fermano per qualche secondo e poi riprendono."
	}
	down, seed := workingTorrents(in.Torrents)
	n := down + seed
	if n == 0 {
		return "Nessun torrent in download o in semina."
	}
	var what string
	switch {
	case down == 0:
		what = fmt.Sprintf("%d torrent in semina", seed)
	case seed == 0:
		what = fmt.Sprintf("%d torrent in download", down)
	default:
		what = fmt.Sprintf("%d torrent in download e %d in semina", down, seed)
	}
	return what + " " + Plural(n, "si ferma per qualche secondo e poi riprende.", "si fermano per qualche secondo e poi riprendono.")
}

// restartFilms says whether somebody is watching: paused are the films open,
// each with since when it is in pause (PlayerStatus.Watching).
func restartFilms(paused []time.Time) string {
	going := 0
	for _, since := range paused {
		if since.IsZero() {
			going++
		}
	}
	const after = " dopo il riavvio si preme «Riprova»."
	switch {
	case len(paused) == 0:
		return "Nessuno sta guardando un film."
	case going == 0 && len(paused) == 1:
		return "C'è un film aperto, in pausa: si ferma, e" + after
	case going == 0:
		return fmt.Sprintf("Ci sono %d film aperti, in pausa: si fermano, e%s", len(paused), after)
	case going == 1:
		return "Qualcuno sta guardando un film: si ferma, e" + after
	}
	return fmt.Sprintf("Ci sono %d persone che guardano un film: si fermano, e%s", going, after)
}

// LastRestart is how long the last restart took, for the Settings page.
func LastRestart(b Boot) string { return "Ultimo riavvio: " + RestartFact(b, false).Value + "." }

// Restarted is the sentence of the Settings page after the restart it asked for.
func Restarted(b Boot) string {
	if !b.OffKnown {
		return "Eminenza è ripartita."
	}
	return "Eminenza è ripartita in " + RestartFact(b, false).Value + "."
}
