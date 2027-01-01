# Usare Eminenza

Questa guida è per chi apre Eminenza per la prima volta. Non serve conoscere altri programmi simili: le parole difficili sono spiegate [in fondo](#10-parole).

Per installarla, aggiornarla o spostarla c'è [installazione.md](installazione.md). I nomi fra «virgolette» sono quelli che si leggono sullo schermo. I valori «di base» sono quelli di un'Eminenza appena installata: chi l'ha installata può averli cambiati, e quelli veri si leggono in **Stato**, alla voce «Configurazione in uso».

**Indice**

1. [Il primo giro](#1-il-primo-giro)
2. [Chiedere film e serie](#2-chiedere-film-e-serie)
3. [Come Eminenza sceglie una release](#3-come-eminenza-sceglie-una-release)
4. [Scegliere a mano](#4-scegliere-a-mano)
5. [Download](#5-download)
6. [Indexers e solver](#6-indexers-e-solver)
7. [Guardare](#7-guardare)
8. [Impostazioni e Stato](#8-impostazioni-e-stato)
9. [Quando qualcosa non va](#9-quando-qualcosa-non-va)
10. [Parole](#10-parole)

**Due avvisi, prima di tutto**

- **Vuoi modificare un video della libreria? Lavora su una copia.** Il file in libreria e quello dei download di solito sono lo stesso file. Il perché e il come: [Modificare un video](#modificare-un-video-della-libreria).
- **Hai ripristinato una copia di sicurezza? Prima di riprendere a mano un download a metà, guarda che cosa c'è al suo posto.** Il perché e il come: [Dopo un ripristino](#dopo-un-ripristino).

## 1. Il primo giro

Serve almeno un indexer, cioè un posto dove cercare. Se non ce n'è nessuno, parti da [Indexers e solver](#6-indexers-e-solver).

1. **Cerca.** Scrivi il titolo in «Cerca film e serie», in alto. Bastano due lettere per avere i suggerimenti. Con un anno in fondo, per esempio `Titolo 2021`, restano solo i titoli di quell'anno.
2. **Apri la scheda** del film: trama, cast, trailer, dove guardarlo in streaming.
3. **Premi «Richiedi».** Da qui fa tutto Eminenza: interroga gli indexer, sceglie la release, la scarica. Se il pulsante dice «Cerca e scegli», la release la scegli tu: vedi [Scegliere a mano](#4-scegliere-a-mano).
4. **Guarda a che punto è.** La scheda mostra lo stato e la percentuale. Il torrent si vede in **Download**.
5. **Aspetta che arrivi in libreria.** A download finito Eminenza mette il file nella cartella dei film, con un nome ordinato. Il torrent resta a seminare. Lo stato diventa «Disponibile».
6. **Guardalo.** Nella scheda compare «Guarda». Se ti fermi a metà, lo ritrovi nella Home, in «Continua a guardare».

Se il film non è ancora uscito la ricerca parte da sola dopo l'uscita. La data è quella che dà TMDB, che di solito è quella del cinema: **un film ancora in sala si cerca già**, e spesso all'inizio non c'è niente di buono.

Gli stati sulle locandine:

| Stato | Che cosa vuol dire |
|---|---|
| «Richiesto» | la richiesta c'è, la ricerca non ha ancora detto niente |
| «In ricerca» | sta cercando, o manca ancora qualcosa |
| «In attesa» | una serie che segui, senza niente da cercare adesso |
| «Non trovato» | nessuna release adatta; si riprova da soli |
| «Da scegliere» | ci sono release adatte e la scelta è tua |
| «In download», con la percentuale | sta scaricando |
| «Scaricato» | finito, sta per entrare in libreria |
| «Disponibile» | è tutto in libreria |
| «Parziale» | una parte è in libreria, il resto no |
| «Bloccato», «Import non riuscito», «Torrent scomparso», «Invio rifiutato» | un problema: vedi [Quando qualcosa non va](#9-quando-qualcosa-non-va) |

## 2. Chiedere film e serie

### Un film

Dalla scheda, «Richiedi». Accanto ci sono due menu, che valgono solo per quel titolo:

- **Qualità**: «Qualità: automatica» segue le Impostazioni; «Qualità: 1080p» non va mai oltre; «Qualità: 2160p anche se pesante» prende il 2160p quando c'è, anche se supera il limite di peso.
- **Scelta**: «Scelta: automatica» oppure «Scelta: la faccio io».

Dopo la richiesta i menu restano e si salvano da soli. Una qualità nuova vale dalle ricerche dopo: quello che hai già non cambia.

### Una serie

Sotto la trama c'è «Quali stagioni vuoi?»:

- «Tutte le stagioni»;
- «Solo l'ultima»;
- «Scelgo io», e spunti quelle che vuoi.

Accanto c'è **«Segui le future stagioni»**. Conta più di quanto sembri:

- **acceso**: le puntate nuove si cercano dopo l'uscita, e le stagioni nuove si aggiungono da sole;
- **spento**: si cercano **solo le puntate già uscite quando hai fatto la richiesta**. Quelle che escono dopo no, neanche della stessa stagione.

Se hai già una serie, «Aggiungi altre stagioni» ne chiede altre.

Di una puntata nuova si comincia a cercare 12 ore dopo la data di uscita.

### Una puntata sola

Non c'è una richiesta automatica per una puntata sola: la cerchi e la scegli tu.

1. Nella scheda della serie apri la stagione. Se la serie non l'hai richiesta, usa «Esplora le puntate».
2. Sulla riga della puntata premi «Cerca torrent».
3. Nell'elenco premi «Usa questa», leggi il piano e conferma. Se la serie non era fra le richieste, ci entra adesso.

### Gli speciali

Gli speciali sono le puntate fuori dalle stagioni. Hanno un elenco loro nella scheda, «Speciali», e **non si cercano mai da soli**: si prendono come una puntata sola, con «Cerca torrent».

### Hai già il torrent

Nella scheda di un titolo che non hai richiesto c'è «Hai già il torrent? Aggiungilo a mano»; in uno richiesto, «Aggiungi un torrent…». Puoi dare un magnet, l'indirizzo di un file `.torrent`, il file, oppure un torrent che è già in Download. Per una serie dici che cosa contiene, o lasci «Leggilo dal nome del torrent». Poi «Mostra il piano»: prima della conferma non succede niente.

### La Lista

La **Lista** tiene i titoli che ti interessano, richiesti o no. Non scarica niente. Si aggiunge un titolo col `+` sulla locandina, o con «Aggiungi alla lista» nella scheda.

### Esplora

**Esplora** serve quando non sai che cosa guardare. Scegli film o serie, un genere, un ordine («Popolari», «Più votati», «Novità», «In uscita») e un filtro: «Tutti», «Solo italiani», «In streaming in Italia» (il paese è quello scelto in Impostazioni). «In tendenza» c'è solo senza genere e senza filtro.

### La Libreria

**Libreria** elenca tutto quello che hai chiesto, anche quello che non è ancora arrivato. In alto i filtri: «Tutti», «Disponibili», «In arrivo», «Problemi» e, quando serve, «Da scegliere».

## 3. Come Eminenza sceglie una release

Di uno stesso film in giro ci sono molte versioni: ognuna è una *release*. Eminenza legge il nome di ciascuna, butta quelle che non vanno e mette in fila le altre.

### Prima: che cosa non passa

- **Quello che non è in italiano.** Serve l'audio italiano, scritto nel nome: `ITA`, `ITALIAN`, `MULTi-ITA`. Una release in italiano prende 100 punti, una che non lo è −10000, e sotto 1 punto non si prende. I soli sottotitoli italiani (`SUB ITA`) non bastano. `MULTi` da solo, senza dire quali lingue, non basta. Fa eccezione un titolo nato in italiano: lì una release senza nessuna lingua nel nome può essere accettata.
- **Un altro titolo**, un altro anno (è ammesso un anno di scarto), un'altra puntata.
- **Le registrazioni dal cinema**, l'audio preso in sala (`MD`, `LD`), le sorgenti `HDTV` e `DVD`, e di base i `Remux`, che sono copie intere del disco.
- **Quello che supera la qualità massima.** Si sceglie in Impostazioni, una per i film e una per le serie. Di base è 2160p per tutti e due.

### Poi: la fila

Fra quelle che passano, conta in quest'ordine:

1. **Risoluzione e peso insieme**: prima da 1080p in su entro il limite di peso; poi da 1080p in su oltre il limite; poi sotto il 1080p. Quindi **mai sotto il 1080p solo per risparmiare spazio**.
2. Il punteggio.
3. La risoluzione: 2160p, 1080p, 720p.
4. Chi scrive `ITA` nel nome, prima di chi lo lascia capire.
5. Il codec: HEVC e AV1 prima di H.264, perché a parità di qualità pesano meno.
6. La sorgente: Bluray, poi WEB.
7. I seeder: più sono, meglio è. **Contano per ultimi**: servono a scegliere fra due release uguali nel resto.

### Il limite di peso

È una **preferenza**: una release più pesante si prende solo se non ce n'è una entro il limite. Si cambia con «Bitrate massimo preferito»: il valore è per un 1080p in H.264, il resto si calcola da lì. Coi valori di base:

| | H.264 | HEVC e AV1 |
|---|---|---|
| 2160p | 37,5 Mbit/s, circa 15,7 GiB l'ora | 24,4 Mbit/s, circa 10,2 GiB l'ora |
| 1080p | 12 Mbit/s, circa 5 GiB l'ora | 7,8 Mbit/s, circa 3,3 GiB l'ora |
| 720p | 6 Mbit/s, circa 2,5 GiB l'ora | 3,9 Mbit/s, circa 1,6 GiB l'ora |

Per l'**animazione** il limite è la metà, perché si comprime meglio. Per una serie conta la durata della puntata; il peso di un pacchetto si divide per le puntate che ha.

### Le serie: pacchetto o puntate

- **Stagione finita**: prima il pacchetto intero della stagione; se non c'è, le puntate una per una.
- **Stagione in corso**: le puntate, man mano che escono.

### Perché a volte aspetta

- **Non è ancora uscito.** La scheda dice la data.
- **Un indexer non ha risposto** e quello che c'è supera il limite di peso: aspetta, perché quello muto poteva averne una migliore. Una ricerca andata male si ripete dopo mezz'ora.
- **Non c'è niente di adatto.** La scheda dice «Nessuna release», la locandina «Non trovato». Si riprova ogni 6 ore per 3 giorni, poi una volta al giorno fino a due settimane, poi una volta a settimana. Dopo 90 giorni per le puntate, e 180 per i film, smette. «Cerca ora» fa ripartire tutto da capo.

### Quando sostituisce da sola

- **Un download bloccato**: nessun progresso per più di 6 ore e, fra chi è collegato, non c'è una copia intera. Se nell'ultima ricerca c'è un'altra release accettata, prende quella e scarta la prima. Se non c'è, il torrent resta e si cerca ancora. Un torrent aggiunto a mano non si sostituisce mai.
- **Un pacchetto arrivato dopo le puntate**: quando è completo, e da 1080p in su, prende il loro posto. Le puntate che hai scelto a mano restano.
- **Un titolo con «Qualità: 2160p anche se pesante»** preso mentre un indexer non rispondeva: si ricerca da solo, e si sostituisce se arriva di meglio.
- **«Sostituzioni automatiche»**, in Impostazioni: di base spente. Accese, cercano un 1080p per quello che in libreria è sotto: una sostituzione alla volta, due al giorno al massimo.

In tutti i casi quello che è in libreria resta al suo posto finché il nuovo non è arrivato e importato.

Su un titolo con «Scelta: la faccio io» niente di tutto questo: non parte nessuna release che non hai scelto tu.

## 4. Scegliere a mano

### Le due strade

- **Per tutti i titoli nuovi**: in Impostazioni, «Scelta della release» su «La scelgo io». I titoli che hai già non cambiano. Da allora al posto di «Richiedi» c'è «Cerca e scegli».
- **Per un titolo solo**: nella sua scheda, il menu «Scelta: la faccio io». Vale prima o dopo la richiesta, e si torna indietro con «Scelta: automatica».

Se cambi un titolo che sta già scaricando, niente si ferma e niente si toglie: cambia solo chi decide da ora in poi.

**Non serve cambiare niente per correggere una scelta sola.** «Release trovate» c'è anche sui titoli automatici.

### «Da scegliere»

Quando la ricerca trova qualcosa di adatto il titolo diventa «Da scegliere». Nella scheda c'è quante release ci sono e quante sono adatte, e il pulsante «Scegli…». Per una serie ogni stagione o puntata ha il suo. Le ritrovi tutte in **Libreria**, col filtro «Da scegliere».

![La scheda di un film da scegliere: il menu «Scelta: la faccio io», lo stato «Da scegliere» e il pulsante «Scegli…» accanto a quante release ci sono](schermate/scelta.webp)

Mentre aspetta te, la ricerca si ripete circa una volta al giorno, solo per aggiornare l'elenco.

### «Release trovate», riga per riga

Si apre con «Scegli…» o con «Release trovate» nella scheda. Se il titolo ha più voci (le stagioni, le puntate) ci sono delle schede in alto.

![La pagina «Release trovate» di un film: otto release con qualità, dimensione, seeder, punti ed esito in verde, giallo e rosso](schermate/release.webp)

*In questo esempio la qualità massima dei film è 1080p: per questo quella in 2160p è gialla. Titoli, nomi e numeri sono inventati, come in tutte le immagini.*

| Colonna | Che cosa dice |
|---|---|
| Release e indexer | il nome intero, e chi l'ha trovata. La freccetta ↗ apre la sua pagina sul sito |
| Qualità | sorgente e risoluzione |
| Dimensione | il peso; con «sopra il limite» supera quello preferito |
| Seeder | quanti ce l'hanno intera: con 0 probabilmente non si scarica |
| Leecher | quanti la stanno scaricando |
| Punti | 100 in italiano, −10000 no |
| Esito | la decisione di Eminenza, col motivo |

L'elenco parte **in ordine di scelta**: in cima c'è quella che prenderebbe Eminenza. Un clic su un'intestazione ordina per quella colonna, un secondo clic inverte. «Torna all'ordine di scelta» rimette com'era. Sul telefono c'è «Ordina per».

I colori e le parole dell'esito:

| Colore | Parola | Che cosa vuol dire |
|---|---|---|
| verde | «accettata» | va bene: la può prendere anche da sola |
| giallo | «scartata», «esclusa» | non la prende da sola, ma a te potrebbe andare: qualità oltre il massimo, sorgente non ammessa, pacchetto parziale |
| giallo | «scartata prima» | era stata presa e poi tolta, per esempio perché bloccata |
| giallo | «omonima?» | il nome non ha l'anno: può essere un altro titolo con lo stesso nome |
| rosso | «scartata», «esclusa» | quasi certamente non è quello che cerchi: un'altra lingua, un altro titolo, un'altra puntata |
| grigio | | una ricerca vecchia, di cui non si sa il motivo |

Sotto l'esito c'è il motivo. I più comuni:

| Motivo | In parole semplici |
|---|---|
| punteggio -10000 sotto il minimo 1 | non è in italiano |
| punteggio 0 sotto il minimo 1 | di solito, solo i sottotitoli sono in italiano |
| 2160p: per i film il massimo è 1080p | supera la qualità massima |
| sorgente HDTV non ammessa | viene da una registrazione TV (o CAM, DVD, Remux) |
| audio MD (doppiaggio in sala) | audio registrato al cinema |
| anno 2019, cercato 2021 (±1) | è un altro film |
| contiene S01E05, cercato S01E04 | è un'altra puntata |
| pacchetto parziale (5 di 10 episodi) | ha solo una parte della stagione |

Sopra l'elenco c'è «Rifai la ricerca». Leggi la riga accanto: **su un titolo automatico che non ha ancora niente, invia anche la migliore**; altrimenti aggiorna solo l'elenco.

### Prenderne una

- «Usa questa» su una accettata. «Accetta comunque» su una scartata: decidi tu, anche contro le regole.
- «Annulla scelta» la trovi dopo, sulla release che ha appena preso il posto di un'altra.

Se la voce non ha ancora niente, la release parte. Se ha già un download, prima vedi **il piano**.

### Cambiare una release già presa

1. Apri «Release trovate» e premi «Usa questa» su quella nuova.
2. Eminenza avvisa: «La voce ha già un download». Premi «Sostituisci: mostrami il piano».
3. Leggi il piano: dice che cosa si scarica, che cosa si sostituisce e che cosa andrà via. Vale 20 minuti, e finché non confermi non cambia niente.
4. Conferma con «Sì, sostituisci e usa questa».

![La finestra «Usare questa release?» col piano: che torrent si scarica, quale si sostituisce e dove andrà il file](schermate/piano.webp)

Che fine fanno quelli di prima:

| La vecchia era… | Il suo file in libreria | Il suo torrent |
|---|---|---|
| ancora in download | non c'era | si ferma subito, e si toglie |
| già in libreria | resta finché la nuova non è importata; poi va via | sotto il rapporto minimo resta a seminare fin lì, poi si toglie da solo coi file; se il minimo c'è già, si toglie |

Se l'import della nuova non riesce, la vecchia resta. I file che servono a un altro torrent non si cancellano mai.

### Tornare indietro

- **Prima che la nuova entri in libreria**: «Annulla scelta» sulla release in cima. La nuova va via e non si riprende da sola; quella che è in libreria resta. Se quella di prima era ancora in download, di solito il suo torrent è già stato tolto e non si può tornare indietro: scegli un'altra release con «Usa questa».
- **Dopo**: la vecchia è ancora nell'elenco. Premi «Usa questa» su di lei: si riscarica e fa il giro al contrario. Se il suo torrent sta ancora seminando fino al minimo, prima bisogna aspettare che finisca. Da un pacchetto non si torna così a una puntata sola.

### Un pacchetto al posto delle puntate

In «Release trovate» vai sulla scheda della stagione e premi «Usa questa» su un pacchetto. Il piano dice quali puntate ha, quali mancano e quali si sostituiscono. Se non le ha tutte, quelle che nessuno ha si continuano a cercare.

Per un torrent con più stagioni il pulsante è «Prendi la serie completa».

Di un magnet il contenuto non si sa finché non parte: in quel caso il piano lo dice.

### La qualità di un titolo solo

È il menu della qualità nella scheda, spiegato [qui](#un-film). In «Release trovate» puoi comunque prendere a mano una release che la supera.

## 5. Download

La pagina elenca i torrent del motore di Eminenza. Con qBittorrent al posto del motore integrato, i torrent si guardano in qBittorrent e questa pagina porta lì. Gli stati, il rapporto e la semina descritti qui valgono per il motore integrato.

I filtri in alto: «Tutti», «In download», «In semina», «In coda», «In pausa», «Completati», «Errore». Un clic su un torrent apre il dettaglio, con le schede «Generale», «File», «Peer» e «Tracker». Sul telefono un tocco lo apre e una pressione lunga lo seleziona; sul computer si scelgono più torrent con Ctrl o Maiusc.

![La pagina Download col dettaglio di un torrent aperto sulla scheda «Generale»](schermate/dettaglio.webp)

### Gli stati

| Stato | Che cosa succede |
|---|---|
| «cerca i metadati» | un magnet che cerca qualcuno che gli dica quali file ha |
| «in download» | sta scaricando |
| «in stallo» | vorrebbe scaricare, ma adesso nessuno gli manda niente |
| «in coda» | aspetta il suo turno («Download insieme», in Impostazioni) |
| «in pausa» | l'hai fermato tu, o viene da una copia ripristinata |
| «in controllo» | rilegge i file sul disco |
| «in semina» | è completo, e lo manda agli altri |
| «semina conclusa» | ha raggiunto il rapporto massimo: torrent e file restano |
| «in condivisione» | la sua richiesta è stata eliminata: semina fino al minimo, poi va via coi file |
| «file mancanti» | un file non c'è più, **oppure c'è ma è diverso**: è fermo |
| «disco dei download assente» | il disco è staccato |
| «scrittura non riuscita» | il disco è pieno o ha dato un errore |
| «file di un altro torrent» | al suo posto ci sono file non suoi: non scrive niente |
| «torrent non valido» | non si può usare: scegli un'altra release |

### I pulsanti

- **«Pausa»** e **«Riprendi»**. «Riprendi» su una semina conclusa la fa ricominciare, oltre il massimo.
- **«Ricontrolla»** rilegge ogni pezzo sul disco. Su un torrent fermo per file mancanti non scarica niente: se i file sono tornati riparte, se no resta fermo. **Su un torrent attivo, un pezzo diverso da com'era si riscarica, sopra quello che c'è.**
- **«Scarica di nuovo»** c'è solo con «file mancanti» e «scrittura non riuscita». Controlla quello che c'è e riscarica il resto, **nello stesso posto**. Prima di premerlo chiediti se il file manca davvero o se l'hai cambiato tu.
- **«Elimina…»** toglie i torrent aggiunti a mano. Quello di una richiesta si toglie eliminando la richiesta.

### Il rapporto

Il *rapporto* è quanto hai mandato diviso quanto hai scaricato: a 1 hai restituito tutto.

- **«Rapporto minimo»**, di base 1. Non fa togliere niente da solo: arrivato al minimo, un torrent continua a seminare. Conta quando elimini o sostituisci: sotto il minimo il torrent resta, per finire di restituire.
- **«Rapporto massimo»**, di base nessuno. Arrivato lì il torrent smette di seminare; lui e i suoi file restano.

Valgono anche per i torrent aggiunti a mano.

### Eliminare, e che cosa resta sul disco

Dalla scheda: «Elimina tutto…» per una serie, «Elimina…» per un film. Ogni stagione e ogni speciale ha il suo «Elimina». Ci sono tre modi:

| Modo | Richiesta | File in libreria | Torrent | File scaricati |
|---|---|---|---|---|
| «Elimina tutto» | via | via | via | via |
| «Tieni i file» | via | restano | via, smette subito di seminare | restano |
| «Solo la richiesta» | via | restano | resta, e diventa *orfano* | restano |

Con «Elimina tutto», un torrent sotto il minimo di norma resta «In background fino al minimo (consigliato)» e poi va via da solo coi file. «Rimozione forzata subito» lo toglie ora. Un torrent non finito va via subito. Il piano, prima della conferma, elenca i file.

Se elimini l'ultima stagione di una serie che segui, ti chiede se continuare a seguirla.

Gli *orfani*, cioè i torrent senza richiesta, stanno nella pagina **Orfani**: da lì si collegano a un titolo o si rimuovono.

### Aggiungere un torrent a mano

In Download, «Aggiungi torrent»: un magnet, un indirizzo o un file. Si scarica e semina come gli altri, ma **non va in libreria** finché non è di un titolo. Per darglielo: nel dettaglio, «Collega a una richiesta…».

C'è anche la pagina **Cerca torrent**: una ricerca libera su tutti gli indexer, senza i filtri delle richieste. Lì «Scarica» aggiunge il torrent senza richiesta.

### Modificare un video della libreria

**Lavora sempre su una copia.** Quando libreria e download stanno sullo stesso disco, il video in libreria e quello del torrent sono **lo stesso file con due nomi** (un *hardlink*). Se cambi uno, cambi l'altro. Vale per tutto quello che riscrive il file: tagliarlo, aggiungere una traccia, cambiare i titoli interni.

Che cosa succede se lo modifichi sul posto:

- il torrent non ha più i dati giusti: se cambia il peso, si ferma in «file mancanti» e non semina più;
- se il peso resta uguale Eminenza **non se ne accorge**, e «Ricontrolla», o il controllo che fa da sola dopo uno spegnimento brusco, possono **riscrivere il file com'era**: la tua modifica si perde.

Come si fa:

1. Copia il video in un'altra cartella, fuori da download e libreria.
2. Modifica la copia.
3. Se la vuoi in libreria, **prima togli di lì il file vecchio, poi metti la copia** con lo stesso nome. Non copiarla sopra: scriveresti di nuovo nel file dei download.

Da quel momento sono due file, e occupano spazio tutti e due. **Con quel nome, per Eminenza la tua copia è il file del titolo**: «Elimina tutto», o una release nuova al suo posto, la tolgono. Tienine un'altra altrove. Per i sottotitoli non serve toccare il video: basta un file `.srt` accanto, con lo stesso nome.

### La porta, UPnP e la spia

Gli altri ti trovano meglio se possono collegarsi loro a te. Per questo serve una porta aperta sul router. Senza, si scarica lo stesso ma da meno persone.

- **UPnP** chiede al router di aprirla. Si accende in Impostazioni, «Apri la porta sul router (UPnP)»; la pagina del primo avvio lo propone già.
- Con «Porta dei peer» a 0 la porta la sceglie Eminenza. «Cambia porta» ne cerca un'altra.
- Se il router non conosce UPnP, scegli tu un numero e aprilo nelle pagine del router, TCP e UDP.

La **spia** in fondo alla pagina Download è accesa solo se negli ultimi 10 minuti qualcuno è entrato davvero da fuori. Spenta **non** vuol dire chiusa: forse non è ancora entrato nessuno. Passaci sopra col mouse per il motivo.

Nella stessa barra può comparire «freno»: i download rallentano da soli, perché il disco o la memoria non stanno al passo. Passa da solo.

## 6. Indexers e solver

Un *indexer* è un sito, o un servizio, dove Eminenza cerca. Ce ne sono di due specie: quelli di un Prowlarr che hai già, e quelli integrati, che si aggiungono nella pagina **Indexers**. Quali cercano lo decide chi installa, e la pagina lo dice in alto. Eminenza non ne consiglia nessuno: usa quelli da cui hai il diritto di scaricare.

### Aggiungerne uno

1. In **Indexers**, la prima volta, «Scarica il catalogo».
2. Cerca per nome, o filtra per italiano, pubblico, privato.
3. «Aggiungi…». Di solito non c'è niente da cambiare.
4. «Prova e aggiungi»: parte una ricerca di prova, e **si aggiunge solo se trova qualcosa**.

Dopo, nella tabella, si può spegnere senza eliminarlo, riprovare con «Prova», cambiare il tempo di attesa. Nella tabella c'è anche com'è andata l'ultima ricerca.

### Quelli con accesso

La colonna dell'accesso dice «libero» o «serve un account». Nel secondo caso il modulo chiede le credenziali, e dice a quali indirizzi possono andare. Se il sito le rifiuta Eminenza **non insiste**, per non farti bloccare: correggile e premi «Prova».

Quelli che chiedono un captcha per entrare non si possono ancora usare.

### Gli aggiornamenti del catalogo

Il catalogo si controlla da solo una volta al giorno. Se cambia la definizione di un indexer senza login, e il dominio è lo stesso, si aggiorna da sola. Negli altri casi aspetta te: «Vedi differenze», poi «Applica» o «Lascia com'è». **Guarda sempre se cambia l'indirizzo**: è lì che vanno le tue credenziali.

«Definizioni tue» serve a caricare un file `.yml` scritto da te.

### Il solver

Alcuni siti mostrano una verifica («sei un essere umano?») che un programma non passa. Il *solver* è un programma a parte, FlareSolverr o Byparr, che apre il sito con un browser vero. Non è dentro Eminenza.

1. Installalo su una macchina della rete di casa.
2. In Impostazioni scrivi il suo indirizzo in «Indirizzo del solver», per esempio `http://192.168.50.50:8191`.
3. Lascia il solver dell'indexer su `auto`: lo usa solo quando serve. `always` lo usa sempre, `never` mai.

Gli indexer di Prowlarr usano il solver di Prowlarr, non questo.

## 7. Guardare

Il player serve a vedere film e puntate della libreria nel browser.

### Che cosa serve

**ffmpeg** (con ffprobe) sulla macchina di Eminenza. Di solito lo trova da sola; se manca, il player resta spento e **Stato** lo dice.

Il video **non si converte mai**: si converte solo l'audio, quando il browser non lo legge. Quindi un browser che non conosce il codec del film (succede con HEVC) non lo apre. Prova un altro browser o un altro dispositivo.

I film che vanno preparati da ffmpeg si vedono al massimo in due insieme. Quelli che il browser legge da solo non contano.

### I comandi

| Tasto | Che cosa fa |
|---|---|
| Spazio | pausa e ripresa |
| ← → | indietro e avanti di 10 secondi |
| I | informazioni sul video |
| Esc | chiude |
| Pag↑ Pag↓, Home, Fine | sulla barra: avanti e indietro di un minuto, inizio, fine |

Col mouse, un clic sul film lo mette in pausa. Coi pulsanti: la puntata prima e dopo, «Muto» e volume, «Picture in picture» (il film in una finestrella), «Trasmetti» (solo se il browser trova uno schermo), «Audio e sottotitoli», «Schermo intero».

### Audio e sottotitoli

Il pannello «Audio e sottotitoli» ha le tracce del file, i sottotitoli con la loro dimensione, la velocità e «Informazioni sul video». Oltre a quelli dentro il video si vedono i file di sottotitoli accanto. La lingua che scegli resta per la puntata dopo.

![Il player in pausa col pannello «Audio e sottotitoli» aperto: tracce audio, sottotitoli, dimensione e velocità](schermate/pannello.webp)

### Riprendere

Eminenza ricorda dov'eri. Con «Guarda» ti chiede se riprendere da lì o ricominciare «Dall'inizio». Il punto è **uno solo per tutta la casa**: non ci sono profili.

**«Continua a guardare»**, nella Home, tiene i titoli cominciati. Il ▶ riprende senza chiedere. La × toglie il titolo dalla riga. Un film visto fin quasi alla fine esce da solo; una serie passa alla puntata dopo, se c'è in libreria.

### La puntata dopo

Verso la fine compare un riquadro col conto alla rovescia, e la puntata dopo parte da sola. Dopo tre di fila senza toccare niente chiede «Stai ancora guardando?».

### Dal telefono

- Un tocco mostra o nasconde i comandi, e non mette in pausa. Due tocchi sul lato sinistro o destro saltano di 10 secondi.
- **Fermo in pausa per 3 minuti il player si chiude da solo**, così lo schermo si può spegnere. Il punto è salvato.
- Eminenza si può mettere nella schermata Home dal menu del browser, e si apre come un'app.

## 8. Impostazioni e Stato

### Impostazioni

Si arriva dal menu in alto a destra. Accanto a ogni voce c'è «subito» o «al riavvio»: quelle al riavvio aspettano «Riavvia ora» o «Riavvia…», in fondo. Premi «Salva»: se un valore non va, non si salva niente. Una casella «Usa il…» toglie il tuo valore e rimette quello di partenza.

In cima, **«Chiave e cartelle»**: la chiave di TMDB, le cartelle di download, film e serie, e quella della copia di sicurezza. Cambiare una cartella **non sposta i file**.

![Impostazioni: «Scelta della release», «Qualità massima» e «Bitrate massimo preferito» con la tabella dei limiti](schermate/impostazioni.webp)

| Voce | Che cosa fa | Di base |
|---|---|---|
| «Tema» | i colori di tutte le pagine | Blu notte |
| «Limite di download», «Limite di upload» | velocità massima di tutti i torrent insieme | 0, nessun limite |
| «Rapporto minimo» | quanto restituire prima che un torrent si possa togliere | 1 |
| «Rapporto massimo» | quando smettere di seminare | 0, nessun massimo |
| «Download insieme» | quanti alla volta, gli altri in coda | 0, nessuna coda |
| «Interfaccia di rete» | da dove escono i torrent, per esempio una VPN. Se non c'è, il motore non scarica | «Nessun vincolo» |
| «Server DNS» | obbligatorio se scegli un'interfaccia | vuoto |
| «Porta dei peer» | la porta a cui si collegano gli altri | 0, la sceglie Eminenza |
| «Apri la porta sul router (UPnP)» | chiede al router di aprirla | spento; la pagina del primo avvio propone di sì |
| «uTP accanto a TCP» | un secondo modo di parlare coi peer, più gentile col resto della rete | spento |
| «Cifratura» | «Solo cifrata» trova meno peer | «Preferisci cifrata» |
| «Connessioni in tutto» | più connessioni, più memoria | 400 |
| «Per torrent che scarica» | | 80 |
| «Per torrent in semina» | | 10 |
| «Scelta della release» | chi sceglie, per i titoli nuovi | automatica |
| «Qualità massima» | oltre non si prende da sola; una per i film e una per le serie | 2160p |
| «Bitrate massimo preferito» | il limite di peso ([spiegato qui](#il-limite-di-peso)) | 12 Mbit/s |
| «Sostituzioni automatiche» | cerca un 1080p per quello che è sotto | spente |
| «Spazio minimo per le sostituzioni automatiche» | sotto questo spazio libero si rimandano | 20 GiB |
| «Ogni quante ore ricercare le voci sotto 1080p» | | 168, una settimana |
| «Indirizzo del solver» | vedi [Il solver](#il-solver) | vuoto |
| «Regione» | il paese per streaming e date di uscita | IT |
| «Lingua originale delle righe italiane» | per le righe italiane della Home e il filtro di Esplora | it |
| «Guardare nel browser» | accende il player | acceso |
| «Buffer del player» | quanto disco può usare chi guarda | 4 GiB |
| «Percorso di ffmpeg», «Percorso di ffprobe» | solo se Eminenza non li trova | vuoto |

In fondo, **«Copie e file della libreria»** porta alle copie di sicurezza: una al giorno, e restano gli ultimi 7 giorni. Dentro ci sono richieste, impostazioni, indexer ed elenco dei download, **non i video**. Ci sono anche le chiavi: tieni la cartella per te. Come si accendono e si ripristinano: [installazione.md](installazione.md#copia-di-sicurezza).

### Stato

In cima dice «Tutto a posto», oppure che cosa c'è da guardare, col collegamento alla pagina giusta. «Ricontrolla» rifà il giro.

| Parte | Che cosa dice |
|---|---|
| I riquadri | da quanto è accesa, l'ultimo riavvio, memoria, spazio libero, torrent |
| «Connessioni» | TMDB, motore torrent, solver, indexer: chi risponde e chi no |
| «Prossime ricerche» | che cosa cercherà da sola, e quando |
| «Giri automatici» | com'è andato l'ultimo controllo dei download e delle ricerche |
| «Programma» | la versione, e altri dati utili se chiedi aiuto |
| «Player» | se ffmpeg c'è, e quanti film sono aperti |
| «Configurazione in uso» | tutti i valori, anche quelli che non si cambiano dalle pagine |

Password e chiavi non compaiono mai: si dice solo se ci sono.

## 9. Quando qualcosa non va

**Il primo posto da guardare è Stato**: dice da solo i problemi che conosce.

### Non trova niente

- **Gli indexer rispondono?** In **Indexers** guarda l'ultima ricerca di ognuno e premi «Prova».
- **Apri «Release trovate».** Se è vuoto nessuno ha quel titolo. Se ci sono righe rosse o gialle, il motivo è scritto lì.
- **È troppo presto?** Un film ancora al cinema si cerca, ma di solito c'è poco di buono.
- **La serie non la segui?** Le puntate uscite dopo la richiesta non si cercano: accendi «Segui le future stagioni».
- **Prova con altre parole** in **Cerca torrent**: lì non ci sono filtri.

### Trova solo in inglese

È voluto: senza audio italiano Eminenza aspetta. Se ti va bene lo stesso, in «Release trovate» usa «Accetta comunque». Per avere l'italiano, lascia la richiesta dov'è: si riprova da sola.

### È bloccato

Non scarica da più di 6 ore e a chi è collegato manca qualche pezzo. Su un titolo automatico non devi fare niente: appena c'è un'altra release la prende. Su uno con la scelta a mano usa «Scegli un'altra…». Se sono **tutti** lenti, guarda la porta e, se l'hai scelta, l'interfaccia di rete.

### «Import non riuscito»

Il download è finito ma il file non è entrato in libreria. Nella scheda premi «Risolvi…»: c'è il motivo, ci sono le strade possibili, e a volte una è segnata «consigliata». Ognuna mostra il piano prima di fare qualcosa.

| Motivo | Che cosa fare |
|---|---|
| nella destinazione c'è già un altro file | spostalo o toglilo, se non serve, poi «Riprova l'import» |
| i file sono numerati senza dire la stagione | «Riconosci le puntate con TMDB» |
| numero e titolo di una puntata non vanno d'accordo | guarda i due piani, «Importa secondo i titoli» e «Importa secondo i numeri» |
| ci sono stagioni che non hai chiesto | prendile, o importa solo quella che volevi |
| la cartella non è scelta, o non ci si può scrivere | sistemala in Impostazioni o [sulla macchina](installazione.md#permessi-sui-media), poi «Riprova l'import» |
| è proprio la release sbagliata | «Scarta e cerca un'altra» |

### «Torrent scomparso»

Il torrent non è più fra i download, e il file non era ancora in libreria. Apri «Release trovate» e scegline un'altra. La stessa si può riprendere solo se il titolo è su «Scelta: la faccio io».

### Il player non parte

- **Non c'è «Guarda»**: il file non è ancora in libreria, oppure il player è spento. In Stato guarda la parte «Player».
- **Dice che il browser non riproduce quel video**: è il codec. Prova un altro browser, o prendi una release in H.264.
- **Dice che stanno già guardando in due**: riprova fra poco. Chi è in pausa lascia il posto.

### Il disco è staccato

In Download i torrent a metà dicono «disco dei download assente», quelli completi «file mancanti». **Non eliminare niente e non premere «Scarica di nuovo»**: i file sono ancora sul disco. Ricollegalo e riavvia Eminenza, da Impostazioni con «Riavvia…». Se dopo un torrent completo resta fermo, «Ricontrolla».

### «file mancanti»

Vuol dire che un file non c'è, **oppure che c'è ma non è più quello**. **Se lo dicono tutti insieme è il disco**: vedi qui sopra. Se è uno solo, prima di premere qualcosa guarda nella cartella:

- **l'hai spostato o rinominato**: rimettilo al suo posto, poi «Ricontrolla»;
- **l'hai modificato tu**: leggi [Modificare un video](#modificare-un-video-della-libreria). Se il peso è cambiato ed è ancora lo stesso file della libreria «Scarica di nuovo» si rifiuta, negli altri casi lo riscrive;
- **non c'è più e lo rivuoi**: «Scarica di nuovo».

### Dopo un ripristino

Ripristinata una copia di sicurezza, Eminenza **aspetta**: una striscia in alto lo dice in ogni pagina. Ricerche e controlli ripartono con «Riprendi», o con «Riprendi e riscarica quello che manca». I passi sono in [installazione.md](installazione.md#ripartire-da-una-copia).

**I download a metà restano in pausa anche dopo, e li fai ripartire tu. Prima di premere «Riprendi» su uno di loro, guarda che cosa c'è al suo posto.** La copia ricorda com'era il download quel giorno, non che cosa è successo dopo. Può darsi che poi sia finito, che il file sia in libreria, o che tu l'abbia modificato. Eminenza non lo controlla: ripreso, **scrive sopra quello che trova**.

Per ogni download a metà:

1. Apri il dettaglio, scheda «File», e leggi i nomi.
2. Cerca quei file nella cartella dei download.
3. Decidi:
   - **non ci sono, o sono proprio quelli lasciati a metà**: «Riprendi»;
   - **ci sono e si vedono bene, o non sai che cosa siano**: non riprendere. Mettine al sicuro una copia in un'altra cartella e guardala. Il titolo è già in libreria? Allora quel download non serve più.

Per sapere se un file dei download è anche in libreria, sulla macchina c'è `ls -l`: il numero dopo i permessi dice quanti nomi ha quel file. Con 2 o più **non riprendere**: scriveresti anche nel file della libreria.

## 10. Parole

| Parola | Che cosa vuol dire |
|---|---|
| **Release** | una versione di un film o di una puntata, con un nome che ne dice lingua, qualità e origine |
| **Torrent** | un modo di scaricare un file a pezzi da tante persone insieme |
| **Magnet** | un collegamento che indica un torrent senza contenerlo: i nomi dei file si sanno solo dopo |
| **Peer** | una persona collegata allo stesso torrent |
| **Seeder** | un peer che ha già tutto, e lo manda agli altri |
| **Leecher** | un peer che sta ancora scaricando |
| **Seminare** | mandare agli altri quello che si è scaricato |
| **Rapporto** | quanto hai mandato diviso quanto hai scaricato |
| **Tracker** | il servizio che dice chi ha un torrent |
| **Pacchetto** | una release con più puntate, di solito una stagione intera |
| **Speciale** | una puntata fuori dalle stagioni |
| **Indexer** | dove Eminenza cerca le release |
| **Solver** | un programma a parte che passa le verifiche di alcuni siti |
| **Hardlink** | due nomi per lo stesso file: occupa spazio una volta sola, e cambiarne uno cambia anche l'altro |
| **Import** | il passaggio di un download finito nella libreria |
| **Orfano** | un torrent che non è di nessuna richiesta |
| **Codec** | come è compresso il video: H.264 si vede ovunque, HEVC e AV1 pesano meno |
| **Bitrate** | quanti dati al secondo usa un video: più è alto, più pesa |
| **Remux** | la copia del disco senza ricomprimerla: la qualità più alta, e molto pesante |
| **TMDB** | il sito da cui arrivano titoli, trame e locandine |
| **ffmpeg** | il programma che prepara i film per il browser |
