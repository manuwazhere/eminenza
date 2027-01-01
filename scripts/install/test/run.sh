#!/bin/bash
# run.sh [NAME…]: the tests of the installation scripts, with no root and no
# network. Each one has namespaces of its own (user, mounts, processes, network):
# a small Debian in memory where root is this user, with /usr of this machine
# read only and the commands of shims/ in place of systemctl, apt-get, pct…
# With EMINENZA_BIN=FILE the real program is tried too.
set -u
PATH="$PATH:/usr/sbin:/sbin"
here=$(dirname -- "$(realpath -- "$0")")

if [ "${1:-}" != --inside ]; then
	unshare -Urmpfn --mount-proc true 2>/dev/null || { echo "qui non si possono fare gli spazi utente (unshare): prove non fatte" >&2; exit 3; }
	names=("$@")
	((${#names[@]})) || mapfile -t names < <(sed -n 's/^test_\([a-z0-9_]*\)().*/\1/p' "$here/run.sh")
	bad=0 good=0 skipped=0
	for n in "${names[@]}"; do
		out=$(unshare -Urmpfn --mount-proc --kill-child bash "$here/run.sh" --inside "$n" 2>&1)
		case $? in
		0) good=$((good + 1)); echo "ok    $n" ;;
		77) skipped=$((skipped + 1)); echo "salta $n" ;;
		*) bad=$((bad + 1)); echo "NO    $n"; printf '%s\n' "$out" | sed 's/^/      /' ;;
		esac
		[ -n "${VERBOSE:-}" ] && printf '%s\n' "$out" | sed 's/^/      /'
	done
	echo "riuscite $good, fallite $bad, saltate $skipped"
	exit $((bad > 0))
fi

# ---- inside the namespaces -------------------------------------------------

