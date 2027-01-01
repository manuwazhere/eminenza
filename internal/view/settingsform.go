package view

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/player/hls"
	"github.com/manuwazhere/eminenza/internal/player/tools"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

// The Settings page: the settings of config.SettingKeys, which the person
// may change (kept in the database, which wins over the environment), and
// the variables of the embedded engine that come only from the environment,
// shown and not changed.

// settingInfo is how the page shows a setting.
type settingInfo struct {
	Section string
	Label   string
	// Row: the settings one after the other with the same Row are one row of
	// the page with this name, each with its Label next to its field.
	Row     string
	Help    string
	Unit    string
	Kind    string // "number", "ratio", "select", "iface", "text" or "address"
	Options []SettingOption
	Live    bool // applied at once; otherwise at the next start
	// Wrong is the sentence under a value that is not valid.
	Wrong string
}

// SettingOption is a choice of a select.
type SettingOption struct {
	Value string
	Label string
}

const ratioRule = "Per tutti i torrent, anche quelli aggiunti a mano."

// onOff are the choices of a setting written true or false, as in the
// environment.
var onOff = []SettingOption{{"false", "Spento (predefinito)"}, {"true", "Acceso"}}

// maxConns is the most the limits of the connections can be.
var maxConns = strconv.Itoa(config.MaxTorrentConns)

