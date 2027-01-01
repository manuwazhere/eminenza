#!/bin/bash
# eminenza-install.sh: installs Eminenza in the Debian 13 it runs in, as root.
# The same file is then the command eminenza-ctl (update, go back, state,
# uninstall): what it does without a command depends on the name it has.
#
# Rules of this file:
#  - folders of the user (media) are never chowned or chmodded: only tried;
#  - the data folder is never deleted, and what a restore replaces is put aside;
#  - the TMDB key never goes in the arguments of a process nor on the screen.
set -euo pipefail
export LC_ALL=C.UTF-8
# "pct exec" gives no /usr/local.
PATH="$PATH:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"; export PATH

REPO=https://github.com/manuwazhere/eminenza
NAME=eminenza                              # user, group and unit
PROG_DIR=/opt/eminenza
BIN=$PROG_DIR/eminenza
CTL=/usr/local/sbin/eminenza-ctl
CONF=/etc/eminenza/eminenza.env
UNIT=/etc/systemd/system/eminenza.service
UNIT_MARK="# Scritto da eminenza-install.sh"
INFO=$PROG_DIR/installazione               # written last: the installation is complete
BEFORE=$PROG_DIR/prima                     # BEFORE/STAMP/eminenza: the program before an update
LAST=$PROG_DIR/ultimo                      # the STAMP of the last update that went well
RUNNING=$PROG_DIR/in-corso                 # the STAMP of an update not finished
COPIES=prima-dell-aggiornamento            # in the data folder: the data before an update
ASIDE=messi-da-parte                       # in the data folder: what a restore replaced
STATE_DIRS=(torrent catalogo indexer ripristino) # the folders of the data that a copy takes; the last one only while a restore waits

say() { printf '%s\n' "$*" || true; }
err() { printf '%s\n' "$*" >&2 || true; }
die() { err "ERRORE: $*"; exit 1; }
# A command that nobody expected to fail: never a silent end.
set -E
trap 'err "ERRORE inatteso alla riga $LINENO"' ERR

# ---- questions -------------------------------------------------------------

QUIET=${EMINENZA_SENZA_DOMANDE:-}
[ "$QUIET" = 0 ] && QUIET=

# ask VAR TEXT DEFAULT CHECK: the value of VAR in the environment is the
# default when there is one. CHECK VALUE says in WHY what is wrong.
WHY=
ask() {
	local var=$1 text=$2 def=$3 check=$4 answer
	[ -n "${!var+x}" ] && def=${!var}
	while :; do
		if [ -n "$QUIET" ]; then
			answer=$def
		else
			printf '%s [%s]: ' "$text" "${def:-vuoto}" >&2
			IFS= read -r answer || die "manca la risposta a «$text». Per non avere domande: EMINENZA_SENZA_DOMANDE=1"
			answer=${answer:-$def}
		fi
		WHY=
		if "$check" "$answer"; then printf -v "$var" '%s' "$answer"; return 0; fi
		[ -n "$QUIET" ] && die "$var: $WHY"
		err "  $WHY"
	done
}

# confirm: with no questions the answer is yes.
confirm() {
	local a
	[ -n "$QUIET" ] && return 0
	printf '%s [s/N]: ' "$1" >&2
	IFS= read -r a || a=
	[[ $a = [sS] || $a = [sS][iIìÌ] ]]
}

# ask_key: the TMDB key, typed without echo, in KEY. From EMINENZA_TMDB_FILE
# or EMINENZA_TMDB when they are there.
KEY=
ask_key() {
	if [ -n "${EMINENZA_TMDB_FILE:-}" ]; then
		[ -r "$EMINENZA_TMDB_FILE" ] || die "EMINENZA_TMDB_FILE: il file non si legge"
		IFS= read -r KEY <"$EMINENZA_TMDB_FILE" || true
		good_key "$KEY" || die "$WHY"
		return 0
	fi
	KEY=${EMINENZA_TMDB:-}
	if [ -n "$QUIET" ] || [ -n "$KEY" ]; then
		good_key "$KEY" || die "$WHY"
		return 0
	fi
	while :; do
		printf 'Chiave di TMDB, non si vede mentre la scrivi (vuoto = la chiede la pagina) [vuoto]: ' >&2
		IFS= read -rs KEY || die "manca la risposta alla chiave di TMDB"
		err ""
		good_key "$KEY" && return 0
		err "  $WHY"
	done
}

good_key() {
	[[ $1 =~ ^[A-Za-z0-9._-]*$ ]] && return 0
	WHY="la chiave di TMDB ha dei caratteri che una chiave non ha: copiala di nuovo"
	return 1
}