fail() { echo "FALLITA: $*"; exit 1; }
ip link set lo up || exit 1
mount -t tmpfs tmpfs /mnt || exit 1
R=/mnt/r
"$here/mkroot.sh" "$R" "$here/shims" || exit 1
cp "$here/mkroot.sh" "$R/mkroot.sh"
mkdir -p "$R"/{ct,root/s,state/web,etc/pve/lxc}
cp "$here"/../*.sh "$R/root/s/"
[ -n "${EMINENZA_BIN:-}" ] && cp "$EMINENZA_BIN" "$R/root/vero"
mkdir -p "$R/state/net/vmbr0"

SECRET=eyJhbGciOiJIUzI1NiJ9.SEGRETO.finto-1

# in_root COMMAND…: with a clean environment and the PATH that "pct exec" gives.
in_root() { chroot "$R" /usr/bin/env -i PATH=/shims:/sbin:/bin:/usr/sbin:/usr/bin EMINENZA_PROVA_NET=/state/net EMINENZA_ATTESA=${WAIT:-8} EMINENZA_ATTESA_RETE=2 "$@"; }
install_quiet() { in_root EMINENZA_SENZA_DOMANDE=1 "$@" bash /root/s/eminenza-install.sh; }
ctl() { in_root EMINENZA_SENZA_DOMANDE=1 bash /usr/local/sbin/eminenza-ctl "$@"; }
prox() { in_root "$@" bash /root/s/eminenza-proxmox.sh; }
# program FILE NAME MODE
program() { sed -e "s/@NAME@/$2/" -e "s/@MODE@/$3/" "$here/fake-eminenza.py" >"$R$1"; chmod 0755 "$R$1"; }
sum() { sha256sum "$1" | cut -d' ' -f1; }
has() { grep -qF -- "$2" <<<"$1" || { printf '%s\n' "$1"; fail "manca «$2»"; }; }
hasnt() { grep -qF -- "$2" <<<"$1" && { printf '%s\n' "$1"; fail "c'è «$2»"; }; return 0; }
called() { grep -qE -- "$1" "$R/state/calls" || { cat "$R/state/calls"; fail "mai chiamato: $1"; }; }
never() { grep -E -- "$1" "$R/state/calls" 2>/dev/null && fail "chiamato: $1"; return 0; }
healthy() { [ "$(in_root curl "http://127.0.0.1:${1:-8787}/healthz" 2>/dev/null)" = ok ] || fail "non risponde"; }
installed() { program /root/uno 1.0.0 ok; install_quiet EMINENZA_BINARIO=/root/uno "$@" || fail "installazione"; }
D=$R/var/lib/eminenza

# --- the script of the inside

test_dentro_vuota() {
	program /root/uno 1.0.0 ok
	mount --bind /dev/null "$R/usr/bin/ffmpeg"
	out=$(install_quiet EMINENZA_BINARIO=/root/uno "EMINENZA_TMDB=$SECRET") || { echo "$out"; fail "uscita"; }
	echo "$out"
	has "$out" "Eminenza 1.0.0 · prova è in servizio"
	has "$out" "http://192.0.2.50:8787"
	has "$out" "$(sum "$R/root/uno")"
	hasnt "$out" "$SECRET"
	healthy
	called '^apt-get install .* ffmpeg$'
	called '^useradd --system --user-group'
	[ "$(stat -c %a "$D")" = 700 ] || fail "permessi dei dati"
	[ "$(stat -c %a "$R/etc/eminenza/eminenza.env")" = 600 ] || fail "permessi della configurazione"
	grep -qx "TMDB_READ_TOKEN=$SECRET" "$R/etc/eminenza/eminenza.env" || fail "chiave"
	grep -q "$SECRET" "$R/state/calls" "$R/state/journal" && fail "la chiave negli argomenti o nel registro"
	for l in Restart=on-failure RestartSec=10 KillSignal=SIGTERM TimeoutStopSec=60 StartLimitIntervalSec=0 ProtectSystem=full NoNewPrivileges=yes; do
		grep -qx "$l" "$R/etc/systemd/system/eminenza.service" || fail "unità: $l"
	done
	systemd-analyze verify --man=no "$R/etc/systemd/system/eminenza.service" 2>&1 | grep -v 'not executable\|No such file' | grep eminenza.service && fail "unità"
	out=$(install_quiet EMINENZA_BINARIO=/root/uno 2>&1) && fail "installata due volte"
	has "$out" "già installata"
}

test_dentro_domande_predefinite() {
	program /root/uno 1.0.0 ok
	# media, data, program, key, confirmation
	out=$(printf '\n\n/root/uno\n%s\ns\n' "$SECRET" | in_root bash /root/s/eminenza-install.sh 2>&1) || { echo "$out"; fail uscita; }
	echo "$out"
	has "$out" "[/srv/media]"; has "$out" "[/var/lib/eminenza]"
	hasnt "$out" "$SECRET"
	healthy
	[ -d "$R/srv/media" ] || fail "la cartella predefinita dei media"
}

test_dentro_rispondere_no() {
	program /root/uno 1.0.0 ok
	out=$(printf '\n\n/root/uno\n\n\n' | in_root bash /root/s/eminenza-install.sh 2>&1) || fail uscita
	has "$out" "Non ho cambiato niente"
	[ ! -e "$R/opt/eminenza" ] && [ ! -e "$R/etc/eminenza" ] && [ ! -e "$R/state/calls" ] || fail "ha cambiato qualcosa"
	out=$(printf '\n' | in_root bash /root/s/eminenza-install.sh 2>&1) && fail "senza risposte va avanti"
	has "$out" "manca la risposta"
}

test_dentro_somma_sbagliata() {
	program /root/uno 1.0.0 ok
	out=$(install_quiet EMINENZA_BINARIO=/root/uno EMINENZA_SOMMA="$(printf '%064d' 1)" 2>&1) && fail "accettata"
	has "$out" "non installo niente"
	[ ! -e "$R/opt/eminenza" ] || fail "ha installato"
	# From the releases.
	cp "$R/root/uno" "$R/state/web/eminenza-linux-amd64"
	printf '%064d  eminenza-linux-amd64\n' 1 >"$R/state/web/SHA256SUMS"
	out=$(install_quiet 2>&1) && fail "accettata da GitHub"
	has "$out" "la somma non torna"
	[ ! -e "$R/opt/eminenza/eminenza" ] || fail "ha installato"
	never '^useradd'
}

test_dentro_da_github() {
	program /state/web/eminenza-linux-amd64 1.0.0 ok
	printf '%064d  eminenza-linux-arm64\n%s *eminenza-linux-amd64\n' 1 "$(sum "$R/state/web/eminenza-linux-amd64")" >"$R/state/web/SHA256SUMS"
	out=$(install_quiet EMINENZA_VERSIONE=1.0.0) || { echo "$out"; fail uscita; }
	has "$out" "La somma è giusta"
	called 'https://github.com/manuwazhere/eminenza/releases/download/v1.0.0/eminenza-linux-amd64'
	healthy
}

# The latest release of GitHub is never a pre-release: said, with what to write.
test_dentro_solo_versioni_di_prova() {
	out=$(install_quiet 2>&1) && fail "installata senza il file"
	has "$out" "«ultima» non la trova: scrivila tu, con --versione 1.0.0-rc1"
	program /state/web/eminenza-linux-amd64 1.0.0-rc1 ok
	printf '%s  eminenza-linux-amd64\n%064d  eminenza-install.sh\n' "$(sum "$R/state/web/eminenza-linux-amd64")" 1 >"$R/state/web/SHA256SUMS"
	out=$(install_quiet EMINENZA_VERSIONE=1.0.0-rc1 2>&1) || { echo "$out"; fail uscita; }
	called 'https://github.com/manuwazhere/eminenza/releases/download/v1.0.0-rc1/eminenza-linux-amd64'
	has "$out" "Eminenza 1.0.0-rc1 · prova è in servizio"
	# From a trial to the next one, to the release, and back.
	for v in 1.0.0-rc2 1.0.0; do
		program /root/nuova $v ok
		out=$(ctl aggiorna --file /root/nuova --somma "$(sum "$R/root/nuova")" 2>&1) || { echo "$out"; fail "a $v"; }
		has "$out" "Fatto: è in servizio Eminenza $v"
	done
	out=$(ctl indietro 2>&1) || { echo "$out"; fail indietro; }
	has "$out" "è in servizio Eminenza 1.0.0-rc2"
	healthy
}

# A dataset of root with the folders of one user in it: that number.
test_dentro_cartelle_di_uno() {
	program /root/uno 1.0.0 ok
	mkdir -p "$R"/srv/film/{download,film,serie,.nascosta}
	printf '/srv/film/%s 1000 1000\n' download film serie >"$R/state/owners"
	out=$(install_quiet EMINENZA_BINARIO=/root/uno EMINENZA_MEDIA=/srv/film 2>&1)
	has "$out" "numero 1000, quello di chi possiede le cartelle dentro /srv/film"
	called '^useradd --system --uid 1000 '
}

test_dentro_cartelle_di_due() {
	program /root/uno 1.0.0 ok
	mkdir -p "$R"/srv/film/{film,serie}
	printf '/srv/film/film 1000 1000\n/srv/film/serie 1001 1001\n' >"$R/state/owners"
	out=$(install_quiet EMINENZA_BINARIO=/root/uno EMINENZA_MEDIA=/srv/film 2>&1)
	has "$out" "il numero lo sceglie il sistema"
}

test_dentro_cartelle_rifiutate() {
	program /root/uno 1.0.0 ok
	for m in /non/esiste relativa /etc / "/mnt/con spazio" /mnt/a,b; do
		out=$(install_quiet EMINENZA_BINARIO=/root/uno "EMINENZA_MEDIA=$m" 2>&1) && fail "media $m"
		has "$out" "EMINENZA_MEDIA:"
	done
	mkdir -p "$R/srv/piena/x" "$R/srv/dati/media"
	for d in /srv/piena /srv /home; do
		out=$(install_quiet EMINENZA_BINARIO=/root/uno "EMINENZA_DATI=$d" 2>&1) && fail "dati $d"
		has "$out" "EMINENZA_DATI:"
	done
	touch "$R/srv/dati/eminenza.db"
	out=$(install_quiet EMINENZA_BINARIO=/root/uno EMINENZA_DATI=/srv/dati EMINENZA_MEDIA=/srv/dati/media 2>&1) && fail "media nei dati"
	[ ! -e "$R/opt/eminenza" ] || fail "ha installato"
}

test_dentro_dati_esistenti() {
	program /root/uno 1.0.0 ok
	mkdir -p "$R/srv/dati"/{torrent,scaricati} "$R/srv/film"
	touch "$R/srv/dati/scaricati/film.mkv"; echo "riga di prima" >"$R/srv/dati/eminenza.db"; echo k >"$R/srv/dati/link.key"
	printf 'TMDB_READ_TOKEN=%s\nDOWNLOADER=embedded\nDATA_DIR=./data\nMOVIES_DIR="/srv/film"\nTV_DIR=/non/esiste\n' "$SECRET" >"$R/root/vecchia.env"
	echo "/srv/film 1000 1000" >"$R/state/owners"
	out=$(install_quiet EMINENZA_BINARIO=/root/uno EMINENZA_DATI=/srv/dati EMINENZA_MEDIA=/srv/film EMINENZA_CONFIG=/root/vecchia.env 2>&1) || { echo "$out"; fail uscita; }
	echo "$out"
	has "$out" "C'È GIÀ un database"
	has "$out" "numero 1000, quello di chi possiede /srv/film"
	has "$out" "non le tocco: scaricati"
	has "$out" "TV_DIR=/non/esiste"; hasnt "$out" "    MOVIES_DIR="; hasnt "$out" "$SECRET"
	called '^useradd .*--uid 1000'
	called '^chown -h eminenza:eminenza .*eminenza.db'
	never '^chown .*(scaricati|/srv/film)'; never '^chown -R'
	head -n 1 "$R/srv/dati/eminenza.db" | grep -qx "riga di prima" || fail "database cambiato"
	grep -qx "riga di prima" "$R/srv/dati/prima-dell-aggiornamento"/*/eminenza.db || fail "copia"
	[ "$(grep -c '^DATA_DIR=' "$R/etc/eminenza/eminenza.env")" = 1 ] && grep -qx DATA_DIR=/srv/dati "$R/etc/eminenza/eminenza.env" || fail "DATA_DIR"
	grep -qx DOWNLOADER=embedded "$R/etc/eminenza/eminenza.env" || fail "configurazione di prima"
	healthy
}

