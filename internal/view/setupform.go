package view

import (
	"strings"

	"github.com/manuwazhere/eminenza/internal/config"
)

// SetupRow is a row of «Chiave e cartelle» in the Settings page (message 687):
// the key of TMDB or a folder. The key is never in it, only that there is one.
type SetupRow struct {
	Key, Label, Help string
	Secret           bool
	Set              bool   // Secret: there is a key
	Value, Was       string // the folder in the field, and the one the page was loaded with
	Origin           string // as SettingField.Origin
	EnvValue         string // the value of the environment the database hides; of the key, that there is one
	Error            string
	Live             bool   // it counts at once, without a restart
	Note             string // what the start found of the folder saved
}

// SetupInput is what the rows are built from. A sent form that comes back has
// Shown, Was and Errors.
type SetupInput struct {
	Env                config.Config
	Getenv             func(string) string
	DB                 map[string]string
	Shown, Was, Errors map[string]string
	Notes              map[string]string // by key
}

var setupRows = []struct{ key, label, help string }{
	{config.TMDBKey, "Chiave di TMDB", "Serve per titoli, trame e locandine. Si crea gratis sul sito di TMDB: copia il token di lettura, quello lungo. Non si rivede: per cambiarla scrivi quella nuova."},
	{config.DownloadDirKey, "Download", "Dove finisce quello che si scarica. Si cambia solo quando in Download non c'è nessun torrent con dei file."},
	{config.MoviesDirKey, "Film", "La libreria dei film. I file che ci sono già restano dove sono: se qualcuno resterebbe fuori dalla cartella nuova, il cambio è rifiutato."},
	{config.TVDirKey, "Serie", "La libreria delle serie, con la stessa regola dei film."},
	{config.BackupDirKey, "Copia di sicurezza", "Facoltativa: vuota, nessuna copia. Una al giorno dei dati di Eminenza, non dei film: restano gli ultimi 7 giorni. Meglio su un altro disco. Dentro ci sono anche la chiave di TMDB e gli accessi degli indexer: tieni la cartella per te. Per ripartire da una copia si fa un'installazione nuova: lo chiede la prima pagina."},
}

// SetupForm builds the rows, with what is saved; the folder of the downloads
// only with our engine, the only one it serves.
func SetupForm(in SetupInput) []SetupRow {
	cfg, err := in.Env.WithSettings(in.DB)
	if err != nil {
		cfg = in.Env // the page says elsewhere that the saved ones are not good
	}
	getenv := in.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var out []SetupRow
	for _, r := range setupRows {
		if r.key == config.DownloadDirKey && cfg.Downloader != config.DownloaderEmbedded {
			continue
		}
		row := SetupRow{Key: r.key, Label: r.label, Help: r.help, Secret: r.key == config.TMDBKey, Live: liveSetup[r.key], Error: in.Errors[r.key], Note: in.Notes[r.key]}
		said := strings.TrimSpace(getenv(r.key)) != ""
		_, saved := in.DB[r.key]
		switch {
		case saved:
			row.Origin = "database"
		case said:
			row.Origin = "ambiente"
		}
		if row.Secret {
			row.Set = cfg.TMDBReadToken != ""
			if saved && said {
				row.EnvValue = "ce n'è una"
			}
			out = append(out, row)
			continue
		}
		row.Value = cfg.SettingValue(r.key)
		if saved && said {
			row.EnvValue = in.Env.SettingValue(r.key)
		}
		row.Was = row.Value
		if w, ok := in.Was[r.key]; ok {
			row.Was, row.Value = w, w
		}
		if v, ok := in.Shown[r.key]; ok {
			row.Value = v
		}
		out = append(out, row)
	}
	return out
}