var settingInfos = map[string]settingInfo{
	"TORRENT_DOWNLOAD_KIB": {Section: "Velocità", Label: "Limite di download", Unit: "KiB/s", Kind: "number", Live: true,
		Help:  "Velocità massima di tutti i download insieme; 0 = nessun limite.",
		Wrong: "Un numero intero di KiB/s, da 0 (nessun limite) in su."},
	"TORRENT_UPLOAD_KIB": {Section: "Velocità", Label: "Limite di upload", Unit: "KiB/s", Kind: "number", Live: true,
		Help:  "Velocità massima di tutti gli upload insieme; 0 = nessun limite.",
		Wrong: "Un numero intero di KiB/s, da 0 (nessun limite) in su."},
	"SEED_RATIO_MIN": {Section: "Semina", Label: "Rapporto minimo", Kind: "ratio", Live: true,
		Help:  "Semina minima prima di togliere un torrent senza conferma; da 1 in su. " + ratioRule,
		Wrong: "Un rapporto di almeno 1 (ogni torrent restituisce almeno quanto ha preso), con la virgola o il punto."},
	"SEED_RATIO_MAX": {Section: "Semina", Label: "Rapporto massimo", Kind: "ratio", Live: true,
		Help:  "Qui la semina si ferma, torrent e file restano; 0 = nessun massimo. " + ratioRule,
		Wrong: "0 (nessun massimo) oppure un rapporto sopra il minimo, con la virgola o il punto."},
	"TORRENT_BIND": {Section: "Rete", Label: "Interfaccia di rete", Kind: "iface",
		Help:  "L'interfaccia (per esempio quella della VPN) da cui escono tutte le connessioni del motore; «Nessun vincolo» = quelle del sistema. Se l'interfaccia scelta non c'è, il motore non scarica finché non torna. Vale dal prossimo avvio.",
		Wrong: "Un'interfaccia dell'elenco, un indirizzo IPv4 oppure «Nessun vincolo»."},
	"TORRENT_DNS": {Section: "Rete", Label: "Server DNS", Kind: "text",
		Help:  "Vuoto = quello del sistema. Con un'interfaccia scelta è obbligatorio: il DNS raggiungibile da lì (con una VPN, il suo: la riga DNS del file di configurazione), come IP oppure host:porta: meglio un indirizzo IP, un nome si chiede al DNS di sistema. Il motore chiede i nomi solo a lui. Vale dal prossimo avvio.",
		Wrong: "Un indirizzo IP (porta 53) oppure host:porta."},
	"TORRENT_PORT": {Section: "Rete", Label: "Porta dei peer", Kind: "number",
		Help:  "La porta a cui gli altri si collegano al motore; 0 = la sceglie Eminenza: con UPnP ne cerca una che il router accetta, e la tiene. Vale dal prossimo avvio.",
		Wrong: "Un numero di porta da 0 (automatica) a 65535."},
	"TORRENT_UPNP": {Section: "Rete", Label: "Apri la porta sul router (UPnP)", Kind: "select",
		Help:    "Chiede al router di far entrare gli altri peer. Vale dal prossimo avvio.",
		Options: onOff,
		Wrong:   "Una delle due scelte."},
	"TORRENT_UTP": {Section: "Rete", Label: "uTP accanto a TCP", Kind: "select",
		Help:    "Un secondo modo di parlare con i peer, che lascia più spazio al resto della rete. Vale dal prossimo avvio.",
		Options: onOff,
		Wrong:   "Una delle due scelte."},
	"TORRENT_MAX_CONNS": {Section: "Connessioni", Label: "Connessioni in tutto", Kind: "number",
		Help:  "Più connessioni vogliono più memoria: sotto 512 MiB conviene 200 in tutto, 50 per chi scarica e 10 per chi semina; 0 = nessun tetto, altrimenti al massimo " + maxConns + ". Vale dal prossimo avvio.",
		Wrong: "Un numero intero da 0 (nessun tetto) a " + maxConns + "."},
	"TORRENT_MAX_CONNS_PER_TORRENT": {Section: "Connessioni", Label: "Per torrent che scarica", Kind: "number",
		Help:  "Quanti peer al massimo per ogni torrent che scarica, fino a " + maxConns + ". Vale dal prossimo avvio.",
		Wrong: "Un numero intero da 1 a " + maxConns + "."},
	"TORRENT_SEED_CONNS": {Section: "Connessioni", Label: "Per torrent in semina", Kind: "number",
		Help:  "Quanti peer al massimo per ogni torrent in semina, fino a " + maxConns + ". Vale dal prossimo avvio.",
		Wrong: "Un numero intero da 1 a " + maxConns + "."},
	"TORRENT_MAX_ACTIVE": {Section: "Coda", Label: "Download insieme", Kind: "number", Live: true,
		Help:  "Download insieme, gli altri in coda per ordine di aggiunta; 0 = nessuna coda.",
		Wrong: "Un numero intero, da 0 (nessuna coda) in su."},
	"TORRENT_ENCRYPTION": {Section: "Rete", Label: "Cifratura", Kind: "select",
		Help: "«Solo cifrata» esclude i peer che non cifrano: se ne trovano meno.",
		Options: []SettingOption{
			{config.EncryptionPrefer, "Preferisci cifrata (predefinito)"},
			{config.EncryptionPlainFirst, "Prima in chiaro, cifrata accettata"},
			{config.EncryptionRequire, "Solo cifrata (RC4)"},
		},
		Wrong: "Una delle tre scelte."},
	"MAX_RESOLUTION_MOVIES": maxResolutionInfo("Film"),
	"MAX_RESOLUTION_TV":     maxResolutionInfo("Serie"),
	"MAX_BITRATE": {Section: "Libreria", Label: "Bitrate massimo preferito", Unit: "Mbit/s", Kind: "ratio", Live: true,
		Help:  "È una preferenza: una release più pesante si prende solo se non ce n'è una entro il limite. 0 = nessun limite.",
		Wrong: fmt.Sprintf("0 (nessun limite) oppure un numero di Mbit/s da %d a %d, con la virgola o il punto.", config.MinBitrate, config.MaxBitrate)},
	config.ReleaseChoiceKey: {Section: "Ricerca", Label: "Scelta della release", Kind: "select", Live: true,
		Help:    "Eminenza cerca e ti mostra le release trovate: non scarica niente finché non ne scegli una. Vale per i titoli nuovi; in ogni scheda si può cambiare.",
		Options: []SettingOption{{config.ChoiceAuto, "Automatica (predefinito)"}, {config.ChoiceManual, "La scelgo io"}},
		Wrong:   "«Automatica» oppure «La scelgo io»."},
	"AUTO_UPGRADE": {Section: "Libreria", Label: "Sostituzioni automatiche", Kind: "select",
		Help: "Se acceso, le voci in libreria sotto 1080p si ricercano da sole e, quando arriva una 1080p accettata entro il limite di dimensione, si sostituiscono senza chiedere conferma: una alla volta, al massimo due al giorno, e il vecchio torrent va via come in una sostituzione normale.",
		Options: []SettingOption{
			{"off", "Spente (predefinito)"},
			{"on", "Accese"},
		},
		Wrong: "Una delle due scelte."},
	"AUTO_UPGRADE_MIN_FREE_GB": {Section: "Libreria", Label: "Spazio minimo per le sostituzioni automatiche", Unit: "GiB", Kind: "number",
		Help:  "Se lo spazio libero, tolta la release nuova, scende sotto questo valore, la sostituzione si rimanda; 0 = nessuna guardia.",
		Wrong: "Un numero intero di GiB, da 0 (nessuna guardia) in su."},
	"AUTO_UPGRADE_INTERVAL_HOURS": {Section: "Libreria", Label: "Ogni quante ore ricercare le voci sotto 1080p", Unit: "ore", Kind: "number",
		Help:  "Vale per tutte le voci dal prossimo avvio; predefinito 168 (una settimana).",
		Wrong: "Un numero intero di ore, da 24 in su."},
	"TMDB_REGION": {Section: "Esplora", Label: "Regione", Kind: "text",
		Help:  "Il paese delle offerte in streaming e delle date di uscita: due lettere (IT, US). Vale dal prossimo avvio.",
		Wrong: "Un codice di paese di due lettere, per esempio IT."},
	"DISCOVER_LANGUAGE": {Section: "Esplora", Label: "Lingua originale delle righe italiane", Kind: "text",
		Help:  "Per le righe «Film italiani» e «Serie italiane» della Home e per il filtro «Solo italiani» di Esplora: il codice della lingua originale (it, en); vuoto = nessuna riga e nessun filtro. Vale dal prossimo avvio.",
		Wrong: "Un codice di lingua di due o tre lettere (it), oppure vuoto."},
	"PLAYER": {Section: "Player", Label: "Guardare nel browser", Kind: "select",
		Help: "Per vedere film e puntate della libreria da qui. Serve ffmpeg, un programma a parte: se non c'è il player resta spento da solo, e la pagina Stato lo dice. Vale dal prossimo avvio.",
		Options: []SettingOption{
			{"on", "Acceso (predefinito)"},
			{"off", "Spento"},
		},
		Wrong: "Una delle due scelte."},
	"PLAYER_SPACE_GIB": {Section: "Player", Label: "Buffer del player", Unit: "GiB", Kind: "ratio", Live: true,
		Help:  "Quanto disco può usare chi guarda, in tutto: in due si fa a metà. Con meno spazio il film si vede lo stesso, ma tornando indietro si aspetta di più. Vale dal film aperto dopo.",
		Wrong: fmt.Sprintf("Un numero di GiB da %d a %d, con una cifra decimale al massimo.", config.MinPlayerSpace, config.MaxPlayerSpace)},
	"FFMPEG_PATH": {Section: "Player", Label: "Percorso di ffmpeg", Kind: "text",
		Help:  "Il programma o la sua cartella; vuoto = lo cerca Eminenza, e di solito basta. Vale dal prossimo avvio.",
		Wrong: "Un percorso completo, che comincia con /, oppure vuoto."},
	"FFPROBE_PATH": {Section: "Player", Label: "Percorso di ffprobe", Kind: "text",
		Help:  "Come sopra; vuoto = quello accanto a ffmpeg. Vale dal prossimo avvio.",
		Wrong: "Un percorso completo, che comincia con /, oppure vuoto."},
	"UI_THEME": {Section: "Aspetto", Label: "Tema", Kind: "select", Live: true,
		Help:    "I colori di tutte le pagine e dell'icona, su ogni dispositivo; le altre schede aperte cambiano quando si ricaricano. Se Eminenza è già nella schermata Home del telefono, la sua icona può restare quella di prima finché non la togli e la rimetti.",
		Options: themeOptions(),
		Wrong:   "Uno dei temi dell'elenco."},
	config.SolverKey: {Section: "Indexer", Label: "Indirizzo del solver", Kind: "address", Live: true,
		Help:  "Il solver è un programma a parte (FlareSolverr o uno compatibile) che apre i siti protetti da una verifica del browser, per gli indexer di Eminenza; quelli di Prowlarr usano il suo. Si scrive così: http://192.168.50.50:8191. Vuoto = nessun solver: i siti che chiedono la verifica danno errore. Vale dalla ricerca successiva.",
		Wrong: "Un indirizzo completo, per esempio http://192.168.50.50:8191, senza nome utente né password; oppure vuoto."},
}