test_dentro_dati_piu_nuovi() {
	program /root/uno vecchio-nuovo crash
	mkdir -p "$R/srv/dati"; echo x >"$R/srv/dati/eminenza.db"
	out=$(install_quiet EMINENZA_BINARIO=/root/uno EMINENZA_DATI=/srv/dati 2>&1) && fail "riuscita"
	echo "$out"
	has "$out" "PIÙ NUOVA di questo programma"; has "$out" "riprende da qui"
	# With the right program it goes on from there.
	program /root/due 2.0 ok
	out=$(install_quiet EMINENZA_BINARIO=/root/due 2>&1) || { echo "$out"; fail "ripresa"; }
	has "$out" "(c'è già, la tengo)"
	healthy
}

test_dentro_dati_in_uso() {
	program /root/uno 1.0.0 ok
	mkdir -p "$R/srv/dati"; echo x >"$R/srv/dati/eminenza.db"
	exec 8>"$R/srv/dati/serve.lock"; flock 8
	out=$(install_quiet EMINENZA_BINARIO=/root/uno EMINENZA_DATI=/srv/dati 2>&1) && fail "riuscita"
	has "$out" "fermala prima"
}

test_dentro_media_non_scrivibili() {
	program /root/uno 1.0.0 ok
	mkdir -p "$R/srv/film"; mount -t tmpfs tmpfs "$R/srv/film"; mkdir "$R/srv/film/serie"; mount -o remount,bind,ro "$R/srv/film"
	printf '0 100000 65536\n' >"$R/state/uid_map"
	echo "/srv/film 65534 65534" >"$R/state/owners"
	out=$(install_quiet EMINENZA_PROVA_UID_MAP=/state/uid_map EMINENZA_BINARIO=/root/uno EMINENZA_MEDIA=/srv/film EMINENZA_MEDIA_HOST=/tank/film 2>&1) || { echo "$out"; fail uscita; }
	echo "$out"
	has "$out" "NON può scrivere in /srv/film"
	has "$out" "chown 100998:100998 '/tank/film'"
	has "$out" "setfacl -m u:100998:rwx -m d:u:100998:rwx '/tank/film/serie'"
	never '^chown .*/srv/film'
	# Without a map of its own: the numbers as they are.
	out=$(in_root EMINENZA_PROVA_UID_MAP=/state/none bash /usr/local/sbin/eminenza-ctl stato 2>&1)
	has "$out" "NON può scrivere"
}

