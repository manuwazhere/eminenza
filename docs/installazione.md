# Installare Eminenza

Eminenza è un programma solo, per Linux a 64 bit (amd64 o arm64). Ci sono tre strade:

1. [a mano](#1-a-mano), un comando alla volta;
2. [con lo script, da zero](#2-con-lo-script-da-zero): su Proxmox VE crea anche il container;
3. [con lo script, sui dati di un'Eminenza che c'è già](#3-con-lo-script-sui-dati-che-ci-sono-già).

Serve una **chiave di TMDB**, gratuita: su [themoviedb.org](https://www.themoviedb.org/settings/api) è il «Read Access Token», quello lungo. Si può dare durante l'installazione oppure dopo, nella pagina che Eminenza mostra la prima volta.

Installata, come si usa è in [guida.md](guida.md).

> Eminenza non ha un login: è fatta per la rete di casa. Non aprirla verso internet.

## Prima di cominciare: le cartelle

- **I media**: una cartella con dentro i download, i film e le serie. Tutto **sullo stesso disco**, e nel container con **un solo** punto di montaggio: così un film in libreria e il suo download sono lo stesso file, che occupa spazio una volta sola. **Per modificare un video della libreria si lavora quindi su una copia**: cambiandolo sul posto cambia anche quello del torrent ([come si fa](guida.md#modificare-un-video-della-libreria)).
- **I dati di Eminenza**: database, impostazioni, accessi degli indexer. Di solito `/var/lib/eminenza`. La cartella è chiusa agli altri utenti (permessi `0700`).

## 1. A mano

Su un Debian 13, da root. Il programma, `eminenza-linux-amd64` (o `eminenza-linux-arm64`), e il file delle somme `SHA256SUMS` si scaricano dalla [pagina delle uscite](https://github.com/manuwazhere/eminenza/releases/latest).

Prima si controlla la somma, che deve essere uguale a quella scritta in `SHA256SUMS`:

```sh
sha256sum eminenza-linux-amd64
```

Poi ffmpeg, l'utente, il programma e le cartelle:

```sh
apt update && apt install --no-install-recommends ffmpeg ca-certificates
useradd --system --user-group --home-dir /var/lib/eminenza --no-create-home --shell /usr/sbin/nologin eminenza
install -d /opt/eminenza /etc/eminenza
install -m 0755 eminenza-linux-amd64 /opt/eminenza/eminenza
install -d -m 0700 -o eminenza -g eminenza /var/lib/eminenza
install -d -o eminenza -g eminenza /srv/media
```

La configurazione, che legge solo root:

```sh
install -m 0600 /dev/null /etc/eminenza/eminenza.env
echo 'DATA_DIR=/var/lib/eminenza' >> /etc/eminenza/eminenza.env
```

Il servizio, nel file `/etc/systemd/system/eminenza.service`:

```ini
[Unit]
Description=Eminenza
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=0

[Service]
Type=simple
User=eminenza
Group=eminenza
UMask=0022
WorkingDirectory=/
EnvironmentFile=/etc/eminenza/eminenza.env
ExecStart=/opt/eminenza/eminenza serve
Restart=on-failure
RestartSec=10
KillSignal=SIGTERM
TimeoutStopSec=60
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=full

[Install]
WantedBy=multi-user.target
```

In un container senza «nesting» il servizio può non partire (errore `226/NAMESPACE`): togli `PrivateTmp` e `ProtectSystem`.

Non aggiungere `ProtectSystem=strict` con `ReadWritePaths`: ogni cartella diventerebbe un montaggio a sé, e gli hardlink fra download e libreria non funzionerebbero più.

Infine:

```sh
systemctl daemon-reload
systemctl enable --now eminenza
```

Ai magnet che un indexer dà senza tracker Eminenza aggiunge una lista di tracker pubblici, la stessa di Prowlarr: servono a trovare gli altri peer. Si cambia, o si spegne con `none`, alla riga `MAGNET_TRACKERS` del file di configurazione.

Apri `http://INDIRIZZO:8787` da un browser e segui la pagina. Se non risponde: `journalctl -u eminenza`.

`eminenza-ctl`, il comando per aggiornare e tornare indietro, c'è solo con lo script.

## 2. Con lo script, da zero

Gli script sono due, in [`scripts/install`](../scripts/install):

| Script | Dove si lancia | Che cosa fa |
|---|---|---|
| `eminenza-install.sh` | dentro un Debian 13 qualunque | installa Eminenza |
| `eminenza-proxmox.sh` | sull'host Proxmox VE | crea un container Debian 13 e ci lancia dentro l'altro |

Si scaricano così:

```sh
wget https://github.com/manuwazhere/eminenza/releases/latest/download/eminenza-install.sh
wget https://github.com/manuwazhere/eminenza/releases/latest/download/eminenza-proxmox.sh
```

Su Debian serve solo il primo. Se `wget` manca: `apt install wget`.

Tutti e due fanno le domande, mostrano un **riassunto** e chiedono conferma prima di cambiare qualcosa. Leggili prima di lanciarli: girano da root.

**Su Proxmox VE**, con i due file nella stessa cartella:

```sh
bash eminenza-proxmox.sh
```

**Su un Debian 13**, macchina o container che sia:

```sh
bash eminenza-install.sh
```

Il programma lo scaricano da GitHub e ne controllano la somma. Se il file ce l'hai già:

```sh
bash eminenza-proxmox.sh --file ./eminenza-linux-amd64 --somma LA_SOMMA
```

`--somma` si può omettere: lo script mostra la somma del file nel riassunto, e la confronti tu.

Il container che nasce è **non privilegiato**. Ha acceso «nesting», come propone anche la pagina di Proxmox: senza, il systemd di Debian 13 non riesce a isolare i suoi servizi.

Lo script non sovrascrive e non cancella container o cartelle. Se si ferma a metà, dice che cosa è rimasto e come toglierlo.

### Senza domande

Con `--senza-domande` (o `EMINENZA_SENZA_DOMANDE=1`) valgono i predefiniti e queste variabili, **e non c'è nessuna conferma**. Senza quell'opzione, le variabili diventano la risposta proposta.

| Variabile | Predefinito | Che cos'è |
|---|---|---|
| `EMINENZA_CT` | il primo numero libero | numero del container |
| `EMINENZA_NOME` | `eminenza` | nome del container |
| `EMINENZA_STORAGE` | `local-lvm` o `local-zfs`, se c'è | dove va il disco del container |
| `EMINENZA_DISCO` | `12` | disco in GB |
| `EMINENZA_MEMORIA` | `2048` | memoria in MB |
| `EMINENZA_CORE` | `2` | core |
| `EMINENZA_PONTE` | `vmbr0` | rete (bridge) dell'host |
| `EMINENZA_RETE` | `dhcp` | oppure un indirizzo fisso, `192.0.2.10/24` |
| `EMINENZA_GATEWAY` | il `.1` di quella rete | il router, solo con l'indirizzo fisso |
| `EMINENZA_MEDIA_HOST` | vuoto | cartella dei media sull'host |
| `EMINENZA_MEDIA` | lo stesso percorso dell'host | dove si vede dentro |
| `EMINENZA_DATI_HOST` | vuoto (nel container) | cartella dei dati sull'host |
| `EMINENZA_STORAGE_MODELLI` | `local` | dove sta il modello di Debian |

Quelle sopra sono di `eminenza-proxmox.sh`. Queste valgono per tutti e due:

| Variabile | Predefinito | Che cos'è |
|---|---|---|
| `EMINENZA_CONFIG` | vuoto | file di configurazione di prima, vedi la terza strada |
| `EMINENZA_BINARIO` | vuoto (da GitHub) | file del programma, come `--file` |
| `EMINENZA_SOMMA` | vuoto | la somma che deve avere, come `--somma` |
| `EMINENZA_VERSIONE` | `ultima` | una versione precisa, come `--versione`. «ultima» non trova le versioni di prova (`1.0.0-rc1`): quelle si scrivono |
| `EMINENZA_TMDB_FILE` | vuoto | un file con dentro solo la chiave di TMDB |
| `EMINENZA_TMDB` | vuoto | la chiave stessa; meglio il file, che non resta nella storia dei comandi |
| `EMINENZA_UID` | vedi «Permessi» | numero dell'utente di Eminenza |
| `EMINENZA_PORTA` | `8787` | porta della pagina |

Lanciando `eminenza-install.sh` da solo ci sono anche `EMINENZA_MEDIA` (predefinito `/srv/media`, creata se manca) ed `EMINENZA_DATI` (predefinito `/var/lib/eminenza`).

## 3. Con lo script, sui dati che ci sono già

Se la cartella dei dati ha dentro un `eminenza.db`, lo script lo dice e lo usa. Cinque cose da sapere:

- **Ferma prima l'Eminenza vecchia.** Due sulla stessa cartella non possono stare. Lo script se ne accorge se girano sulla stessa macchina, altrimenti no.
- **Due Eminenza non devono lavorare sugli stessi media**, nemmeno con i dati copiati: tutte e due penserebbero che i file siano loro, e potrebbero toglierli o scaricarli due volte. Quella vecchia resta ferma finché provi quella nuova.
- **Meglio lavorare su una copia.** Il programma nuovo può aggiornare il database, e quello vecchio poi non lo apre più. Lo script fa comunque una copia prima di partire, dentro la cartella dei dati, in `prima-dell-aggiornamento`.
- **I percorsi dei media devono essere gli stessi di prima.** Il database ricorda percorsi completi: se prima i film stavano in `/tank/media/film`, anche nel container nuovo si devono vedere lì.
- **Le impostazioni di prima della 1.0** stavano in parte nel file di configurazione (cartelle, chi scarica, indexer), non nei dati. Va dato anche quello, con `EMINENZA_CONFIG` o rispondendo alla domanda. Lo script lo copia in `/etc/eminenza/eminenza.env`, cambia `DATA_DIR` e alla fine elenca i percorsi che non trova. Se dentro ci sono indirizzi della macchina vecchia (`LISTEN_ADDR`, `TORRENT_BIND`), correggili prima.

Per esempio su Proxmox, con i dati di un container 110 fermo:

```sh
pct pull 110 /percorso/vecchio/eminenza.env /root/eminenza-vecchia.env --perms 0600
bash eminenza-proxmox.sh
```

e poi, alle domande: la cartella dei media con lo stesso percorso di prima, la cartella dei dati sull'host, `/root/eminenza-vecchia.env` come configurazione. Alla fine cancella quella copia: contiene segreti.

Se i dati sono di una versione **più nuova** del programma che stai installando, Eminenza non parte e non li tocca: lo script lo dice, e serve un programma più recente.

I file dei dati passano all'utente di Eminenza: lo script lo scrive nel riassunto. Tocca solo quello che è di Eminenza; altre cartelle che trova lì dentro restano come sono.

## Permessi sui media

Eminenza gira con un utente suo, `eminenza`, che deve poter scrivere nella cartella dei media. **Lo script non cambia mai proprietario o permessi dei tuoi media.** Fa così:

- se la cartella è di un utente normale, e nel sistema nuovo quel numero è libero, dà lo stesso numero all'utente `eminenza`: può scrivere subito e non cambia niente;
- se la cartella è di root ma quelle dentro sono tutte di uno stesso utente normale, prende il numero di quello: scrive nelle cartelle che ci sono, una nuova accanto la crei tu. Per sceglierne un altro c'è `EMINENZA_UID`;
- poi prova a scrivere un file e lo toglie;
- se non ci riesce, spiega perché e mostra il comando giusto.

In un container non privilegiato i numeri visti dall'host sono diversi: **100000 più il numero di dentro**. L'utente 998 del container, sull'host, è il 100998. I comandi si danno **sull'host**, per esempio:

```sh
setfacl -m u:100998:rwx -m d:u:100998:rwx /tank/media/film
```

aggiunge Eminenza e lascia gli altri come sono (serve il pacchetto `acl`; su ZFS anche `zfs set acltype=posixacl` sul dataset). Oppure:

```sh
chown 100998:100998 /tank/media/film
```

se la cartella serve solo a Eminenza. Valgono per quella cartella, non per i file che ci sono già.

Per riprovare, nel container: `eminenza-ctl stato`. Dall'host Proxmox: `pct exec 120 -- /usr/local/sbin/eminenza-ctl stato`.

**Dataset o dischi dentro la cartella dei media**: il container non li vede, al loro posto trova cartelle vuote. Usa un dataset solo.

## Aggiornare

Nel container, da root:

```sh
eminenza-ctl aggiorna
```

oppure dall'host Proxmox:

```sh
pct exec 120 -- /usr/local/sbin/eminenza-ctl aggiorna
```

**Con `pct exec` il percorso va scritto intero**, `/usr/local/sbin/eminenza-ctl`, per ogni comando di questa pagina: il nome da solo non lo trova. Dentro il container (`pct enter 120`) basta il nome.

Scarica la versione nuova, controlla la somma, ferma Eminenza, copia i dati, la riavvia e aspetta che risponda. **Se non risponde torna indietro da solo**, programma e dati. Con un file che hai già: `eminenza-ctl aggiorna --file ./eminenza-linux-amd64 --somma LA_SOMMA`.

La copia comprende il database, le chiavi, il catalogo degli indexer e lo stato dei torrent, non i media. Resta fino all'aggiornamento dopo.

## Tornare indietro a mano

```sh
eminenza-ctl indietro
```

(dall'host Proxmox: `pct exec 120 -- /usr/local/sbin/eminenza-ctl indietro`) rimette il programma di prima e tiene i dati di adesso. Se il programma di prima non sa leggerli, lo dice e lascia tutto com'è. Allora:

```sh
eminenza-ctl indietro --con-dati
```

rimette anche i dati di prima dell'aggiornamento: **quello che è successo dopo si perde** (richieste, impostazioni, download aggiunti). I dati di adesso non si cancellano: finiscono in `messi-da-parte`, nella cartella dei dati.

## Copia di sicurezza

In **Impostazioni**, alla voce «Copia di sicurezza», scegli una cartella: meglio su un altro disco, o una cartella che si copia da sola altrove (per esempio con Syncthing). Deve esserci già, e l'utente `eminenza` deve poterci scrivere.

Da lì Eminenza fa **una copia al giorno** e tiene quelle degli ultimi 7 giorni. Nella copia ci sono richieste, impostazioni, indexer ed elenco dei download. **Non ci sono i film e le serie.** Ci sono la chiave di TMDB e gli accessi agli indexer: non lasciarla dove la leggono altri.

Sotto la cartella c'è scritto com'è andata l'ultima, e «Fai una copia adesso» ne fa una subito. Se il disco è staccato la copia salta, Stato lo dice, e si riprova da soli.

Nella cartella Eminenza lascia un file nascosto, `.eminenza-copie`: serve a riconoscerla, così non scrive per sbaglio nella cartella vuota che resta sotto un disco staccato. Se manca, le copie si fermano finché non torna; se la cartella è davvero quella, premi «È la cartella giusta» nella pagina della copia di sicurezza. Se invece scegli una cartella nuova da Impostazioni, il file si mette da solo. Per ripristinare una copia non serve.

## Ripartire da una copia

Serve per una macchina nuova, un disco rotto, o per cambiare cartelle.

1. **Ferma l'Eminenza vecchia**, se c'è ancora: due non devono lavorare sugli stessi media.
2. Installa Eminenza da zero e apri la sua pagina.
3. Scegli **«Ho già una copia: ripristina»**. La copia può stare in una cartella della macchina, oppure la carichi dal browser.
4. Controlla le cartelle. Se i media adesso stanno altrove, scrivi i percorsi nuovi: Eminenza li cambia dappertutto, ma **i file li sposti tu, prima**. La pagina dice quanti ne trova e quanti ne mancano.
5. Premi «Ripristina». Eminenza riparte con i dati della copia.
6. **Non parte ancora niente da solo.** Guarda i file che mancano: se il loro disco è staccato, collegalo prima. Poi scegli:
   - **«Riprendi»**: Eminenza riparte, e i file che mancano restano mancanti.
   - **«Riprendi e riscarica quello che manca»**: vedi prima che cosa si può riavere e quanto spazio serve, poi confermi.

   I torrent delle richieste eliminate continuano a seminare fino al rapporto minimo. Prima di «Riprendi» non se ne va nessuno; dopo, si tolgono da soli con i file solo quelli che Eminenza ha riletto e trovato interi.

   Puoi farlo anche più avanti, o se si rompe un disco: Impostazioni, sotto «Copia di sicurezza», «Copie e file della libreria», poi **«Controlla i file della libreria»**.

   **I download a metà restano in pausa, e li fai ripartire tu da Download. Prima di riprenderne uno guarda che cosa c'è al suo posto**: se nel frattempo il file era stato finito o cambiato, riprendendolo Eminenza ci scrive sopra ([che cosa guardare](guida.md#dopo-un-ripristino)).

Quello che è successo dopo la copia non c'è. I dati che c'erano prima nella cartella non si cancellano: finiscono in `messi-da-parte`. Le copie di sicurezza fatte prima restano nella loro cartella: Eminenza non le toglie più da sola, cancellale tu quando non servono.

**Se la pagina del primo avvio non compare**, nel file di configurazione c'è già scritto chi scarica o chi cerca. Metti un `#` davanti alle righe `DOWNLOADER`, `INDEXERS`, `INDEXER`, `QBT_…` e `PROWLARR_…`, e parti con una cartella dei dati vuota. Le scelte tornano con la copia; dopo il ripristino rimetti le righe con indirizzi e chiavi di qBittorrent e Prowlarr, che nella copia non ci sono.

## Spostare i dati

Con lo stesso programma, su un'altra cartella o un altro disco:

```sh
systemctl stop eminenza
cp -a /var/lib/eminenza /srv/eminenza-dati
nano /etc/eminenza/eminenza.env
systemctl start eminenza
```

Nel file cambia la riga `DATA_DIR=/srv/eminenza-dati`. La cartella nuova non deve esistere prima della copia. Quando tutto funziona cancella quella vecchia.

I media sono un'altra cosa: il database ricorda dove stanno, quindi non basta spostare i file. Per cambiare le loro cartelle fai una copia di sicurezza, sposta i file e [riparti da lì](#ripartire-da-una-copia).

## Disinstallare

```sh
eminenza-ctl disinstalla
```

toglie il servizio e il programma. **Dati, media e configurazione restano**, e il comando dice dove. In `/etc/eminenza` c'è ancora la chiave di TMDB: se non serve più, cancella la cartella.

Per togliere un container di Proxmox intero: `pct stop 120` e poi `pct destroy 120`. Le cartelle dell'host restano; quello che stava nel disco del container no.

## Dove sta che cosa

| | |
|---|---|
| programma | `/opt/eminenza/eminenza` |
| programma di prima | `/opt/eminenza/prima/` |
| configurazione | `/etc/eminenza/eminenza.env`; tutte le variabili sono in [`.env.example`](../.env.example) |
| dati | `/var/lib/eminenza`, o la cartella scelta |
| servizio | `/etc/systemd/system/eminenza.service` |
| registro | `journalctl -u eminenza` |

Dopo una modifica alla configurazione: `systemctl restart eminenza`. Quello che si salva dalla pagina Impostazioni vince su quello che c'è nel file.