// themeOptions are the themes of the menu, the default told as in the others.
func themeOptions() []SettingOption {
	var out []SettingOption
	for _, t := range config.Themes {
		label := t.Label
		if t.Value == config.DefaultTheme {
			label += " (predefinito)"
		}
		out = append(out, SettingOption{t.Value, label})
	}
	return out
}

// settingSections is the order of the sections.
var settingSections = []string{"Aspetto", "Velocità", "Semina", "Coda", "Rete", "Connessioni", "Ricerca", "Libreria", "Indexer", "Esplora", "Player"}

func maxResolutionInfo(label string) settingInfo {
	return settingInfo{Section: "Libreria", Row: "Qualità massima", Label: label, Kind: "select", Live: true,
		Help:    "Oltre questa risoluzione una release non si prende da sola: resta nell'elenco e la puoi scegliere a mano. Quello che hai già non cambia.",
		Options: []SettingOption{{"2160p", "2160p"}, {"1080p", "1080p"}},
		Wrong:   "2160p oppure 1080p."}
}

// SettingField is a setting as the form shows it.
type SettingField struct {
	// Row is the name of a row with more than one setting (Qualità massima),
	// "" for a setting alone; Others are those after the first.
	Row     string
	Others  []SettingField
	Key     string
	Label   string
	Help    string
	Unit    string
	Kind    string
	Options []SettingOption
	Value   string // in the field: ratios with the comma
	Default string // "0 (nessun limite)"
	// Origin is where the value in force comes from: "database",
	// "ambiente" or "predefinito"; EnvValue is the value of the
	// environment that the database hides, "" when none.
	Origin   string
	EnvValue string
	Live     bool
	Error    string
	// Hint is a line computed from the value: "≈ 5,0 MiB/s".
	Hint string
	// Was is the value the page was loaded with, sent back with the form: a
	// field sent as it was is not a change (ChangedFields).
	Was string
	// Lines are what the value of PLAYER_SPACE_GIB means, nil for the others.
	Lines []string
	// Bitrate is the table of MAX_BITRATE, nil for the others.
	Bitrate *BitrateTable
	// Reset is the words of the box that removes the value of the database
	// at the save; "" when the value does not come from it. Back is the
	// value that comes back then (of the environment, or the default), as
	// the field shows it; ResetNote says it next to the field; ResetOn: the
	// box was ticked in a form sent back with an error.
	Reset     string
	Back      string
	ResetNote string
	ResetOn   bool
}