test_dentro_senza_nesting() {
	touch "$R/state/no-nesting"
	out=$(installed 2>&1) || { echo "$out"; fail uscita; }
	grep -q "ProtectSystem\|PrivateTmp" "$R/etc/systemd/system/eminenza.service" && fail "protezioni"
	grep -qx NoNewPrivileges=yes "$R/etc/systemd/system/eminenza.service" || fail "NoNewPrivileges"
	healthy
}

test_dentro_altro_servizio() {
	program /root/uno 1.0.0 ok
	echo "[Unit]" >"$R/etc/systemd/system/eminenza.service"
	out=$(install_quiet EMINENZA_BINARIO=/root/uno 2>&1) && fail "sovrascritto"
	has "$out" "non lo sovrascrivo"
}

test_aggiorna_riuscito() {
	installed >/dev/null
	program /root/due 2.0.0 ok
	echo pezzo >"$D/torrent/stato"; mkdir "$D/player"; echo grosso >"$D/player/x"
	for i in 1 2; do
		out=$(ctl aggiorna --file /root/due --somma "$(sum "$R/root/due")" 2>&1) || { echo "$out"; fail "uscita"; }
		[ $i = 1 ] && { echo "$out"; has "$out" "è in servizio Eminenza 2.0.0"; }
	done
	has "$out" "già la versione in servizio"
	healthy
	s=$(cat "$R/opt/eminenza/ultimo")
	cmp "$R/root/uno" "$R/opt/eminenza/prima/$s/eminenza" || fail "programma di prima"
	c=$D/prima-dell-aggiornamento/$s
	[ "$(cat "$c/eminenza.db")" = "schema di 1.0.0" ] && [ -e "$c/torrent/stato" ] && [ ! -e "$c/player" ] || fail "copia dei dati"
	# The next one drops the copies of the one before, and only those.
	mkdir "$D/prima-dell-aggiornamento/mia"
	program /root/tre 3.0.0 ok; sleep 1
	ctl aggiorna --file /root/tre >/dev/null 2>&1 || fail "secondo"
	[ ! -e "$c" ] && [ ! -e "$c.completa" ] && [ ! -e "$R/opt/eminenza/prima/$s" ] && [ -d "$D/prima-dell-aggiornamento/mia" ] || fail "copie vecchie"
	out=$(ctl stato); echo "$out"; has "$out" "a 2.0.0"
}

