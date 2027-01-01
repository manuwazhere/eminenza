# Eminenza

Film e serie dalla richiesta alla visione, in **un solo programma**: si cerca un titolo, lo si chiede, Eminenza trova la release, la scarica, la mette in ordine nella libreria e la fa vedere nel browser.

È un **progetto didattico**, scritto da zero in Go e pensato per l'uso in italiano. Si ispira a Seerr (richieste), Radarr (film), Sonarr (serie) e Prowlarr (indexer), ma non è un fork di nessuno di loro.

![La Home: un titolo in tendenza in grande e sotto la riga «Continua a guardare» con le locandine](docs/schermate/home.webp)

> Nelle immagini è tutto inventato: titoli, trame, attori e locandine sono stati disegnati per questa pagina.

## Che cosa sa fare

- **Cercare e chiedere** film e serie, con trame, cast e locandine da TMDB in italiano.
- **Scegliere la release** con un punteggio: di base passa solo quello che è in italiano, poi contano qualità e dimensione. Si può sempre scegliere a mano. Chi vuole decidere ogni volta mette «Scelta della release» su «La scelgo io», per tutti i titoli nuovi o per uno solo: Eminenza cerca, mostra le release trovate e non scarica niente finché non ne scegli una.
- **Seguire le serie**: le puntate nuove si cercano da sole dopo l'uscita, e quello che non si trova si riprova con calma.
- **Scaricare** con il motore torrent integrato, oppure con un qBittorrent che c'è già (lì tocca solo i torrent della propria categoria).
- **Mettere in libreria** con nomi adatti a Plex e Jellyfin, con un hardlink quando il disco è lo stesso: il file resta in semina e non occupa spazio due volte.
- **Guardare nel browser**, anche dal telefono: riprende da dove si era rimasti e passa alla puntata dopo.

![Il player: in alto il nome della serie e della puntata, in basso i comandi](docs/schermate/player.webp)

| Scheda di un titolo | Download |
|---|---|
| ![La scheda di una serie: trama, stagioni in libreria e in download, cast](docs/schermate/titolo.webp) | ![La pagina Download: l'elenco dei torrent con avanzamento, stato e velocità](docs/schermate/download.webp) |

| Stato, con il tema Terminale | Sul telefono |
|---|---|
| ![La pagina Stato in verde su nero: memoria, spazio libero, connessioni e prossime ricerche](docs/schermate/stato.webp) | <img src="docs/schermate/telefono.webp" width="260" alt="La scheda della stessa serie sullo schermo di un telefono"> |

## Com'è fatto

- **Un binario solo**, senza CGO: dentro ci sono le pagine (HTML dal server e htmx), il database SQLite e il motore torrent.
- **Gli indexer** passano da un Prowlarr esistente, dal motore integrato che legge le stesse definizioni, o da tutti e due. Le definizioni si scaricano quando servono: **nel binario e in questo repository non ce n'è nessuna**.
- **Programmi esterni, facoltativi**: ffmpeg (con ffprobe) per il player, FlareSolverr o Byparr per i siti che lo richiedono. Non sono inclusi.
- **Nessun login**: è fatto per la rete di casa e non va esposto su internet.

## A che punto è

La versione è la **1.0.0**, la prima uscita. Richieste, ricerca, download, libreria, indexer integrati e player funzionano e sono in servizio su un server Linux; il player è la parte più giovane.

**Installazione**: a mano o con uno script, anche su Proxmox VE. I passi sono in [docs/installazione.md](docs/installazione.md), i file da scaricare in [Releases](https://github.com/manuwazhere/eminenza/releases/latest); tutte le variabili sono in [`.env.example`](.env.example). Serve un token di lettura di TMDB, gratuito.

**Come si usa**: la guida, dal primo film a quando qualcosa non va, è in [docs/guida.md](docs/guida.md).

## Compilare

Serve Go 1.27.5 o più recente.

```sh
CGO_ENABLED=0 go build -tags nowebtorrent -o eminenza ./cmd/eminenza
./eminenza version
```

`nowebtorrent` toglie WebRTC dalla libreria torrent, che qui non si usa. I test non toccano servizi veri:

```sh
go test -tags nowebtorrent ./...
```

## Uso responsabile

Eminenza non contiene e non indica contenuti. Usala solo per scaricare quello che hai il diritto di scaricare.

## Crediti e licenze

- Dati e immagini di film e serie: [TMDB](https://www.themoviedb.org). *This product uses the TMDB API but is not endorsed or certified by TMDB.*
- Motore torrent: [anacrolix/torrent](https://github.com/anacrolix/torrent) v1.66.0, con licenza [Mozilla Public License 2.0](third_party/anacrolix-torrent/LICENSE). La copia in `third_party` ha alcune modifiche, elencate in [`anacrolix-torrent.patches`](third_party/anacrolix-torrent.patches).
- Le altre librerie nel programma, con i testi delle loro licenze: [`THIRD_PARTY_LICENSES`](THIRD_PARTY_LICENSES).
- Eminenza è software libero, con licenza [GNU General Public License, versione 3](LICENSE) (`GPL-3.0-only`). Chi ha solo il programma legge tutti i testi con `eminenza licenses`.