// All is the settings of the row: itself and the others.
func (f SettingField) All() []SettingField { return append([]SettingField{f}, f.Others...) }

// RowError reports whether one of them has a value refused.
func (f SettingField) RowError() bool {
	return slices.ContainsFunc(f.All(), func(g SettingField) bool { return g.Error != "" })
}

// SettingSection is a heading and its settings.
type SettingSection struct {
	Title  string
	Fields []SettingField
}

// NetInterface is a network interface with an IPv4 address, as the system
// lists it: the choices of TORRENT_BIND.
type NetInterface struct {
	Name     string
	IPv4     string
	Up       bool
	Loopback bool
}

// SettingsInput is what the form is built from.
type SettingsInput struct {
	// Interfaces are those with an IPv4 address, from the system (the
	// choices of TORRENT_BIND); none: only «Nessun vincolo» and the values
	// in force.
	Interfaces []NetInterface
	Env        config.Config       // the configuration of the environment
	Getenv     func(string) string // to tell a value of the environment from a default
	DB         map[string]string   // the settings of the database
	Shown      map[string]string   // values sent and refused, shown again as typed
	Was        map[string]string   // in a form sent back, the values its page was loaded with (SettingField.Was)
	Errors     map[string]string   // the sentence under each value refused
	Unset      map[string]bool     // boxes of a reset ticked in a form sent back
	PlayerFree int64               // free where the pieces of the player are; 0: not known
	Router     upnp.Status         // the port on the router, of the engine that runs
	Now        time.Time           // for Router
	DNS        []string            // the servers the engine that runs asks for the names (host:port); none: it does not run
	SystemDNS  bool                // they are those of the system
	Profile    *scoring.Profile    // the scoring profile in use: the default of MAX_BITRATE and its table
}

// showSetting writes a value of a setting for the field: ratios with the
// comma.
func showSetting(key, v string) string {
	if key == "MAX_BITRATE" && v == "" {
		return "" // the limits of the profile: SettingsForm writes them
	}
	if settingInfos[key].Kind == "ratio" {
		return strings.Replace(v, ".", ",", 1)
	}
	return v
}

// valueText is a value of a setting in words, for the box of a reset: the
// empty bind and DNS have their names.
func valueText(key, v string) string {
	switch {
	case key == "TORRENT_BIND" && v == "":
		return "nessun vincolo"
	case (key == "TORRENT_UPNP" || key == "TORRENT_UTP") && v == "true":
		return "acceso"
	case (key == "TORRENT_UPNP" || key == "TORRENT_UTP") && v == "false":
		return "spento"
	case key == config.SolverKey && v == "":
		return "nessuno"
	case (key == "TORRENT_DNS" || key == "FFMPEG_PATH" || key == "FFPROBE_PATH") && v == "":
		return "vuoto"
	case key == "UI_THEME":
		for _, t := range config.Themes {
			if t.Value == v {
				return t.Label
			}
		}
	}
	return showSetting(key, v)
}

// noBind is the choice of no bind.
const noBind = "Nessun vincolo"

// absentBindText is the line under a bind that is not there now.
const absentBindText = "Assente ora: il motore resta senza download finché non torna. Per scaricare senza, scegli «" + noBind + "»."

// bindOptions are the choices of TORRENT_BIND: no bind, each interface
// with an IPv4 address that is not a loopback, then each of values (the
// value in force, the one a reset gives back) that is none of them: an
// interface not there now, or an address.
func bindOptions(ifaces []NetInterface, values ...string) []SettingOption {
	opts := []SettingOption{{"", noBind}}
	label := func(i NetInterface) string {
		l := i.Name + " — " + i.IPv4
		if !i.Up {
			l += " (spenta)"
		}
		return l
	}
	for _, i := range ifaces {
		if !i.Loopback {
			opts = append(opts, SettingOption{i.Name, label(i)})
		}
	}
	for _, v := range values {
		if v == "" || slices.ContainsFunc(opts, func(o SettingOption) bool { return o.Value == v }) {
			continue
		}
		opts = append(opts, SettingOption{v, bindChoiceText(ifaces, v, label)})
	}
	return opts
}