back_test() { # MODE: an update to a program that does not work
	installed >/dev/null
	cp "$D/eminenza.db" "$R/state/db"
	program /root/due 2.0.0 "$1"
	out=$(ctl aggiorna --file /root/due 2>&1) && fail "riuscito"
	echo "$out"
	has "$out" "è di nuovo in servizio la versione di prima, con i dati di prima"
	healthy
	cmp "$R/root/uno" "$R/opt/eminenza/eminenza" || fail "programma"
	hasnt "$(cat "$D/eminenza.db")" "2.0.0"
	has "$(cat "$D"/messi-da-parte/*/eminenza.db)" "schema di 2.0.0"
	[ ! -e "$R/opt/eminenza/in-corso" ] || fail "in corso"
}
# With no file: the latest release, and the one with a number (the tag has a v).
test_aggiorna_da_github() {
	program /root/uno 1.0.0-rc2 ok
	install_quiet EMINENZA_BINARIO=/root/uno >/dev/null || fail installazione
	program /state/web/eminenza-linux-amd64 1.0.0 ok
	printf '%s  eminenza-linux-amd64\n' "$(sum "$R/state/web/eminenza-linux-amd64")" >"$R/state/web/SHA256SUMS"
	for v in latest/download download/v1.0.0; do
		: >"$R/state/calls"
		if [ $v = latest/download ]; then out=$(ctl aggiorna 2>&1); else out=$(ctl aggiorna --versione 1.0.0 2>&1); fi || { echo "$out"; fail "$v"; }
		has "$out" "La somma è giusta"; has "$out" "Fatto: è in servizio Eminenza 1.0.0"
		for f in eminenza-linux-amd64 SHA256SUMS; do called "https://github.com/manuwazhere/eminenza/releases/$v/$f\$"; done
		healthy
		ctl indietro >/dev/null 2>&1 || fail "indietro da $v"
	done
}

test_aggiorna_torna_indietro_se_muore() { back_test crash; }
test_aggiorna_torna_indietro_se_muta() { WAIT=5 back_test mute; }
test_aggiorna_torna_indietro_se_muore_dopo() { back_test late; }

test_aggiorna_non_parte() {
	installed >/dev/null
	program /root/due 2.0.0 ok
	out=$(ctl aggiorna --file /root/due --somma "$(printf '%064d' 1)" 2>&1) && fail "somma"
	has "$out" "la somma non torna"
	echo "non sono un programma" >"$R/root/testo"
	out=$(ctl aggiorna --file /root/testo 2>&1) && fail "testo"
	has "$out" "non è un'Eminenza"
	never '^systemctl stop'
	healthy
	# The copy of the data fails: the program of before starts again.
	touch "$D/prima-dell-aggiornamento"
	out=$(ctl aggiorna --file /root/due 2>&1) && fail "copia"
	has "$out" "La versione di prima è di nuovo in servizio"
	healthy
	cmp "$R/root/uno" "$R/opt/eminenza/eminenza" || fail "programma"
}

test_aggiorna_interrotto() {
	installed >/dev/null
	program /root/due 2.0.0 mute
	WAIT=60 ctl aggiorna --file /root/due >"$R/state/out" 2>&1 & p=$!
	for ((i = 0; i < 100; i++)); do grep -q "aspetto che risponda" "$R/state/out" && break; sleep 0.1; done
	sleep 1
	# As a power cut: everything of the update ends with no farewell.
	pkill -KILL -f 'eminenza-ctl aggiorna'; wait $p 2>/dev/null; sleep 4 # the sleep it was in ends too, and with it the lock
	out=$(ctl stato 2>&1); has "$out" "si è interrotto a metà"
	out=$(ctl aggiorna --file /root/due 2>&1) && fail "aggiorna lo stesso"
	out=$(ctl indietro 2>&1) || { echo "$out"; fail "indietro"; }
	echo "$out"
	healthy
	hasnt "$(cat "$D/eminenza.db")" "2.0.0"
	cmp "$R/root/uno" "$R/opt/eminenza/eminenza" || fail "programma"
}

test_aggiorna_fermato_da_tastiera() {
	installed >/dev/null
	program /root/due 2.0.0 mute
	in_root EMINENZA_ATTESA=60 bash -c 'echo $$ >/state/ctl; exec bash /usr/local/sbin/eminenza-ctl aggiorna --file /root/due' >"$R/state/out" 2>&1 & p=$!
	for ((i = 0; i < 100; i++)); do grep -q "aspetto che risponda" "$R/state/out" && break; sleep 0.1; done
	kill -TERM "$(cat "$R/state/ctl")" # what runs is in the same pid namespace
	wait $p && fail "uscita 0"
	has "$(cat "$R/state/out")" "Fatto: è di nuovo in servizio la versione di prima"
	healthy
}

test_indietro_a_mano() {
	installed >/dev/null
	program /root/due 2.0.0 ok
	ctl aggiorna --file /root/due >/dev/null 2>&1 || fail aggiorna
	out=$(ctl indietro 2>&1) || { echo "$out"; fail "indietro"; }
	has "$out" "non hai perso niente"
	cmp "$R/root/uno" "$R/opt/eminenza/eminenza" || fail programma
	has "$(cat "$D/eminenza.db")" "2.0.0"
	out=$(ctl indietro 2>&1) && fail "due volte"
	has "$out" "non c'è una versione di prima"
}