# clean_path VALUE: an absolute path that fits a line of the configuration.
clean_path() {
	if [[ $1 != /* ]]; then WHY="serve un percorso completo, che comincia con /"; return 1; fi
	if [[ $1 =~ [[:space:]\"\'\\\$\`,:%*?] ]]; then
		WHY="il percorso ha spazi, virgole, virgolette o altri caratteri che qui danno problemi"; return 1
	fi
	if [[ $(realpath -m -- "$1") =~ ^/((bin|boot|dev|etc|lib|lib64|proc|root|run|sbin|sys|usr|opt/eminenza)(/.*)?|var|var/lib)?$ ]]; then
		WHY="$1 è una cartella del sistema: scegline un'altra"; return 1
	fi
}

# ---- numbers ---------------------------------------------------------------

# host_id N: the number that N, a user of this container, has on the host.
host_id() {
	local in out len
	while read -r in out len; do
		if (($1 >= in && $1 < in + len)); then echo $((out + $1 - in)); return; fi
	done <"${EMINENZA_PROVA_UID_MAP:-/proc/self/uid_map}"
	echo "$1"
}

# mapped: this is an unprivileged container (the users have other numbers outside).
mapped() { [ "$(host_id 0)" != 0 ]; }

# ---- the configuration -----------------------------------------------------

# env_get KEY [FILE]: the value systemd would give (the last one wins).
env_get() {
	local f=${2:-$CONF} line v=
	[ -r "$f" ] || return 0
	while IFS= read -r line || [ -n "$line" ]; do
		line=${line%$'\r'}
		line=${line#"${line%%[![:space:]]*}"}
		[[ $line = "$1="* ]] || continue
		v=${line#*=}
		v=${v%"${v##*[![:space:]]}"}
		if [[ $v = \"*\" || $v = \'*\' ]] && ((${#v} >= 2)); then v=${v:1:${#v}-2}; fi
	done <"$f"
	printf '%s' "$v"
}

data_dir() { local d; d=$(env_get DATA_DIR); printf '%s' "${d:-/var/lib/eminenza}"; }

# health_url: where /healthz answers, from LISTEN_ADDR.
listen_host() { local a; a=$(env_get LISTEN_ADDR); a=${a:-:8787}; a=${a%:*}
	case $a in "" | 0.0.0.0 | "[::]") a=127.0.0.1 ;; esac; printf '%s' "$a"; }
listen_port() { local a; a=$(env_get LISTEN_ADDR); a=${a:-:8787}; printf '%s' "${a##*:}"; }
health_url() { printf 'http://%s:%s/healthz' "$(listen_host)" "$(listen_port)"; }
page_url() {
	local h; h=$(listen_host)
	[ "$h" = 127.0.0.1 ] && h=$(hostname -I 2>/dev/null | awk '{print $1}')
	printf 'http://%s:%s' "${h:-INDIRIZZO}" "$(listen_port)"
}

# ---- the program -----------------------------------------------------------

arch() {
	case "$(uname -m)" in
	x86_64) echo amd64 ;;
	aarch64) echo arm64 ;;
	*) die "questo processore ($(uname -m)) non è fra quelli per cui c'è Eminenza: amd64 e arm64" ;;
	esac
}

sha_of() { sha256sum -- "$1" | cut -d' ' -f1; }

good_sum() {
	[[ $1 =~ ^[0-9a-fA-F]{64}$ ]] || { WHY="una somma SHA-256 ha 64 cifre fra 0-9 e a-f"; return 1; }
}

good_binary_file() {
	[ -z "$1" ] && return 0
	[ -f "$1" ] && [ -r "$1" ] || { WHY="il file $1 non c'è o non si legge"; return 1; }
}

good_version() {
	[[ $1 = ultima || $1 =~ ^v?[0-9]+(\.[0-9]+)*([-.][A-Za-z0-9]+)*$ ]] || { WHY="scrivi una versione, per esempio 1.0.0, oppure «ultima»"; return 1; }
}

fetch() { curl -fsSL --proto '=https' --connect-timeout 20 --retry 3 -o "$2" -- "$1" || die "non riesco a scaricare $1${HINT:+. $HINT}"; }

# get_program DEST: the program in DEST, its sum checked. From the local file
# EMINENZA_BINARIO (EMINENZA_SOMMA is checked when there is one, and the sum is
# shown anyway), or from the releases.
get_program() {
	local dest=$1 sum want= base file HINT= v=${EMINENZA_VERSIONE:-ultima}
	if [ -n "${EMINENZA_BINARIO:-}" ]; then
		cp -- "$EMINENZA_BINARIO" "$dest" || die "non riesco a copiare $EMINENZA_BINARIO"
		want=${EMINENZA_SOMMA:-}
	else
		file=eminenza-linux-$(arch)
		if [ "$v" = ultima ]; then base=$REPO/releases/latest/download; else base=$REPO/releases/download/v${v#v}; fi
		say "Scarico $file ($v)…"
		# The latest of GitHub is never a pre-release: with only those there is none.
		[ "$v" != ultima ] || HINT="Se per ora c'è solo una versione di prova (come 1.0.0-rc1), «ultima» non la trova: scrivila tu, con --versione 1.0.0-rc1"
		fetch "$base/$file" "$dest"
		HINT=
		fetch "$base/SHA256SUMS" "$dest.somme"
		want=$(awk -v f="$file" '$2 == f || $2 == "*" f { print $1 }' "$dest.somme")
		rm -f -- "$dest.somme"
		good_sum "$want" || die "nel file delle somme non c'è quella di $file: non installo niente"
		[ -z "${EMINENZA_SOMMA:-}" ] || [ "${EMINENZA_SOMMA,,}" = "${want,,}" ] || die "la somma chiesta non è quella pubblicata: non installo niente"
	fi
	sum=$(sha_of "$dest")
	say "Somma SHA-256: $sum"
	if [ -n "$want" ] && [ "${want,,}" != "$sum" ]; then
		rm -f -- "$dest"
		die "la somma non torna (doveva essere ${want,,}): il file è rovinato o non è quello giusto. Non ho cambiato niente"
	fi
	if [ -n "$want" ]; then say "La somma è giusta."; else say "Nessuna somma da confrontare: controllala tu con quella che conosci."; fi
	chown root:root "$dest"
	chmod 0755 "$dest"
}

# program_version FILE: its first line of "version", without the name; run as the service user.
program_version() {
	local out
	out=$(cd / && as_user timeout 20 "$1" version 2>/dev/null) || return 1
	out=${out%%$'\n'*}
	[[ $out = "eminenza "* ]] || return 1
	printf '%s' "${out#eminenza }"
}

# put_program FILE: FILE becomes the program, in one step (it may be running).
put_program() { cp -- "$1" "$PROG_DIR/.cambio" && chmod 0755 "$PROG_DIR/.cambio" && mv -f -- "$PROG_DIR/.cambio" "$BIN"; }

as_user() { runuser -u "$NAME" -- "$@"; }

# ---- the service -----------------------------------------------------------

sub_state() { systemctl show -p SubState --value "$NAME" 2>/dev/null || true; }

START_TIME=
start_service() { START_TIME=$(date +%s); systemctl start "$NAME"; }

journal() { journalctl -u "$NAME" --since "@${START_TIME:-0}" -n "${1:-15}" --no-pager -o cat 2>/dev/null || true; }

# answers: /healthz says ok and it is our service that runs.
answers() {
	[ "$(sub_state)" = running ] || return 1
	[ "$(curl -fsS --noproxy '*' --max-time 5 "$(health_url)" 2>/dev/null)" = ok ]
}

# wait_answer: true when the program answers and still does three seconds
# later. A program that ended is not waited for (systemd tries for ever).
wait_answer() {
	local end=$((SECONDS + ${EMINENZA_ATTESA:-120}))
	while ((SECONDS < end)); do
		if answers; then sleep 3; answers && return 0; fi
		case "$(sub_state)" in auto-restart* | failed | dead) return 1 ;; esac
		sleep 1
	done
	return 1
}

# why_not: what the user needs to know of a program that does not start.
why_not() {
	local log; log=$(journal 15)
	if [[ $log = *"più nuovo di questo binario"* ]]; then
		err "I dati sono di una versione di Eminenza PIÙ NUOVA di questo programma. Non li ho toccati:"
		err "serve un programma almeno di quella versione."
	fi
	err "Le ultime righe del registro:"
	printf '%s\n' "$log" | sed 's/^/  | /' >&2 || true
}

# ---- the data --------------------------------------------------------------

# state_items: what a copy takes, NUL separated, relative to the data folder:
# the files in it (database, keys, port) and the folders of STATE_DIRS. The rest
# (the pieces of the player, folders that somebody else made) stays as it is.
state_items() {
	local names=() d
	for d in "${STATE_DIRS[@]}"; do names+=(-name "$d" -o); done
	unset 'names[-1]'
	(cd -- "$1" && find . -mindepth 1 -maxdepth 1 \( -type f ! -name serve.lock -o -type d \( "${names[@]}" \) \) -print0)
}

state_size() { (cd -- "$1" && state_items "$1" | du -cb --files0-from=- | tail -n 1 | cut -f1); }

# data_find DIR TEST...: find in what Eminenza has in its data folder: the
# folder, the files in it and the folders it makes. Any other folder there (a
# download folder, a copy somebody made) is left out, and mounts are not crossed.
data_find() {
	(cd -- "$1" && shift && find . -xdev -regextype posix-extended -type d -path './*' \
		! -regex '\./(torrent|catalogo|indexer|player|prima-dell-aggiornamento|messi-da-parte|copia-in-corso|ripristino)(/.*)?' -prune -o "$@")
}

# other_folders DIR: the folders that data_find leaves out, on one line.
other_folders() {
	(cd -- "$1" && find . -mindepth 1 -maxdepth 1 -type d -regextype posix-extended \
		! -regex '\./(torrent|catalogo|indexer|player|prima-dell-aggiornamento|messi-da-parte|copia-in-corso|ripristino|lost\+found)' -printf '%f ')
}

# copy_items FROM TO, as the service user: nothing of root is written in its folder.
copy_items() {
	as_user mkdir -p -m 0700 -- "$2" || return 1
	(cd -- "$1" && state_items "$1" | as_user xargs -0 -r cp -a --reflink=auto -t "$2" --) || return 1
}

# copy_data STAMP: a copy with the service stopped.
copy_data() {
	local data dest; data=$(data_dir); dest=$data/$COPIES/$1
	as_user mkdir -p -m 0700 -- "$data/$COPIES" || return 1
	copy_items "$data" "$dest" || return 1
	sync -f "$dest" 2>/dev/null || true
	as_user touch "$dest.completa"
}

# room_for_copy: twice the size (the copy, and the way back that keeps it).
room_for_copy() {
	local data size free; data=$(data_dir); size=$(state_size "$data")
	free=$(df --output=avail -B1 -- "$data" | tail -n 1)
	((free > 2 * size + 200 * 1024 * 1024)) || {
		WHY="per la copia dei dati servono $((2 * size / 1048576 + 200)) MiB liberi in $data, e ce ne sono $((free / 1048576))"; return 1; }
}

# restore_data STAMP: what is there goes aside, and the copy (that stays) takes
# its place. Interrupted, it can be done again from the start.
restore_data() {
	local data src aside n=1; data=$(data_dir); src=$data/$COPIES/$1; aside=$data/$ASIDE/$1
	[ -e "$src.completa" ] || { err "la copia $src non è completa"; return 1; }
	while [ -e "$aside" ]; do n=$((n + 1)); aside=$data/$ASIDE/$1-$n; done
	as_user mkdir -p -m 0700 -- "$data/$ASIDE" "$aside" || return 1
	(cd -- "$data" && state_items "$data" | as_user xargs -0 -r mv -t "$aside" --) || return 1
	copy_items "$src" "$data" || return 1
	PUT_ASIDE=$aside
}
PUT_ASIDE=

# drop_others KEEP: the copies and the programs of the updates before KEEP.
# Only what this file made, known by the shape of its name.
drop_others() {
	local d n data; data=$(data_dir)
	for d in "$BEFORE"/* "$data/$COPIES"/*; do
		n=${d##*/}; n=${n%.completa}
		[[ $n =~ ^[0-9]{8}-[0-9]{6}$ ]] || continue
		[ "$n" = "$1" ] || as_owner_rm "$d"
	done
}
as_owner_rm() { case $1 in "$BEFORE"/*) rm -rf -- "$1" ;; *) as_user rm -rf -- "$1" ;; esac; }

# ---- the media: only tried -------------------------------------------------

# try_write DIR: a file made and removed as the service user.
try_write() { as_user sh -c 'f=$(mktemp "$1/.eminenza-prova.XXXXXX") && rm -f -- "$f"' sh "$1" 2>/dev/null; }

# check_media DIR [HOST_DIR]: says whether the program can write there. Never
# changes anything; 1 when nothing there can be written.
check_media() {
	local dir=$1 host=${2:-} d owner uid gid ok=() no=()
	[ -d "$dir" ] || { say "Media: la cartella $dir non c'è."; return 1; }
	uid=$(id -u "$NAME"); gid=$(id -g "$NAME")
	for d in "$dir"/*/; do
		d=${d%/}; [ -d "$d" ] && [ ! -L "$d" ] || continue
		[ "${d##*/}" = lost+found ] && continue
		if as_user test -w "$d" && as_user test -x "$d"; then ok+=("$d"); else no+=("$d"); fi
	done
	if try_write "$dir"; then
		say "Media: Eminenza può scrivere in $dir."
		((${#no[@]} == 0)) && return 0
		say "  Non può invece in: ${no[*]}"
		say "  Se ti servono, il comando è qui sotto."
	elif ((${#ok[@]} > 0)); then
		say "Media: in $dir Eminenza non può creare cartelle, ma può scrivere in: ${ok[*]}"
		((${#no[@]} == 0)) && return 0
		say "  Non può invece in: ${no[*]}"
	else
		say "Media: Eminenza NON può scrivere in $dir."
		no=("$dir" ${no[@]+"${no[@]}"})
	fi
	owner=$(stat -c %u -- "${no[0]}")
	say "  Eminenza è l'utente $uid, gruppo $gid."
	if mapped; then
		say "  Questo è un container non privilegiato: visto dall'host, è l'utente $(host_id "$uid"), gruppo $(host_id "$gid")."
		if [ "$owner" = 65534 ]; then
			say "  La cartella è di un utente dell'host che da qui non si vede (compare come «nobody»)."
		else
			say "  La cartella è dell'utente $owner, che sull'host è il $(host_id "$owner")."
		fi
		say "  Da dare SULL'HOST, non qui dentro. Uno dei due:"
	else
		say "  La cartella è dell'utente $owner. Da dare come root, uno dei due:"
	fi
	uid=$(host_id "$uid"); gid=$(host_id "$gid")
	for d in "${no[@]}"; do
		[ -n "$host" ] && d=$host${d#"$dir"}
		say "    setfacl -m u:$uid:rwx -m d:u:$uid:rwx '$d'     (aggiunge Eminenza, gli altri restano come sono; serve il pacchetto acl)"
		say "    chown $uid:$gid '$d'     (la cartella diventa di Eminenza)"
	done
	say "  Valgono per quella cartella sola, non per i file già dentro. Lo script non li dà da solo."
	say "  Poi controlla con: $CTL stato"
	((${#ok[@]} > 0)) || [ "${no[0]}" != "$dir" ]
}

# ---- installa --------------------------------------------------------------

good_media() {
	clean_path "$1" || return 1
	[ -d "$1" ] && return 0
	[ -e "$1" ] && { WHY="$1 non è una cartella"; return 1; }
	[ "$1" = /srv/media ] && return 0 # the default is made
	WHY="la cartella $1 non c'è: creala tu prima, o scrivine un'altra"; return 1
}

good_data() {
	local d other
	clean_path "$1" || return 1
	d=$(realpath -m -- "$1")
	if [[ $d =~ ^/(home|media|mnt|opt|srv)$ ]]; then WHY="$1 serve anche ad altri: scegli una cartella dentro"; return 1; fi
	[ -e "$d" ] || return 0
	[ -d "$d" ] || { WHY="$1 non è una cartella"; return 1; }
	[ -f "$d/eminenza.db" ] && return 0
	other=$(find "$d" -mindepth 1 -maxdepth 1 ! -name lost+found ! -name serve.lock ! -name restart.json ! -name link.key ! -name peer-port.json ! -name torrent ! -name catalogo ! -name indexer ! -name player ! -name "$COPIES" ! -name "$ASIDE" ! -name copia-in-corso ! -name ripristino -print -quit)
	[ -z "$other" ] || { WHY="$1 non è vuota e non ha dentro un database di Eminenza (eminenza.db): scegline un'altra"; return 1; }
}

good_config() {
	[ -z "$1" ] && return 0
	[ -f "$1" ] && [ -r "$1" ] || { WHY="il file $1 non c'è o non si legge"; return 1; }
}

inside() { [ "$1" = "$2" ] || [[ $1 = "$2"/* ]]; }

# number_of_folder PATH: the owner of PATH as "UID GID", if a new user can have
# that number: it is a real user (not root, nor one that this container does
# not see) and nobody here has it. So the program can write there with nothing
# changed.
number_of_folder() {
	local u g
	[ -e "$1" ] || return 1
	read -r u g < <(stat -c '%u %g' -- "$1")
	((u >= 100 && u < 65534)) || return 1
	getent passwd "$u" >/dev/null && return 1
	if ((g < 100 || g >= 65534)) || getent group "$g" >/dev/null; then g=$u; fi
	getent group "$g" >/dev/null && return 1
	echo "$u $g"
}

# number_inside PATH: the same of the folders in PATH, when PATH is not of a user
# like that (a dataset of root) and all those it has are of the same one.
number_inside() {
	local all
	all=$(find "$1" -mindepth 1 -maxdepth 1 -type d ! -name lost+found ! -name '.*' -print0 2>/dev/null | while IFS= read -r -d '' d; do number_of_folder "$d" || echo no; done | sort -u)
	[[ $all =~ ^[0-9]+\ [0-9]+$ ]] || return 1
	echo "$all"
}

good_uid() { [[ $1 =~ ^[0-9]{1,5}$ ]] && ((10#$1 >= 100 && 10#$1 < 65534)); }

install_check() {
	[ "$(id -u)" = 0 ] || die "va lanciato da root"
	[ -d /run/systemd/system ] || die "qui non gira systemd: lo script installa un servizio di systemd"
	command -v apt-get >/dev/null || die "questo script è per Debian"
	local id= VERSION_ID=
	id=$(. /etc/os-release && echo "${ID:-} ${VERSION_ID:-}")
	[ "$id" = "debian 13" ] || say "Attenzione: lo script è fatto per Debian 13, qui c'è «$id». Provo lo stesso."
	if [ -e "$INFO" ]; then die "Eminenza è già installata qui. Per aggiornarla: $CTL aggiorna"; fi
	if [ -e "$UNIT" ] && ! grep -qF "$UNIT_MARK" "$UNIT"; then
		die "c'è già un servizio $UNIT che non ha scritto questo script: non lo sovrascrivo. Se è una vecchia Eminenza, fermala e sposta quel file"
	fi
	arch >/dev/null
}

busy_port() { (exec 3<>"/dev/tcp/$1/$2") 2>/dev/null; }

cmd_install() {
	install_check
	local again= old_conf= has_db= files= others= size= num= UID_N= GID_N= data media port sum= k v

	[ -e "$CONF" ] && again=1
	[ -n "$again" ] && : "${EMINENZA_DATI=$(data_dir)}"

	[ -n "$QUIET" ] || say "Installazione di Eminenza. Invio = il valore fra parentesi."
	ask EMINENZA_MEDIA "Cartella dei media (dentro ci staranno download, film e serie)" /srv/media good_media
	ask EMINENZA_DATI "Cartella dei dati di Eminenza (database e impostazioni)" /var/lib/eminenza good_data
	media=$(realpath -m -s -- "$EMINENZA_MEDIA"); data=$(realpath -m -- "$EMINENZA_DATI")
	inside "$(realpath -m -- "$media")" "$data" && die "i media non possono stare nella cartella dei dati ($data)"

	[ -f "$data/eminenza.db" ] && has_db=1
	if [ -n "$has_db" ]; then
		say "In $data c'è già un database di Eminenza: lo uso."
		if [ -e "$data/serve.lock" ] && ! flock -n "$data/serve.lock" true; then
			die "un'altra Eminenza sta usando $data adesso: fermala prima"
		fi
		if [ -z "$again" ] || [ -n "${EMINENZA_CONFIG:-}" ]; then
			ask EMINENZA_CONFIG "File di configurazione di prima, quello con DOWNLOAD_DIR, MOVIES_DIR… (vuoto = nessuno)" "" good_config
		fi
	fi
	good_config "${EMINENZA_CONFIG:-}" || die "EMINENZA_CONFIG: $WHY"
	old_conf=${EMINENZA_CONFIG:-}
	[ -z "$old_conf" ] && [ -n "$again" ] && old_conf=$CONF

	ask EMINENZA_BINARIO "File del programma, se l'hai già (vuoto = lo scarico da GitHub)" "" good_binary_file
	if [ -n "$EMINENZA_BINARIO" ]; then sum=$(sha_of "$EMINENZA_BINARIO"); fi
	if [ -n "${EMINENZA_SOMMA:-}" ]; then
		good_sum "$EMINENZA_SOMMA" || die "EMINENZA_SOMMA: $WHY"
		[ -z "$sum" ] || [ "$sum" = "${EMINENZA_SOMMA,,}" ] || die "la somma di $EMINENZA_BINARIO è $sum, non ${EMINENZA_SOMMA,,}: non installo niente"
	fi
	good_version "${EMINENZA_VERSIONE:-ultima}" || die "EMINENZA_VERSIONE: $WHY"

	if [ -z "$(env_get TMDB_READ_TOKEN "$old_conf")" ] || [ -n "${EMINENZA_TMDB:-}${EMINENZA_TMDB_FILE:-}" ]; then ask_key; fi

	# Which number the user of the service has.
	if getent passwd "$NAME" >/dev/null; then
		UID_N=$(id -u "$NAME"); GID_N=$(id -g "$NAME"); num="c'è già, numero $UID_N"
	elif [ -n "${EMINENZA_UID:-}" ]; then
		good_uid "$EMINENZA_UID" || die "EMINENZA_UID: serve un numero da 100 a 65533"
		getent passwd "$EMINENZA_UID" >/dev/null && die "EMINENZA_UID: il numero $EMINENZA_UID è già di un altro utente"
		UID_N=$EMINENZA_UID; GID_N=$EMINENZA_UID; num="numero $UID_N, scelto da te"
		getent group "$GID_N" >/dev/null && die "EMINENZA_UID: il numero $GID_N è già di un altro gruppo"
	elif v=$(number_of_folder "$media"); then
		read -r UID_N GID_N <<<"$v"; num="numero $UID_N, quello di chi possiede $media"
	elif v=$(number_inside "$media"); then
		read -r UID_N GID_N <<<"$v"; num="numero $UID_N, quello di chi possiede le cartelle dentro $media (un altro: EMINENZA_UID)"
	elif [ -n "$has_db" ] && v=$(number_of_folder "$data/eminenza.db"); then
		read -r UID_N GID_N <<<"$v"; num="numero $UID_N, quello di chi possiede i dati"
	else
		num="nuovo, il numero lo sceglie il sistema"
	fi

	if [ -n "$has_db" ]; then
		files=$(data_find "$data" \( ! -uid "${UID_N:-4294967294}" -o ! -gid "${GID_N:-4294967294}" \) -printf . | wc -c)
		others=$(other_folders "$data")
		size=$(du -shx -- "$data" 2>/dev/null | cut -f1)
	fi

	port=${EMINENZA_PORTA:-}
	if [ -n "$port" ]; then
		[[ $port =~ ^[0-9]{4,5}$ ]] && ((10#$port >= 1024 && 10#$port < 65536)) || die "EMINENZA_PORTA: serve un numero da 1024 a 65535"
	fi
	v=$(env_get LISTEN_ADDR "$old_conf"); v=${v:-:8787}
	if busy_port 127.0.0.1 "${port:-${v##*:}}"; then
		die "la porta ${port:-${v##*:}} è già usata da un altro programma. Scegline un'altra con EMINENZA_PORTA"
	fi

	say ""
	say "Riassunto"
	if [ -n "$EMINENZA_BINARIO" ]; then
		say "  Programma       $EMINENZA_BINARIO"
		say "                  SHA-256 $sum$([ -n "${EMINENZA_SOMMA:-}" ] && echo ' (giusta)')"
	else
		say "  Programma       da GitHub, versione ${EMINENZA_VERSIONE:-ultima}, con la somma controllata"
	fi
	say "  Va in           $BIN, servizio «$NAME» di systemd"
	say "  Utente          $NAME ($num)"
	say "  Media           $media$([ -d "$media" ] && echo ': non cambio né proprietario né permessi' || echo ': non c’è, la creo')"
	if [ -n "$has_db" ]; then
		say "  Dati            $data: C'È GIÀ un database, lo uso ($size)"
		((files > 0)) && say "                  $files fra file e cartelle dei dati passano all'utente $NAME"
		[ -n "$others" ] && say "                  queste cartelle non sono di Eminenza e non le tocco: $others"
		say "                  prima di partire ne faccio una copia in $data/$COPIES"
	else
		say "  Dati            $data (nuova)"
	fi
	say "                  permessi 0700: la leggono solo $NAME e root"
	say "  Configurazione  $CONF$([ -n "$old_conf" ] && [ "$old_conf" != "$CONF" ] && echo " (presa da $old_conf)")$([ "$old_conf" = "$CONF" ] && echo " (c'è già, la tengo)"), la legge solo root"
	if [ -n "$KEY" ]; then say "  Chiave TMDB     data adesso"
	elif [ -n "$(env_get TMDB_READ_TOKEN "$old_conf")" ]; then say "  Chiave TMDB     nella configurazione di prima"
	else say "  Chiave TMDB     la chiede la pagina di Eminenza"; fi
	say "  Pacchetti       ffmpeg, curl, ca-certificates (quelli che mancano)"
	if [ -n "$has_db" ] && [ -z "$old_conf" ]; then
		say ""
		say "  Attenzione: dai dati di una versione prima della 1.0 mancano le impostazioni che stavano"
		say "  nel suo file di configurazione (cartelle, chi scarica, indexer). Meglio darlo: EMINENZA_CONFIG."
	fi
	say ""
	confirm "Procedo?" || { say "Non ho cambiato niente."; exit 0; }

	install_do
}

install_failed() {
	local c=$?
	trap - EXIT
	[ "$c" = 0 ] && return
	set +e
	err ""
	err "L'installazione non è finita. È rimasto:"
	local p
	for p in "$PROG_DIR" "$CONF" "$UNIT" "$CTL"; do [ -e "$p" ] && err "  $p"; done
	getent passwd "$NAME" >/dev/null && err "  l'utente $NAME"
	err "  i pacchetti installati"
	err "Media e dati non sono stati cancellati. Sistemata la causa, rilancia lo script: riprende da qui."
	exit "$c"
}

install_do() {
	local need=() p tmp v ver stamp= unread=()
	trap install_failed EXIT
	trap 'exit 130' INT TERM HUP

	ffmpeg -version >/dev/null 2>&1 && ffprobe -version >/dev/null 2>&1 || need+=(ffmpeg)
	command -v curl >/dev/null || need+=(curl)
	[ -e /etc/ssl/certs/ca-certificates.crt ] || need+=(ca-certificates)
	if ((${#need[@]})); then
		say "Installo ${need[*]}…"
		export DEBIAN_FRONTEND=noninteractive
		apt-get update -qq || die "apt-get update non è riuscito: c'è la rete?"
		apt-get install -y -qq --no-install-recommends "${need[@]}" >/dev/null || die "l'installazione di ${need[*]} non è riuscita"
	fi

	install -d -m 0755 "$PROG_DIR"
	get_program "$PROG_DIR/.nuovo"

	if ! getent passwd "$NAME" >/dev/null; then
		if [ -n "$UID_N" ]; then
			getent group "$NAME" >/dev/null || groupadd --gid "$GID_N" "$NAME"
			useradd --system --uid "$UID_N" --gid "$NAME" --home-dir "$data" --no-create-home --shell /usr/sbin/nologin "$NAME" 2>/dev/null || die "non riesco a creare l'utente $NAME con il numero $UID_N"
		else
			useradd --system --user-group --home-dir "$data" --no-create-home --shell /usr/sbin/nologin "$NAME" || die "non riesco a creare l'utente $NAME"
		fi
	fi
	ver=$(program_version "$PROG_DIR/.nuovo") || die "il file non è un'Eminenza che parte su questa macchina (serve quella per $(arch))"
	say "Programma: Eminenza $ver"
	mv -f -- "$PROG_DIR/.nuovo" "$BIN"

	if [ ! -d "$media" ]; then
		install -d -m 0755 "$media"
		chown "$NAME:$NAME" "$media"
	fi

	# The data: owner and mode of this folder only, and never past a mount.
	mkdir -p -- "$data"
	if [ -n "$has_db" ]; then
		data_find "$data" \( ! -user "$NAME" -o ! -group "$NAME" \) -exec chown -h "$NAME:$NAME" {} + ||
			die "non riesco a dare i dati all'utente $NAME. Se la cartella viene dall'host, lì i file di Eminenza devono essere dell'utente $(host_id "$(id -u "$NAME")")"
	else
		chown "$NAME:$NAME" "$data" || die "non riesco a dare $data all'utente $NAME (se viene dall'host, lì va data all'utente $(host_id "$(id -u "$NAME")"))"
	fi
	chmod 0700 "$data"
	try_write "$data" || die "l'utente $NAME non riesce a scrivere in $data: guarda i permessi delle cartelle sopra"

	write_config
	write_unit
	install -m 0755 "$SELF" "$CTL.nuovo" && mv -f -- "$CTL.nuovo" "$CTL"
	systemctl daemon-reload

	if [ -n "$has_db" ]; then
		systemctl stop "$NAME" 2>/dev/null || true
		room_for_copy || die "$WHY"
		stamp=$(date +%Y%m%d-%H%M%S)
		say "Copio i dati di prima…"
		copy_data "$stamp" || die "la copia dei dati non è riuscita: non avvio niente"
	fi

	say "Avvio Eminenza…"
	systemctl enable "$NAME" >/dev/null 2>&1 || die "non riesco ad attivare il servizio"
	start_service || true
	if ! wait_answer; then
		why_not
		systemctl disable --now "$NAME" >/dev/null 2>&1 || true
		[ -n "$stamp" ] && err "I dati com'erano prima di questo avvio: $data/$COPIES/$stamp"
		die "Eminenza non risponde a $(health_url): l'ho fermata"
	fi

	tmp=$(mktemp "$PROG_DIR/.XXXXXX")
	printf '%s\n' "media=$media" "media_host=${EMINENZA_MEDIA_HOST:-}" "data=$(date +%F)" >"$tmp"
	chmod 0644 "$tmp"
	mv -f -- "$tmp" "$INFO"
	trap - EXIT

	say ""
	say "Fatto: Eminenza $ver è in servizio."
	say "  Aprila da un browser della rete di casa: $(page_url)"
	say "  I dati stanno in $data"
	[ -n "$stamp" ] && say "  I dati com'erano prima: $data/$COPIES/$stamp"
	check_media "$media" "${EMINENZA_MEDIA_HOST:-}" || true
	for p in DOWNLOAD_DIR MOVIES_DIR TV_DIR BACKUP_DIR TORRENT_STATE_DIR SCORING_FILE UI_DEV_DIR FFMPEG_PATH FFPROBE_PATH; do
		v=$(env_get "$p")
		[ -z "$v" ] && continue
		if [[ $v != /* ]] || [ ! -e "$v" ]; then unread+=("$p=$v"); fi
	done
	if ((${#unread[@]})); then
		say "Attenzione: nella configurazione ci sono percorsi che qui non esistono:"
		printf '    %s\n' "${unread[@]}"
		say "  Correggili in $CONF, poi: systemctl restart $NAME"
	fi
	say "  Aggiornare: $CTL aggiorna     Stato: $CTL stato"
}

# write_config: the old configuration without the lines that change, or a new
# one. The key goes from this shell to the file, never through a command.
write_config() {
	local tmp keep=
	install -d -m 0755 /etc/eminenza
	tmp=$(umask 077 && mktemp /etc/eminenza/.eminenza.env.XXXXXX)
	{
		if [ -n "$old_conf" ]; then
			awk -v key="${KEY:+1}" -v port="$port" '
				{ k = $0; sub(/^[ \t]+/, "", k); sub(/=.*/, "", k) }
				k == "DATA_DIR" || key && k == "TMDB_READ_TOKEN" || port && k == "LISTEN_ADDR" { next }
				{ print }' "$old_conf" || die "non riesco a leggere $old_conf"
		else
			printf '%s\n' "# Configurazione di Eminenza, letta da systemd all'avvio (systemctl restart $NAME)." \
				"# Una variabile per riga; i commenti stanno su righe loro. Contiene segreti: la legge solo root." \
				"# Quello che si salva dalla pagina Impostazioni vince su quello che c'è qui." \
				"# Senza la chiave di TMDB, la chiede la pagina di Eminenza."
		fi
		printf 'DATA_DIR=%s\n' "$data"
		[ -n "$port" ] && printf 'LISTEN_ADDR=:%s\n' "$port"
		[ -n "$KEY" ] && printf 'TMDB_READ_TOKEN=%s\n' "$KEY"
		true
	} >"$tmp" || die "non riesco a scrivere $CONF"
	if [ -e "$CONF" ] && [ "$old_conf" != "$CONF" ]; then
		keep=$CONF.prima-$(date +%Y%m%d-%H%M%S)
		mv -- "$CONF" "$keep"
		say "La configurazione che c'era è in $keep"
	fi
	mv -f -- "$tmp" "$CONF"
}

# The protections that need a mount namespace: a container without "nesting"
# refuses them, and then the service would not start at all.
MOUNT_GUARDS=(PrivateTmp=yes ProtectSystem=full ProtectKernelTunables=yes ProtectKernelModules=yes ProtectKernelLogs=yes ProtectControlGroups=yes)

# write_unit. What is not there, and why:
#  - ProtectSystem=strict, ReadWritePaths: the folders are chosen later in the
#    page, and each writable path would be a mount of its own, where the
#    hardlink from the downloads to the library fails (EXDEV);
#  - ProtectHome: the media may be in /home;
#  - PrivateDevices, MemoryDenyWriteExecute, SystemCallFilter: ffmpeg may need
#    the graphics card, or code made at run time;
#  - ProcSubset=pid: the engine reads /proc/meminfo.
write_unit() {
	local guards=() g args=()
	for g in "${MOUNT_GUARDS[@]}"; do args+=(-p "$g"); done
	if systemd-run --quiet --wait --collect -p User="$NAME" "${args[@]}" /bin/true >/dev/null 2>&1; then
		guards=("${MOUNT_GUARDS[@]}")
	else
		say "Questo container non permette alcune protezioni del servizio (manca «nesting»?): le lascio fuori."
	fi
	{
		cat <<-UNIT
			$UNIT_MARK
			[Unit]
			Description=Eminenza
			After=network-online.target
			Wants=network-online.target
			StartLimitIntervalSec=0

			[Service]
			Type=simple
			User=$NAME
			Group=$NAME
			UMask=0022
			WorkingDirectory=/
			EnvironmentFile=$CONF
			ExecStart=$BIN serve
			Restart=on-failure
			RestartSec=10
			KillSignal=SIGTERM
			TimeoutStopSec=60
			NoNewPrivileges=yes
			RestrictSUIDSGID=yes
			RestrictRealtime=yes
			LockPersonality=yes
			RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK
		UNIT
		((${#guards[@]})) && printf '%s\n' "${guards[@]}"
		printf '\n[Install]\nWantedBy=multi-user.target\n'
	} >"$UNIT.nuovo"
	chmod 0644 "$UNIT.nuovo"
	mv -f -- "$UNIT.nuovo" "$UNIT"
}

# ---- eminenza-ctl ----------------------------------------------------------

ctl_check() {
	[ "$(id -u)" = 0 ] || die "va lanciato da root"
	[ -e "$BIN" ] && [ -e "$CONF" ] && [ -e "$UNIT" ] || die "qui Eminenza non è installata (o l'installazione non è finita)"
	getent passwd "$NAME" >/dev/null || die "manca l'utente $NAME"
}

one_at_a_time() {
	exec 9>/run/eminenza-ctl.lock
	flock -n 9 || die "un altro eminenza-ctl sta lavorando"
}

PHASE=
STAMP=

# undo_update: the end of an update that did not go well, wherever it was.
undo_update() {
	local c=$?
	trap - EXIT
	trap '' INT TERM HUP PIPE
	set +e
	rm -f -- "$PROG_DIR/.nuovo" "$PROG_DIR/.nuovo.somme" "$PROG_DIR/.cambio"
	case $PHASE in
	"") exit "$c" ;;
	stopped)
		err "Non ho cambiato niente: faccio ripartire la versione di prima."
		start_service
		if wait_answer; then
			as_owner_rm "$(data_dir)/$COPIES/$STAMP"; rm -rf -- "${BEFORE:?}/$STAMP"; rm -f -- "$RUNNING"
			err "La versione di prima è di nuovo in servizio."
		else
			why_not; err "Anche la versione di prima non risponde: guarda con journalctl -u $NAME"
		fi
		;;
	swapped)
		err "Torno indietro da solo: programma e dati di prima."
		if go_back "$STAMP" data; then
			rm -f -- "$RUNNING"
			err "Fatto: è di nuovo in servizio la versione di prima, con i dati di prima."
			err "I dati toccati dalla versione nuova sono in $PUT_ASIDE (si possono cancellare)."
		else
			why_not
			err "NON sono riuscito a tornare indietro da solo. Non ho cancellato niente:"
			err "  programma di prima  $BEFORE/$STAMP/eminenza"
			err "  dati di prima       $(data_dir)/$COPIES/$STAMP"
			err "Sistemata la causa: $CTL indietro"
		fi
		;;
	esac
	[ "$c" = 0 ] && c=1
	exit "$c"
}

# go_back STAMP [data]: the program of STAMP, and its data if asked; true when it answers.
go_back() {
	systemctl stop "$NAME" || return 1
	if [ "${2:-}" = data ]; then restore_data "$1" || return 1; fi
	put_program "$BEFORE/$1/eminenza" || return 1
	start_service || true
	wait_answer
}

cmd_update() {
	local old new
	ctl_check; one_at_a_time
	[ -e "$RUNNING" ] && die "un aggiornamento di prima si è interrotto a metà. Prima: $CTL indietro"
	good_binary_file "${EMINENZA_BINARIO:-}" || die "$WHY"
	[ -z "${EMINENZA_SOMMA:-}" ] || good_sum "$EMINENZA_SOMMA" || die "$WHY"
	good_version "${EMINENZA_VERSIONE:-ultima}" || die "$WHY"

	trap undo_update EXIT
	trap 'exit 130' INT TERM HUP
	get_program "$PROG_DIR/.nuovo"
	if [ "$(sha_of "$BIN")" = "$(sha_of "$PROG_DIR/.nuovo")" ]; then
		say "È già la versione in servizio: non c'è niente da fare."
		exit 0
	fi
	new=$(program_version "$PROG_DIR/.nuovo") || die "il file non è un'Eminenza che parte su questa macchina. Non ho cambiato niente"
	old=$(program_version "$BIN") || old="sconosciuta"
	say "Da Eminenza $old a Eminenza $new."
	room_for_copy || die "$WHY. Non ho cambiato niente"

	STAMP=$(date +%Y%m%d-%H%M%S)
	install -d -m 0755 "$BEFORE" "$BEFORE/$STAMP"
	cp -p -- "$BIN" "$BEFORE/$STAMP/eminenza"
	printf '%s\n' "$old" >"$BEFORE/$STAMP/versione"
	printf '%s\n' "$STAMP" >"$RUNNING"

	# From here on a closed terminal does not stop the work.
	trap '' HUP PIPE
	PHASE=stopped
	say "Fermo Eminenza…"
	systemctl stop "$NAME" || die "il servizio non si ferma"
	say "Copio i dati…"
	copy_data "$STAMP" || die "la copia dei dati non è riuscita"
	PHASE=swapped
	mv -f -- "$PROG_DIR/.nuovo" "$BIN"
	say "Avvio la versione nuova e aspetto che risponda…"
	start_service || true
	if ! wait_answer; then
		why_not
		die "la versione nuova non risponde"
	fi
	printf '%s\n' "$STAMP" >"$LAST"
	PHASE=
	trap - EXIT
	rm -f -- "$RUNNING"
	drop_others "$STAMP" || true
	say "Fatto: è in servizio Eminenza $new."
	say "La versione di prima ($old) e i dati di prima restano da parte fino al prossimo aggiornamento."
	say "Per tornare indietro: $CTL indietro"
}

cmd_back() {
	local st old data; data=$(data_dir)
	ctl_check; one_at_a_time
	if [ -e "$RUNNING" ]; then
		st=$(cat "$RUNNING")
		[[ $st =~ ^[0-9]{8}-[0-9]{6}$ ]] || die "$RUNNING è rovinato"
		say "L'aggiornamento del ${st:6:2}/${st:4:2} si è interrotto: rimetto quello che c'era prima."
		if [ -e "$data/$COPIES/$st.completa" ]; then
			go_back "$st" data || { why_not; die "la versione di prima non risponde. I dati di prima sono in $data/$COPIES/$st"; }
			say "I dati che c'erano adesso sono in $PUT_ASIDE"
		else # the new program never started
			go_back "$st" || { why_not; die "la versione di prima non risponde"; }
		fi
		rm -f -- "$RUNNING"
		say "Fatto."
		return
	fi
	[ -e "$LAST" ] || die "non c'è una versione di prima a cui tornare"
	st=$(cat "$LAST")
	[[ $st =~ ^[0-9]{8}-[0-9]{6}$ ]] && [ -f "$BEFORE/$st/eminenza" ] || die "manca il programma di prima"
	old=$(cat "$BEFORE/$st/versione" 2>/dev/null || echo "di prima")
	cp -p -- "$BIN" "$BEFORE/$st/eminenza.tolta"
	trap '' HUP PIPE

	if [ -z "${WITH_DATA:-}" ]; then
		say "Torno a Eminenza $old, con i dati di adesso…"
		if go_back "$st"; then
			rm -f -- "$LAST"
			say "Fatto: è in servizio Eminenza $old, e non hai perso niente."
			return
		fi
		why_not
		err "La versione di prima non parte con i dati di adesso: rimetto quella di adesso."
		systemctl stop "$NAME" || true
		put_program "$BEFORE/$st/eminenza.tolta"
		start_service || true
		wait_answer || { why_not; die "non risponde neanche quella di adesso: guarda con journalctl -u $NAME"; }
		die "sei ancora alla versione di adesso. Per tornare anche ai dati del ${st:6:2}/${st:4:2}/${st:0:4} (quello che è successo dopo si perde): $CTL indietro --con-dati"
	fi

	[ -e "$data/$COPIES/$st.completa" ] || die "manca la copia dei dati $data/$COPIES/$st"
	say "Torno a Eminenza $old con i dati del ${st:6:2}/${st:4:2}/${st:0:4}, ore ${st:9:2}:${st:11:2}."
	say "Richieste, impostazioni e download aggiunti dopo non ci saranno più. I dati di adesso li metto da parte."
	confirm "Procedo?" || { say "Non ho cambiato niente."; return; }
	printf '%s\n' "$st" >"$RUNNING"
	go_back "$st" data || { why_not; die "la versione di prima non risponde. I dati di adesso: ${PUT_ASIDE:-$data}. Il programma di adesso: $BEFORE/$st/eminenza.tolta"; }
	rm -f -- "$RUNNING" "$LAST"
	say "Fatto: è in servizio Eminenza $old. I dati che c'erano: $PUT_ASIDE"
}

info() { [ -r "$INFO" ] && sed -n "s/^$1=//p" "$INFO" | head -n 1 || true; }

cmd_state() {
	local v st data; data=$(data_dir)
	ctl_check
	v=$(program_version "$BIN") || v="non si legge"
	say "Versione         $v"
	if answers; then say "Servizio         in funzione, risponde"; else say "Servizio         NON risponde (stato: $(sub_state)). Il registro: journalctl -u $NAME"; fi
	say "Pagina           $(page_url)"
	say "Configurazione   $CONF"
	say "Dati             $data ($(du -shx -- "$data" 2>/dev/null | cut -f1))"
	if [ -e "$RUNNING" ]; then
		say "Attenzione       un aggiornamento si è interrotto a metà: $CTL indietro"
	elif [ -e "$LAST" ]; then
		st=$(cat "$LAST")
		say "Si può tornare   a $(cat "$BEFORE/$st/versione" 2>/dev/null) (aggiornata il ${st:6:2}/${st:4:2}/${st:0:4}): $CTL indietro"
	fi
	v=$(info media)
	if [ -n "$v" ]; then check_media "$v" "$(info media_host)" || true; fi
}

cmd_uninstall() {
	local data media conf_too; data=$(data_dir); media=$(info media)
	ctl_check; one_at_a_time
	say "Tolgo il servizio, il programma ($PROG_DIR) e questo comando."
	say "NON cancello: i dati, i media, la configurazione, l'utente $NAME e i pacchetti."
	confirm "Procedo?" || { say "Non ho cambiato niente."; return; }
	systemctl disable --now "$NAME" >/dev/null 2>&1 || die "il servizio non si ferma: non ho tolto niente"
	rm -f -- "$UNIT"
	systemctl daemon-reload || true
	rm -rf -- "$BEFORE"
	rm -f -- "$BIN" "$INFO" "$LAST" "$RUNNING" "$PROG_DIR"/.nuovo "$PROG_DIR"/.cambio
	rmdir -- "$PROG_DIR" 2>/dev/null || true
	say "Eminenza è disinstallata. È rimasto, e lo cancelli tu se non serve più:"
	say "  dati             $data"
	[ -n "$media" ] && say "  media            $media"
	say "  configurazione   /etc/eminenza (c'è la chiave di TMDB)"
	say "  utente           $NAME (si toglie con: userdel $NAME)"
	rm -f -- "$CTL"
}

usage() {
	cat <<-USO
		Uso, da root:
		  eminenza-install.sh                 installa, con le domande
		  eminenza-ctl aggiorna               scarica la versione nuova e la mette in servizio
		  eminenza-ctl indietro [--con-dati]  torna alla versione di prima
		  eminenza-ctl stato                  dice come sta, e se può scrivere nei media
		  eminenza-ctl disinstalla            toglie il programma; dati e media restano
		Opzioni di installa e aggiorna:
		  --file FILE       usa questo programma invece di scaricarlo   (EMINENZA_BINARIO)
		  --somma SHA256    la somma che deve avere                     (EMINENZA_SOMMA)
		  --versione X.Y.Z  una versione precisa invece dell'ultima     (EMINENZA_VERSIONE)
		  --senza-domande   non chiede niente                           (EMINENZA_SENZA_DOMANDE=1)
		Le altre variabili sono in docs/installazione.md.
	USO
}

main() {
	local cmd=
	# The secret stays in this shell: no command inherits it.
	export -n EMINENZA_TMDB 2>/dev/null || true
	SELF=$(realpath -- "${BASH_SOURCE[0]:-$0}" 2>/dev/null || true)
	[ -f "$SELF" ] || die "salva lo script in un file e lancialo da lì"
	while (($#)); do
		case $1 in
		installa | aggiorna | indietro | stato | disinstalla)
			[ -z "$cmd" ] || die "un comando alla volta"; cmd=$1 ;;
		--file | --somma | --versione)
			(($# >= 2)) || die "$1 vuole un valore"
			case $1 in --file) EMINENZA_BINARIO=$2 ;; --somma) EMINENZA_SOMMA=$2 ;; *) EMINENZA_VERSIONE=$2 ;; esac
			shift ;;
		--con-dati) WITH_DATA=1 ;;
		--senza-domande) QUIET=1 ;;
		-h | --help | aiuto) usage; exit 0 ;;
		*) usage >&2; die "non capisco «$1»" ;;
		esac
		shift
	done
	if [ -z "$cmd" ]; then
		[ "${0##*/}" = eminenza-ctl ] && { usage; exit 2; }
		cmd=installa
	fi
	case $cmd in
	installa) cmd_install ;;
	aggiorna) cmd_update ;;
	indietro) cmd_back ;;
	stato) cmd_state ;;
	disinstalla) cmd_uninstall ;;
	esac
	exit 0
}

main "$@"