// bindChoiceText is the words of a bind that is not one of the interfaces
// offered.
func bindChoiceText(ifaces []NetInterface, v string, label func(NetInterface) string) string {
	if ip := net.ParseIP(v); ip != nil {
		for _, i := range ifaces {
			if i.IPv4 == ip.String() {
				return v + " (indirizzo)"
			}
		}
		return v + " (indirizzo, assente ora)"
	}
	for _, i := range ifaces {
		if i.Name == v {
			return label(i)
		}
	}
	return v + " (assente ora)"
}

// bindAbsent reports whether a bind is set and not there now: no interface
// has its name or its address.
func bindAbsent(ifaces []NetInterface, v string) bool {
	if v == "" {
		return false
	}
	ip := net.ParseIP(v)
	for _, i := range ifaces {
		if i.Name == v || (ip != nil && i.IPv4 == ip.String()) {
			return false
		}
	}
	return true
}

// defaultText is the default of a setting in words.
func defaultText(key string) string {
	v := config.SettingDefault(key)
	switch key {
	case "TORRENT_DOWNLOAD_KIB", "TORRENT_UPLOAD_KIB":
		return "0 (nessun limite)"
	case "TORRENT_MAX_ACTIVE":
		return "0 (nessuna coda)"
	case "TORRENT_PORT":
		return "0 (automatica)"
	case "SEED_RATIO_MAX":
		return "0 (nessun massimo)"
	case "DISCOVER_LANGUAGE":
		return v + " (nessun filtro se vuoto)"
	case "TORRENT_BIND":
		return noBind
	case config.SolverKey:
		return "vuoto (nessun solver)"
	case "TORRENT_DNS", "FFMPEG_PATH", "FFPROBE_PATH":
		return "vuoto"
	case "AUTO_UPGRADE", "TORRENT_ENCRYPTION", "PLAYER", "TORRENT_UPNP", "TORRENT_UTP", "UI_THEME":
		for _, o := range settingInfos[key].Options {
			if o.Value == v {
				return o.Label
			}
		}
	}
	return showSetting(key, v)
}

// hint is a line computed from a value.
func hint(key, v string) string {
	switch key {
	case "TORRENT_DOWNLOAD_KIB", "TORRENT_UPLOAD_KIB":
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || n <= 0 {
			return ""
		}
		return "≈ " + SpeedText(n*1024)
	case "MAX_BITRATE":
		return "per un 1080p in H.264; il resto si calcola da qui"
	}
	return ""
}

// upnpBoundText is the line under UPnP while an interface is chosen: the
// engine never opens the port of a router then (the VPN has its own).
const upnpBoundText = "Spento finché è scelta un'interfaccia di rete qui sopra: per accenderlo scegli «Nessun vincolo»."

// upnpHint is the line under UPnP: what the engine that runs did with the
// router, and what a change saved and not yet in force will do. on and bound
// are the saved values, and port the port saved: with one, none found counts,
// and only the one in use is worth changing.
func upnpHint(st upnp.Status, on, bound bool, port int, now time.Time) string {
	if !on || bound || port != 0 {
		st.Next = 0
	}
	if !on || bound || port != st.Port {
		st.Chosen = false
	}
	router := RouterText(st, now)
	switch {
	case router != "" && bound:
		return router + " Dal prossimo avvio sarà spento: è scelta un'interfaccia di rete qui sopra."
	case router != "" && !on:
		return router + " Dal prossimo avvio sarà spento."
	case router == "" && bound:
		return upnpBoundText
	}
	return router
}

// boundWith is the bind of the settings db over the environment.
func boundWith(env config.Config, db map[string]string) string {
	if v, ok := db["TORRENT_BIND"]; ok {
		return v
	}
	return env.TorrentBind
}

// savedPort is the port of the peers of the settings db over the environment.
func savedPort(env config.Config, db map[string]string) int {
	if v, ok := db["TORRENT_PORT"]; ok {
		port, _ := strconv.Atoi(v) // checked when it was saved
		return port
	}
	return env.TorrentPort
}

// savedUPnP is the UPnP of the settings db over the environment.
func savedUPnP(env config.Config, db map[string]string) bool {
	if v, ok := db["TORRENT_UPNP"]; ok {
		return v == "true"
	}
	return env.TorrentUPnP
}