test_indietro_con_dati() {
	installed >/dev/null
	program /root/due 2.0.0 ok; sleep 1
	ctl aggiorna --file /root/due >/dev/null 2>&1 || fail aggiorna
	# The program of before refuses the data of now.
	s=$(cat "$R/opt/eminenza/ultimo")
	program "/opt/eminenza/prima/$s/eminenza" 1.0.0-nuovo crash
	out=$(ctl indietro 2>&1) && fail "riuscito"
	echo "$out"
	has "$out" "indietro --con-dati"
	cmp "$R/root/due" "$R/opt/eminenza/eminenza" || fail "programma di adesso"
	healthy
	cp "$R/root/uno" "$R/opt/eminenza/prima/$s/eminenza"
	out=$(ctl indietro --con-dati 2>&1) || { echo "$out"; fail "con dati"; }
	echo "$out"
	hasnt "$(cat "$D/eminenza.db")" "2.0.0"
	has "$(cat "$D"/messi-da-parte/*/eminenza.db)" "2.0.0"
	healthy
}

test_disinstalla() {
	installed >/dev/null
	out=$(ctl disinstalla 2>&1) || { echo "$out"; fail uscita; }
	echo "$out"
	has "$out" "/var/lib/eminenza"
	[ -e "$D/eminenza.db" ] && [ -e "$R/etc/eminenza/eminenza.env" ] && [ -d "$R/srv/media" ] || fail "ha cancellato"
	[ ! -e "$R/opt/eminenza" ] && [ ! -e "$R/usr/local/sbin/eminenza-ctl" ] && [ ! -e "$R/etc/systemd/system/eminenza.service" ] || fail "è rimasto"
	install_quiet EMINENZA_BINARIO=/root/uno >/dev/null 2>&1 || fail "di nuovo"
	healthy
}

# --- the script of the host

C=$R/ct/120

test_proxmox_domande_predefinite() {
	program /root/uno 1.0.0 ok
	out=$({ printf '\n%.0s' {1..10}; printf '/root/uno\n%s\n\ns\n' "$SECRET"; } | prox 2>&1) || { echo "$out"; fail uscita; }
	echo "$out"
	for q in "[120]" "[eminenza]" "[local-zfs]" "[12]" "[2048]" "[2]" "[vmbr0]" "[dhcp]" "[local]"; do has "$out" "$q"; done
	hasnt "$out" "$SECRET"
	called '^pct create 120 local:vztmpl/debian-13-standard_13.1-2_amd64.tar.zst --hostname eminenza --ostype debian --unprivileged 1 --features nesting=1 --cores 2 --memory 2048 --swap 512 --rootfs local-zfs:12 --net0 name=eth0,bridge=vmbr0,ip=dhcp --onboot 1 --timezone host$'
	grep -qx "TMDB_READ_TOKEN=$SECRET" "$C/etc/eminenza/eminenza.env" || fail "chiave"
	healthy
}

test_proxmox_senza_domande() {
	program /root/uno 1.0.0 ok
	touch "$R/state/template"; mkdir -p "$R"/tank/{media,app}
	echo "/tank/media/film" >"$R/state/mounts"
	out=$(prox EMINENZA_SENZA_DOMANDE=1 EMINENZA_CT=130 EMINENZA_NOME=film EMINENZA_STORAGE=archivio EMINENZA_DISCO=20 EMINENZA_MEMORIA=4096 EMINENZA_CORE=4 \
		EMINENZA_RETE=192.0.2.10/24 EMINENZA_GATEWAY=192.0.2.254 EMINENZA_MEDIA_HOST=/tank/media EMINENZA_MEDIA=/media EMINENZA_DATI_HOST=/tank/app/eminenza \
		EMINENZA_BINARIO=/root/uno EMINENZA_SOMMA="$(sum "$R/root/uno")" "EMINENZA_TMDB=$SECRET" EMINENZA_PORTA=9000 2>&1) || { echo "$out"; fail uscita; }
	echo "$out"
	called '^pct create 130 .* --net0 name=eth0,bridge=vmbr0,ip=192.0.2.10/24,gw=192.0.2.254 .* --mp0 /tank/media,mp=/media --mp1 /tank/app/eminenza,mp=/var/lib/eminenza$'
	never '^pveam download'; never '^chown .*/tank/media'
	has "$out" "si vedranno VUOTI"
	[ -e "$R/tank/app/eminenza/eminenza.db" ] || fail "dati"
	healthy 9000
}