// RouterHint is the line under UPnP for the settings db over the environment.
func RouterHint(env config.Config, db map[string]string, st upnp.Status, now time.Time) string {
	return upnpHint(st, savedUPnP(env, db), boundWith(env, db) != "", savedPort(env, db), now)
}

// SettingsRouter is what the engine knows of the router, for RouterHint: a
// port that is reached is not to be changed.
func SettingsRouter(st *EngineStats, now time.Time) upnp.Status {
	r := st.Router
	if portLamp(st, now).On {
		r.Chosen = false
	}
	return r
}

// ChangedFields are the values of a sent form that are not those its page was
// loaded with (was, the hidden fields of the page): only they are saved, so
// that an old page does not put back what was changed meanwhile elsewhere. A
// field with no such value (an old request) counts as changed.
func ChangedFields(sent, was map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range sent {
		if w, ok := was[k]; !ok || strings.TrimSpace(v) != strings.TrimSpace(w) {
			out[k] = v
		}
	}
	return out
}

// SettingsForm builds the sections of the form.
func SettingsForm(in SettingsInput) []SettingSection {
	getenv := in.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	bySection := map[string][]SettingField{}
	for _, k := range config.SettingKeys {
		info := settingInfos[k]
		f := SettingField{Key: k, Row: info.Row, Label: info.Label, Help: info.Help, Unit: info.Unit, Kind: info.Kind, Options: info.Options,
			Default: defaultText(k), Live: info.Live, Origin: "predefinito"}
		v := in.Env.SettingValue(k)
		if strings.TrimSpace(getenv(k)) != "" {
			f.Origin = "ambiente"
		}
		if dv, ok := in.DB[k]; ok {
			if k == "UI_THEME" {
				dv = in.Env.ThemeWith(in.DB) // one it does not know is shown as what is in force
			}
			if f.Origin == "ambiente" {
				f.EnvValue = showSetting(k, v)
			}
			v, f.Origin = dv, "database"
			if f.EnvValue != "" {
				f.Reset = "Usa il valore dell'ambiente (" + valueText(k, f.EnvValue) + ")"
				f.Back, f.ResetNote = f.EnvValue, "torna al valore dell'ambiente al salvataggio"
			} else {
				f.Reset = "Usa il predefinito (" + valueText(k, config.SettingDefault(k)) + ")"
				f.Back, f.ResetNote = showSetting(k, config.SettingDefault(k)), "torna al predefinito al salvataggio"
			}
			f.ResetOn = in.Unset[k]
		}
		f.Value = showSetting(k, v)
		if k == "MAX_BITRATE" && v == "" {
			f.Value = bitrateDefault(in.Profile)
		}
		now := f.Value
		f.Was = now
		if w, ok := in.Was[k]; ok {
			f.Was, f.Value = w, w // not sent: its box is ticked, and the field is as it was
		}
		if sv, ok := in.Shown[k]; ok {
			f.Value = sv
		}
		if k == "MAX_BITRATE" {
			f.bitrate(in)
		}
		if k == "PLAYER_SPACE_GIB" {
			f.Lines = playerSpaceLines(f.Value, in.PlayerFree)
		}
		f.Error = in.Errors[k]
		if f.Error != "" && f.Value == f.Was && now != f.Was {
			// Refused for a value the person does not see: changed elsewhere
			// after the page was loaded.
			f.Error += " Nel frattempo questo valore è cambiato (adesso è " + valueText(k, now) + "): ricarica la pagina."
		}
		f.Hint = hint(k, f.Value)
		if k == "TORRENT_UPNP" {
			f.Hint = RouterHint(in.Env, in.DB, in.Router, in.Now)
		}
		if k == "TORRENT_DNS" {
			f.Hint = dnsInUse(in)
		}
		if info.Kind == "iface" {
			f.Options = bindOptions(in.Interfaces, f.Value, f.Back)
			if bindAbsent(in.Interfaces, f.Value) {
				f.Hint = absentBindText
			}
		}
		if fs := bySection[info.Section]; f.Row != "" && len(fs) > 0 && fs[len(fs)-1].Row == f.Row {
			fs[len(fs)-1].Others = append(fs[len(fs)-1].Others, f)
			continue
		}
		bySection[info.Section] = append(bySection[info.Section], f)
	}
	var out []SettingSection
	for _, s := range settingSections {
		out = append(out, SettingSection{Title: s, Fields: bySection[s]})
	}
	return out
}

// dnsInUse says which DNS the engine asks now, which may not be the one in the
// field: that is of the next start. Nothing when there is no engine to ask one.
func dnsInUse(in SettingsInput) string {
	if len(in.DNS) == 0 {
		return ""
	}
	var names []string
	for _, s := range in.DNS {
		if host, port, err := net.SplitHostPort(s); err == nil && port == "53" {
			s = host
		}
		names = append(names, s)
	}
	from := "scelto qui"
	is := func(v string) bool { s, err := config.DNSServer(v); return err == nil && s == in.DNS[0] }
	switch {
	case in.SystemDNS:
		from = "dal sistema"
	case is(in.Env.TorrentDNS) && !is(in.DB["TORRENT_DNS"]):
		from = "dall'ambiente"
	}
	return "In uso: " + joinAnd(names) + ", " + from
}

// bitrate completes the field of MAX_BITRATE: its default is not a constant but
// the limit of the scoring profile in use, and the table is of the value shown.
func (f *SettingField) bitrate(in SettingsInput) {
	def := bitrateDefault(in.Profile)
	f.Default = def
	if def == "" {
		f.Default = "nessun limite"
	}
	if in.Profile == nil {
		f.Default = "i limiti del profilo"
	}
	if f.Origin == "database" && f.EnvValue == "" {
		f.Reset, f.Back = "Usa il predefinito ("+f.Default+")", def
	}
	if _, typed := in.Shown[f.Key]; !typed && f.Value == "" {
		f.Value = def
	}
	b := in.Env.BitrateWith(in.DB)
	if v, typed := in.Shown[f.Key]; typed {
		if one, err := in.Env.WithSettings(map[string]string{f.Key: bitrateSent(in.Profile, v)}); err == nil {
			b = one.MaxBitrate
		}
	}
	f.Bitrate = bitrateTable(in.Profile, b)
}

// bitrateSent is what a value typed means: the number shown for the limits of
// the profile is those limits, not that number rounded.
func bitrateSent(p *scoring.Profile, v string) string {
	if def := bitrateDefault(p); def != "" && strings.Replace(strings.TrimSpace(v), ".", ",", 1) == def {
		return ""
	}
	return v
}

// SettingsChange is what a sent form changes.
type SettingsChange struct {
	Set    map[string]string // the values to write, as in the environment
	Unset  []string          // the settings of the database to remove
	Errors map[string]string // the sentence under each value refused
	// Config is the configuration with the settings after the change, when
	// there is no error.
	Config config.Config
}

// CheckSettingsForm checks the values of a sent form with the same check as
// serve (each alone, then together with the others of the database and the
// environment). It writes only the values that change what is in force: a
// default sent back as it is does not become a row of the database. unset
// are the settings whose box of a reset was ticked: their rows go (only
// those in the database), their fields are not read, and the check of the
// whole is made without them.
//
// p is the scoring profile in use: MAX_BITRATE left empty, or at the value shown
// for it, is its limits, and nothing is written.
func CheckSettingsForm(env config.Config, p *scoring.Profile, db, sent map[string]string, unset []string) SettingsChange {
	ch := SettingsChange{Set: map[string]string{}, Errors: map[string]string{}}
	for _, k := range config.SettingKeys {
		if _, inDB := db[k]; inDB && slices.Contains(unset, k) {
			ch.Unset = append(ch.Unset, k)
		}
	}
	for _, k := range config.SettingKeys {
		v, ok := sent[k]
		if !ok || slices.Contains(unset, k) {
			continue // a setting removed: its field is not what is saved
		}
		v = strings.TrimSpace(v)
		if k == "MAX_BITRATE" {
			now, inDB := db[k]
			if !inDB {
				now = env.SettingValue(k)
			}
			if now != "" && strings.Replace(v, ".", ",", 1) == showSetting(k, now) {
				continue // as it is
			}
			v = bitrateSent(p, v)
			if inDB && v == "" && !env.MaxBitrate.Set {
				ch.Unset = append(ch.Unset, k) // back to the default: no row of it
				continue
			}
		}
		// The value alone: a bind without its DNS is a fault of the two
		// together, told under the DNS below.
		one, err := env.WithSettings(map[string]string{k: v})
		norm := one.SettingValue(k)
		if errors.Is(err, config.ErrBindNeedsDNS) || k == "UI_THEME" { // WithSettings never refuses a theme
			norm, err = env.SettingAlone(k, v)
		}
		if err != nil {
			ch.Errors[k] = settingInfos[k].Wrong
			continue
		}
		if (k == "FFMPEG_PATH" || k == "FFPROBE_PATH") && norm != "" && tools.Inside(norm, env.OthersFolders()) {
			ch.Errors[k] = "Non fra i download, nella libreria o nei dati di Eminenza: lì finiscono file scelti da altri."
			continue
		}
		cur, inDB := db[k]
		if !inDB {
			cur = env.SettingValue(k)
		}
		if norm != cur {
			ch.Set[k] = norm
		}
	}
	if len(ch.Errors) > 0 {
		return ch
	}
	next := maps.Clone(db)
	if next == nil {
		next = map[string]string{}
	}
	maps.Copy(next, ch.Set)
	for _, k := range ch.Unset {
		delete(next, k)
	}
	cfg, err := env.WithSettings(next)
	if err != nil {
		// The checks of two values together: a bind needs its DNS, and the
		// maximum ratio is above the minimum (and anything else, under it
		// as before).
		if errors.Is(err, config.ErrBindNeedsDNS) {
			ch.Errors["TORRENT_DNS"] = bindNeedsDNSText
		}
		if errors.Is(err, config.ErrRatioOrder) || !errors.Is(err, config.ErrBindNeedsDNS) {
			minimum := RatioText(env.SeedRatioMin)
			if v, ok := next["SEED_RATIO_MIN"]; ok {
				minimum = showSetting("SEED_RATIO_MIN", v)
			}
			ch.Errors["SEED_RATIO_MAX"] = fmt.Sprintf("Deve essere 0 (nessun massimo) o sopra il minimo (%s).", minimum)
		}
		return ch
	}
	// Under the port also when it is the interface that was taken away: the
	// port is what has to change.
	if slices.ContainsFunc(slices.AppendSeq(slices.Clone(ch.Unset), maps.Keys(ch.Set)), config.MovesTorrentPort) && cfg.CheckTorrentPort() != nil {
		ch.Errors["TORRENT_PORT"] = fmt.Sprintf("La porta %d è quella della pagina web: scegline un'altra.", cfg.TorrentPort)
		return ch
	}
	ch.Config = cfg
	return ch
}