test_proxmox_chiave_nascosta() {
	program /root/uno 1.0.0 ok
	# The arguments of every process, all the time.
	(while [ ! -e "$R/state/basta" ]; do cat /proc/[0-9]*/cmdline 2>/dev/null; done | tr '\0' '\n' | grep "SEGR[E]TO" >"$R/state/visto") &
	watcher=$!
	out=$(prox EMINENZA_SENZA_DOMANDE=1 EMINENZA_BINARIO=/root/uno "EMINENZA_TMDB_FILE=/state/chiave" 2>&1) && fail "senza file"
	printf '%s\n' "$SECRET" >"$R/state/chiave"; chmod 600 "$R/state/chiave"
	out=$(prox EMINENZA_SENZA_DOMANDE=1 EMINENZA_BINARIO=/root/uno "EMINENZA_TMDB_FILE=/state/chiave" 2>&1) || { echo "$out"; fail uscita; }
	touch "$R/state/basta"; wait $watcher
	[ ! -s "$R/state/visto" ] || cut -c1-200 "$R/state/visto" | sort | uniq -c;
	[ ! -s "$R/state/visto" ] || fail "la chiave negli argomenti"
	hasnt "$out" "$SECRET"
	grep -rq SEGRETO "$R/state/calls" "$C/state/calls" "$C/state/journal" && fail "la chiave nelle chiamate"
	grep -qx "600 /root/eminenza/chiave" "$R/state/pushed" || fail "permessi della chiave"
	[ ! -e "$C/root/eminenza/chiave" ] || fail "la chiave è rimasta"
	[ -z "$(ls -A "$R/tmp")" ] || fail "la chiave è rimasta sull'host"
}

test_proxmox_numero_usato() {
	program /root/uno 1.0.0 ok
	for n in 100 101 777 99 abc; do
		out=$(prox EMINENZA_SENZA_DOMANDE=1 EMINENZA_CT=$n EMINENZA_BINARIO=/root/uno 2>&1) && fail "$n"
		has "$out" "EMINENZA_CT:"
	done
	# With the questions it asks again.
	out=$(printf '100\n\n' | prox 2>&1); has "$out" "il numero 100 è già usato"; has "$out" "Nome del container"
	never '^pct (create|destroy|stop)'
}

test_proxmox_cartelle_rifiutate() {
	program /root/uno 1.0.0 ok
	mkdir -p "$R/tank/piena/x" "$R/tank/media"
	base=(EMINENZA_SENZA_DOMANDE=1 EMINENZA_BINARIO=/root/uno)
	out=$(prox "${base[@]}" EMINENZA_MEDIA_HOST=/tank/manca 2>&1) && fail manca; has "$out" "non c'è su questo host"
	out=$(prox "${base[@]}" EMINENZA_DATI_HOST=/tank/piena 2>&1) && fail piena; has "$out" "non è vuota"
	out=$(prox "${base[@]}" EMINENZA_DATI_HOST=/tank/no/dati 2>&1) && fail "senza padre"; has "$out" "la dovrebbe contenere"
	out=$(prox "${base[@]}" EMINENZA_MEDIA_HOST=/tank/media EMINENZA_MEDIA=/etc/media 2>&1) && fail sistema; has "$out" "cartella del sistema"
	out=$(prox "${base[@]}" EMINENZA_MEDIA_HOST=/tank/media EMINENZA_MEDIA=/var/lib/eminenza/m 2>&1) && fail "nei dati"
	out=$(prox "${base[@]}" EMINENZA_MEDIA_HOST=/tank/media EMINENZA_DATI_HOST=/tank/media 2>&1) && fail "uguali"
	[ ! -e "$R/tank/manca" ] || fail "creata"
	never '^(pct create|chown)'
}