// bindNeedsDNSText is the sentence under the DNS when an interface is chosen
// without it.
const bindNeedsDNSText = "Con un'interfaccia scelta serve il DNS raggiungibile da lì (quello della VPN): senza, non si salva niente."

// SettingsSaved is the sentence after a save: what changed now and what at
// the next start. With the engine down what it would take at once waits too.
// inUse (SettingsInUse; nil: not known) are the settings that wait no more: put
// back as they are in use, or in use since a restart.
func SettingsSaved(set map[string]string, engineDown bool, inUse map[string]bool) string {
	if len(set) == 0 {
		return "Nessun valore cambiato."
	}
	var now, same, later []string
	for _, k := range config.SavedKeys() {
		if _, ok := set[k]; !ok {
			continue
		}
		switch {
		case liveSetup[k], settingInfos[k].Live && !(engineDown && ofEngine(k)):
			now = append(now, k)
		case inUse[k]:
			same = append(same, k)
		default:
			later = append(later, k)
		}
	}
	var parts []string
	for _, p := range []struct {
		what string
		keys []string
	}{{"applicato subito", now}, {"già in uso", same}, {"dal prossimo avvio", later}} {
		if len(p.keys) > 0 {
			parts = append(parts, p.what+": "+SettingNames(p.keys))
		}
	}
	return "Salvato; " + strings.Join(parts, "; ") + "."
}

// EnvRow is a variable that comes only from the environment.
type EnvRow struct {
	Name  string
	Value string
	Help  string
}

// EngineEnvRows are the variables of the embedded engine that the page shows
// and does not change: they are read at the start, from the environment.
func EngineEnvRows(c config.Config) []EnvRow {
	none := func(v, empty string) string {
		if v == "" {
			return empty
		}
		return v
	}
	return []EnvRow{
		{"DOWNLOADER", c.Downloader, "qbittorrent o embedded (il motore integrato)"},
		{"DOWNLOAD_DIR", none(c.DownloadDir, "(vuoto)"), "la cartella dei download del motore"},
		{"TORRENT_STATE_DIR", c.TorrentStateDir, "la memoria del motore: quali pezzi sono completi e i file .torrent (non i film)"},
	}
}

// playerSpaceLines is what PLAYER_SPACE_GIB means at a value: how far back one
// goes in a film without waiting, watching alone, and the disk that is free.
func playerSpaceLines(v string, free int64) []string {
	n, err := strconv.ParseFloat(strings.Replace(strings.TrimSpace(v), ",", ".", 1), 64)
	if err != nil || n < config.MinPlayerSpace || n > config.MaxPlayerSpace {
		return nil
	}
	space := int64(n * (1 << 30))
	back := func(mbit float64) int { return int(hls.Behind(space, mbit*1e6/8).Minutes()) }
	out := []string{fmt.Sprintf("Quanto si torna indietro senza aspettare, se guarda una persona sola: circa %d minuti in un 1080p da 8 Mbit/s, %d in un 1080p da 12, %d in un 4K da 35.", back(8), back(12), back(35))}
	if free > 0 {
		out = append(out, "Spazio libero adesso sul disco di Eminenza: "+requests.SizeText(free)+".")
		if space > free {
			out = append(out, "Il valore scritto supera lo spazio libero: il player si ferma prima di riempire il disco.")
		}
	}
	return out
}