test_proxmox_dati_esistenti() {
	program /root/uno 1.0.0 ok
	mkdir -p "$R/tank/dati/torrent" "$R/tank/dati/altro" "$R/tank/media"
	echo "riga di prima" >"$R/tank/dati/eminenza.db"
	printf 'TMDB_READ_TOKEN=%s\nMOVIES_DIR=/tank/media\n' "$SECRET" >"$R/root/vecchia.env"
	out=$(prox EMINENZA_SENZA_DOMANDE=1 EMINENZA_MEDIA_HOST=/tank/media EMINENZA_DATI_HOST=/tank/dati EMINENZA_CONFIG=/root/vecchia.env EMINENZA_BINARIO=/root/uno 2>&1) || { echo "$out"; fail uscita; }
	echo "$out"
	has "$out" "C'È GIÀ un database"; has "$out" "non le tocco: altro"; has "$out" "sono di utenti che il container non vede"
	hasnt "$out" "$SECRET"
	called '^chown -h 100000:100000 \. .*eminenza.db'
	never '^chown .*(altro|media)'
	grep -q '^chown .*media' "$C/state/calls" && fail "chown dei media nel container"
	grep -qx "riga di prima" "$R/tank/dati/prima-dell-aggiornamento"/*/eminenza.db || fail "copia"
	grep -qx "TMDB_READ_TOKEN=$SECRET" "$C/etc/eminenza/eminenza.env" || fail "configurazione"
	[ ! -e "$C/root/eminenza/configurazione" ] || fail "configurazione rimasta"
	healthy
}

test_proxmox_fallisce_a_meta() {
	program /root/uno 1.0.0 crash
	mkdir -p "$R/tank"
	out=$(prox EMINENZA_SENZA_DOMANDE=1 EMINENZA_DATI_HOST=/tank/dati EMINENZA_BINARIO=/root/uno "EMINENZA_TMDB=$SECRET" 2>&1) && fail riuscita
	echo "$out"
	has "$out" "pct stop 120; pct destroy 120"; has "$out" "/tank/dati, fatta adesso"; has "$out" "pveam remove local:vztmpl/debian-13"
	never '^pct (destroy|stop)'
	[ ! -e "$C/root/eminenza/chiave" ] || fail "chiave rimasta"
	touch "$R/state/create-fails"
	out=$(prox EMINENZA_SENZA_DOMANDE=1 EMINENZA_CT=121 EMINENZA_BINARIO=/root/uno 2>&1) && fail riuscita
	has "$out" "forse un pezzo del container 121"
}

# --- the real program, on a loopback with nothing else

real_env() { printf 'TMDB_READ_TOKEN=finto\nDOWNLOADER=embedded\nINDEXERS=embedded\nDOWNLOAD_DIR=/srv/media/download\nMOVIES_DIR=/srv/media/film\nTV_DIR=/srv/media/serie\n' >"$R/root/vera.env"; mkdir -p "$R"/srv/media/{download,film,serie}; }

test_vero_installa_e_torna_indietro() {
	[ -e "$R/root/vero" ] || exit 77
	real_env
	WAIT=60
	out=$(install_quiet EMINENZA_BINARIO=/root/vero EMINENZA_CONFIG=/root/vera.env 2>&1) || { echo "$out"; cat "$R/state/journal"; fail uscita; }
	echo "$out"
	healthy
	[ -s "$D/eminenza.db" ] || fail "database"
	program /root/due 9.9.9 crash
	before=$(python3 -c 'import sqlite3,sys; print("\n".join(sqlite3.connect(sys.argv[1]).iterdump()))' "$D/eminenza.db" | sha256sum)
	out=$(ctl aggiorna --file /root/due 2>&1) && fail "riuscito"
	echo "$out"
	has "$out" "è di nuovo in servizio la versione di prima"
	healthy
	ctl disinstalla >/dev/null || fail disinstalla
	after=$(python3 -c 'import sqlite3,sys; print("\n".join(sqlite3.connect(sys.argv[1]).iterdump()))' "$D/eminenza.db" | sha256sum)
	[ "$before" = "$after" ] || echo "nota: il database è cambiato fra i due (avvii in mezzo)"
}

test_vero_dati_piu_nuovi() {
	[ -e "$R/root/vero" ] || exit 77
	real_env; mkdir "$D"
	python3 -c 'import sqlite3,sys; c=sqlite3.connect(sys.argv[1]); c.execute("create table t(x)"); c.execute("pragma user_version=999"); c.commit()' "$D/eminenza.db"
	out=$(WAIT=60 install_quiet EMINENZA_BINARIO=/root/vero EMINENZA_CONFIG=/root/vera.env 2>&1) && fail riuscita
	echo "$out"
	has "$out" "PIÙ NUOVA di questo programma"
}

test_vero_riavvio_dalla_pagina() {
	[ -e "$R/root/vero" ] || exit 77
	real_env
	WAIT=60
	install_quiet EMINENZA_BINARIO=/root/vero EMINENZA_CONFIG=/root/vera.env >/dev/null 2>&1 || fail "installazione"
	# The unit in force: /etc read only, no new privileges. The button of the
	# page, with the fields the page gives; the program runs again in the same process.
	grep -q '^NoNewPrivs:.1' "/proc/$(cat "$R/state/pid")/status" || fail "protezioni"
	n=$(grep -c '"listening"\|msg=listening' "$R/state/journal")
	python3 -I - <<-'PY' || fail "pagina"
		import re, urllib.parse, urllib.request
		u = "http://127.0.0.1:8787/impostazioni/riavvia"
		page = urllib.request.urlopen(u).read().decode()
		form = re.search(r'<form[^>]*method="post".*?</form>', page, re.S).group(0)
		data = {}
		for i in re.findall(r"<(?:input|button)[^>]*>", form):
		    k = re.search(r'name="([^"]*)"', i); v = re.search(r'value="([^"]*)"', i)
		    if k: data[k.group(1)] = v.group(1) if v else ""
		r = urllib.request.Request(u, urllib.parse.urlencode(data).encode(), {"Origin": "http://127.0.0.1:8787"})
		print(urllib.request.urlopen(r).status)
	PY
	for ((i = 0; i < 300; i++)); do [ "$(grep -c '"listening"\|msg=listening' "$R/state/journal")" -gt "$n" ] && break; sleep 0.1; done
	((i < 300)) || { tail -n 20 "$R/state/journal"; fail "non è ripartito"; }
	healthy
	[ -d "/proc/$(cat "$R/state/pid")" ] || fail "processo diverso"
	out=$(ctl stato); echo "$out"; has "$out" "in funzione, risponde"
	grep -q 'ffmpeg non trovato' "$R/state/journal" && fail "ffmpeg con le protezioni"
}

"test_$2"
exit 0
