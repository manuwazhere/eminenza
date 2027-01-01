#!/bin/bash
# eminenza-proxmox.sh: on a Proxmox VE host, as root: makes an unprivileged
# Debian 13 container and installs Eminenza in it with eminenza-install.sh,
# which must be in the same folder.
#
# Rules of this file:
#  - no container and no folder that exists is overwritten or deleted; when
#    something fails halfway it says what is left and how to remove it;
#  - the media folder is only mounted; the owner of the data folder changes
#    only when the summary said so;
#  - the TMDB key never goes in the arguments of a process nor on the screen.
set -euo pipefail
export LC_ALL=C.UTF-8
PATH="$PATH:/usr/sbin:/usr/bin:/sbin:/bin"; export PATH

FIRST=100000 # the number, on the host, of root of an unprivileged container
COUNT=65536
DATA_IN=/var/lib/eminenza
CTL=/usr/local/sbin/eminenza-ctl

say() { printf '%s\n' "$*" || true; }
err() { printf '%s\n' "$*" >&2 || true; }
die() { err "ERRORE: $*"; exit 1; }
# A command that nobody expected to fail: never a silent end.
set -E
trap 'err "ERRORE inatteso alla riga $LINENO"' ERR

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

confirm() {
	local a
	[ -n "$QUIET" ] && return 0
	printf '%s [s/N]: ' "$1" >&2
	IFS= read -r a || a=
	[[ $a = [sS] || $a = [sS][iIìÌ] ]]
}

good_key() {
	[[ $1 =~ ^[A-Za-z0-9._-]*$ ]] && return 0
	WHY="la chiave di TMDB ha dei caratteri che una chiave non ha: copiala di nuovo"
	return 1
}

KEY=
ask_key() {
	if [ -n "${EMINENZA_TMDB_FILE:-}" ]; then
		[ -r "$EMINENZA_TMDB_FILE" ] || die "EMINENZA_TMDB_FILE: il file non si legge"
		IFS= read -r KEY <"$EMINENZA_TMDB_FILE" || true
	else
		KEY=${EMINENZA_TMDB:-}
	fi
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

# ---- checks of the answers -------------------------------------------------

number_in() { [[ $1 =~ ^[0-9]{1,9}$ ]] && ((10#$1 >= $2 && 10#$1 <= $3)) || { WHY="serve un numero da $2 a $3"; return 1; }; }

good_ct() {
	number_in "$1" 100 999999999 || return 1
	if [ -e "/etc/pve/lxc/$1.conf" ] || [ -e "/etc/pve/qemu-server/$1.conf" ] || pct status "$1" >/dev/null 2>&1 || qm status "$1" >/dev/null 2>&1; then
		WHY="il numero $1 è già usato: non lo tocco, scegline un altro"; return 1
	fi
	# The other machines of a cluster too.
	pvesh get /cluster/nextid --vmid "$1" >/dev/null 2>&1 || { WHY="il numero $1 è già usato, o Proxmox non lo accetta"; return 1; }
}
good_name() { [[ $1 =~ ^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$ ]] || { WHY="solo lettere, cifre e trattini"; return 1; }; }
good_disk() { number_in "$1" 4 100000; }
good_memory() { number_in "$1" 512 1048576; }
good_cores() { number_in "$1" 1 512; }
storages() { pvesm status --content "$1" 2>/dev/null | awk 'NR > 1 && $3 == "active" { print $1 }'; }
one_of() { grep -qxF -- "$2" <<<"$1"; }
good_rootdir() { one_of "$(storages rootdir)" "$1" || { WHY="«$1» non può tenere container. Ci sono: $(storages rootdir | paste -sd' ')"; return 1; }; }
good_vztmpl() { one_of "$(storages vztmpl)" "$1" || { WHY="«$1» non può tenere i modelli. Ci sono: $(storages vztmpl | paste -sd' ')"; return 1; }; }
good_bridge() { [[ $1 =~ ^[A-Za-z0-9_.-]+$ ]] && [ -e "${EMINENZA_PROVA_NET:-/sys/class/net}/$1" ] || { WHY="la rete «$1» non c'è su questo host"; return 1; }; }
is_ip4() {
	local a b c d x
	[[ $1 =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || return 1
	IFS=. read -r a b c d <<<"$1"
	for x in "$a" "$b" "$c" "$d"; do ((10#$x <= 255)) || return 1; done
}
good_net() {
	[ "$1" = dhcp ] && return 0
	[[ $1 = */* ]] && is_ip4 "${1%/*}" && number_in "${1##*/}" 1 32 && return 0
	WHY="scrivi dhcp, oppure un indirizzo con la maschera, per esempio 192.0.2.10/24"; return 1
}
good_gateway() { is_ip4 "$1" || { WHY="serve l'indirizzo del router, per esempio 192.0.2.1"; return 1; }; }

clean_path() {
	if [[ $1 != /* ]]; then WHY="serve un percorso completo, che comincia con /"; return 1; fi
	if [[ $1 =~ [[:space:]\"\'\\\$\`,:%*?] ]]; then
		WHY="il percorso ha spazi, virgole, virgolette o altri caratteri che Proxmox non accetta"; return 1
	fi
	if [[ $(realpath -m -s -- "$1") =~ ^/((bin|boot|dev|etc|lib|lib64|proc|root|run|sbin|sys|usr|opt/eminenza)(/.*)?|var|var/lib)?$ ]]; then
		WHY="$1 è una cartella del sistema: scegline un'altra"; return 1
	fi
}

inside() { [ "$1" = "$2" ] || [[ $1 = "$2"/* ]]; }

good_media_host() {
	[ -z "$1" ] && return 0
	clean_path "$1" || return 1
	[ -d "$1" ] || { WHY="la cartella $1 non c'è su questo host"; return 1; }
}
good_media_in() {
	local d
	clean_path "$1" || return 1
	d=$(realpath -m -s -- "$1")
	if inside "$d" "$DATA_IN" || inside "$DATA_IN" "$d"; then WHY="lì dentro stanno i dati di Eminenza: scegline un'altra"; return 1; fi
}
good_data_host() {
	local other d
	[ -z "$1" ] && return 0
	clean_path "$1" || return 1
	d=$(realpath -m -- "$1")
	if [[ $d =~ ^/(home|media|mnt|opt|srv)$ ]]; then WHY="$1 serve anche ad altri: scegli una cartella dentro"; return 1; fi
	if [ -n "$EMINENZA_MEDIA_HOST" ] && inside "$(realpath -m -- "$EMINENZA_MEDIA_HOST")" "$d"; then
		WHY="i media non possono stare nella cartella dei dati"; return 1
	fi
	if [ ! -e "$d" ]; then
		[ -d "$(dirname -- "$d")" ] || { WHY="non c'è la cartella che la dovrebbe contenere ($(dirname -- "$d"))"; return 1; }
		return 0 # made after the confirmation
	fi
	[ -d "$d" ] || { WHY="$1 non è una cartella"; return 1; }
	[ -f "$d/eminenza.db" ] && return 0
	other=$(find "$d" -mindepth 1 -maxdepth 1 ! -name lost+found -print -quit)
	[ -z "$other" ] || { WHY="$1 non è vuota e non ha dentro un database di Eminenza (eminenza.db): scegline un'altra"; return 1; }
}
good_file() {
	[ -z "$1" ] && return 0
	[ -f "$1" ] && [ -r "$1" ] || { WHY="il file $1 non c'è o non si legge"; return 1; }
}

# seen_inside N: the number that the user N of the host has in the container.
seen_inside() { if (($1 >= FIRST && $1 < FIRST + COUNT)); then echo $(($1 - FIRST)); else echo ""; fi; }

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

# strangers DIR ACTION...: what of it belongs to users of the host that the container does not see.
strangers() {
	local d=$1 last=$((FIRST + COUNT - 1)); shift
	data_find "$d" \( -uid "-$FIRST" -o -uid "+$last" -o -gid "-$FIRST" -o -gid "+$last" \) "$@"
}

# has_key FILE: a line of the old configuration gives the TMDB key.
has_key() { [ -n "$1" ] && grep -qE '^[[:space:]]*TMDB_READ_TOKEN=[^[:space:]]' "$1"; }

# ---- after a failure -------------------------------------------------------

TMP=
MADE_CT=      # pct create was asked
CREATED=      # and went well
MADE_DATA=
MADE_TEMPLATE=
finish() {
	local c=$?
	trap - EXIT
	[ -n "$TMP" ] && rm -rf -- "$TMP"
	[ "$c" = 0 ] && exit 0
	[ -n "$MADE_CT$MADE_DATA$MADE_TEMPLATE" ] || exit "$c"
	err ""
	err "Mi sono fermato a metà. Non cancello niente da solo. È rimasto:"
	if [ -n "$CREATED" ]; then
		err "  il container $EMINENZA_CT ($EMINENZA_NOME)"
		err "    per guardarci dentro:  pct enter $EMINENZA_CT"
		err "    per toglierlo:         pct stop $EMINENZA_CT; pct destroy $EMINENZA_CT"
		err "    (toglierlo non cancella le cartelle dell'host: media e dati restano)"
	elif [ -n "$MADE_CT" ]; then
		err "  forse un pezzo del container $EMINENZA_CT: guarda con «pct config $EMINENZA_CT»,"
		err "    e se è quello di adesso toglilo con «pct destroy $EMINENZA_CT»"
	fi
	[ -n "$MADE_DATA" ] && err "  la cartella dei dati $EMINENZA_DATI_HOST, fatta adesso"
	[ -n "$MADE_TEMPLATE" ] && err "  il modello di Debian $MADE_TEMPLATE (serve anche ad altri container; pveam remove $MADE_TEMPLATE)"
	exit "$c"
}

usage() {
	cat <<-USO
		Uso, da root su un host Proxmox VE:
		  bash eminenza-proxmox.sh [--file FILE] [--somma SHA256] [--versione X.Y.Z] [--senza-domande]
		Le variabili per rispondere prima alle domande sono in docs/installazione.md.
	USO
}

inside_ct() { pct exec "$EMINENZA_CT" -- "$@"; }

main() {
	local here installer v has_db= owner in owner_in new_owner= net tpl tpl_file sum= mounts files i host_data= size env=() args
	export -n EMINENZA_TMDB 2>/dev/null || true
	while (($#)); do
		case $1 in
		--file | --somma | --versione)
			(($# >= 2)) || die "$1 vuole un valore"
			case $1 in --file) EMINENZA_BINARIO=$2 ;; --somma) EMINENZA_SOMMA=$2 ;; *) EMINENZA_VERSIONE=$2 ;; esac
			shift ;;
		--senza-domande) QUIET=1 ;;
		-h | --help | aiuto) usage; exit 0 ;;
		*) usage >&2; die "non capisco «$1»" ;;
		esac
		shift
	done

	[ "$(id -u)" = 0 ] || die "va lanciato da root"
	for v in pct pveam pvesm pvesh; do
		command -v "$v" >/dev/null || die "manca il comando $v: questo script va lanciato su un host Proxmox VE. Altrove usa eminenza-install.sh"
	done
	here=$(dirname -- "$(realpath -- "${BASH_SOURCE[0]:-$0}")")
	installer=$here/eminenza-install.sh
	[ -f "$installer" ] || die "manca $installer: metti i due script nella stessa cartella"

	[ -n "$QUIET" ] || say "Eminenza in un container nuovo. Invio = il valore fra parentesi."
	v=$(pvesh get /cluster/nextid 2>/dev/null | tr -d '"[:space:]') || v=
	ask EMINENZA_CT "Numero del container" "${v:-100}" good_ct
	ask EMINENZA_NOME "Nome del container" eminenza good_name
	ask EMINENZA_STORAGE "Dove mettere il disco del container (storage)" "$(storages rootdir | sort | awk '/^local-(lvm|zfs)$/ { print; f = 1; exit } { if (!a) a = $0 } END { if (!f) print a }')" good_rootdir
	ask EMINENZA_DISCO "Disco del container, in GB (i media non contano)" 12 good_disk
	ask EMINENZA_MEMORIA "Memoria, in MB" 2048 good_memory
	ask EMINENZA_CORE "Core" 2 good_cores
	v=vmbr0; [ -e "${EMINENZA_PROVA_NET:-/sys/class/net}/vmbr0" ] || v=$(ip -o link show type bridge 2>/dev/null | awk -F': ' 'NR == 1 { print $2 }')
	ask EMINENZA_PONTE "Rete dell'host a cui collegarlo (bridge)" "${v:-vmbr0}" good_bridge
	ask EMINENZA_RETE "Indirizzo: dhcp, oppure fisso con la maschera (192.0.2.10/24)" dhcp good_net
	if [ "$EMINENZA_RETE" != dhcp ]; then
		v=${EMINENZA_RETE%/*}
		ask EMINENZA_GATEWAY "Indirizzo del router" "${v%.*}.1" good_gateway
	fi
	ask EMINENZA_MEDIA_HOST "Cartella dei media su questo host (vuoto = nel disco del container)" "" good_media_host
	if [ -n "$EMINENZA_MEDIA_HOST" ]; then
		EMINENZA_MEDIA_HOST=$(realpath -m -- "$EMINENZA_MEDIA_HOST")
		ask EMINENZA_MEDIA "Con quale percorso si vede dentro il container" "$EMINENZA_MEDIA_HOST" good_media_in
	else
		: "${EMINENZA_MEDIA:=/srv/media}"
		good_media_in "$EMINENZA_MEDIA" || die "EMINENZA_MEDIA: $WHY"
		[ "$EMINENZA_MEDIA" = /srv/media ] || die "EMINENZA_MEDIA serve insieme a EMINENZA_MEDIA_HOST"
	fi
	EMINENZA_MEDIA=$(realpath -m -s -- "$EMINENZA_MEDIA")
	ask EMINENZA_DATI_HOST "Cartella dei dati di Eminenza su questo host (vuoto = nel disco del container)" "" good_data_host
	if [ -n "$EMINENZA_DATI_HOST" ]; then
		EMINENZA_DATI_HOST=$(realpath -m -- "$EMINENZA_DATI_HOST"); host_data=$EMINENZA_DATI_HOST
		if [ -f "$host_data/eminenza.db" ]; then
			has_db=1
			say "In $host_data c'è già un database di Eminenza: lo uso."
			if [ -e "$host_data/serve.lock" ] && ! flock -n "$host_data/serve.lock" true; then
				die "un'altra Eminenza sta usando $host_data adesso: fermala prima"
			fi
			ask EMINENZA_CONFIG "File di configurazione di prima, quello con DOWNLOAD_DIR, MOVIES_DIR… (vuoto = nessuno)" "" good_file
		fi
	fi
	good_file "${EMINENZA_CONFIG:-}" || die "EMINENZA_CONFIG: $WHY"
	ask EMINENZA_BINARIO "File del programma, se l'hai già (vuoto = lo scarico da GitHub)" "" good_file
	[ -n "$EMINENZA_BINARIO" ] && sum=$(sha256sum -- "$EMINENZA_BINARIO" | cut -d' ' -f1)
	if [ -n "${EMINENZA_SOMMA:-}" ]; then
		[[ $EMINENZA_SOMMA =~ ^[0-9a-fA-F]{64}$ ]] || die "EMINENZA_SOMMA: una somma SHA-256 ha 64 cifre fra 0-9 e a-f"
		[ -z "$sum" ] || [ "$sum" = "${EMINENZA_SOMMA,,}" ] || die "la somma di $EMINENZA_BINARIO è $sum, non ${EMINENZA_SOMMA,,}: non faccio niente"
	fi
	if ! has_key "${EMINENZA_CONFIG:-}" || [ -n "${EMINENZA_TMDB:-}${EMINENZA_TMDB_FILE:-}" ]; then ask_key; fi

	# The template: one that is here, or the newest that can be downloaded.
	ask EMINENZA_STORAGE_MODELLI "Dove sta il modello di Debian (storage)" "$(storages vztmpl | sort | awk '$0 == "local" { print; f = 1; exit } { if (!a) a = $0 } END { if (!f) print a }')" good_vztmpl
	tpl=$(pveam list "$EMINENZA_STORAGE_MODELLI" 2>/dev/null | awk '$1 ~ /vztmpl\/debian-13-standard_.*\.tar\./ { print $1 }' | sort -V | tail -n 1) || tpl=

	# The data folder on the host: who has to own it.
	if [ -n "$host_data" ] && [ -e "$host_data" ]; then
		# What root of the container cannot give to the new user has to change here.
		files=$(strangers "$host_data" -printf . | wc -c)
		((files > 0)) && new_owner=1
	fi

	say ""
	say "Riassunto"
	say "  Container       $EMINENZA_CT «$EMINENZA_NOME», Debian 13, non privilegiato, parte con l'host"
	say "  Disco           $EMINENZA_DISCO GB su $EMINENZA_STORAGE"
	say "  Memoria e core  $EMINENZA_MEMORIA MB, $EMINENZA_CORE core"
	if [ "$EMINENZA_RETE" = dhcp ]; then say "  Rete            $EMINENZA_PONTE, indirizzo dato dal router (dhcp)"
	else say "  Rete            $EMINENZA_PONTE, $EMINENZA_RETE, router $EMINENZA_GATEWAY"; fi
	if [ -n "$EMINENZA_MEDIA_HOST" ]; then
		say "  Media           $EMINENZA_MEDIA_HOST, dentro si vede come $EMINENZA_MEDIA"
		say "                  non cambio né proprietario né permessi"
		owner=$(stat -c %u -- "$EMINENZA_MEDIA_HOST"); owner_in=$(seen_inside "$owner")
		# The folders in it may all be of one user: the script inside takes that number.
		v=$(find "$EMINENZA_MEDIA_HOST" -mindepth 1 -maxdepth 1 -type d ! -name lost+found ! -name '.*' -exec stat -c %u -- {} + 2>/dev/null | sort -u)
		[[ $v =~ ^[0-9]+$ ]] && v=$(seen_inside "$v") || v=
		if [ -z "${EMINENZA_UID:-}" ] && [ -n "$v" ] && ((v >= 100 && v < 65534)) && { [ -z "$owner_in" ] || [ "$owner_in" = 0 ]; }; then
			say "                  è dell'utente $owner dell'host, le cartelle dentro del $((FIRST + v)): Eminenza prende il numero $v"
			say "                  e scrive in quelle. Una cartella nuova lì accanto la crei tu, dello stesso utente"
		elif [ -z "$owner_in" ] || [ "$owner_in" = 0 ]; then
			say "                  è dell'utente $owner dell'host: Eminenza potrebbe non poterci scrivere. Lo provo, e alla fine dico il comando"
		fi
		mounts=$(findmnt -rn -o TARGET 2>/dev/null | awk -v d="$EMINENZA_MEDIA_HOST/" 'index($0, d) == 1') || mounts=
		if [ -n "$mounts" ]; then
			say "                  Attenzione: dentro ci sono altri dischi o dataset, che nel container si vedranno VUOTI:"
			while IFS= read -r v; do say "                    $v"; done <<<"$mounts"
		fi
	else
		say "  Media           nel disco del container ($EMINENZA_MEDIA): ci stanno al massimo $EMINENZA_DISCO GB"
	fi
	if [ -z "$host_data" ]; then
		say "  Dati            nel disco del container ($DATA_IN)"
	elif [ -n "$has_db" ]; then
		size=$(du -shx -- "$host_data" | cut -f1)
		say "  Dati            $host_data: C'È GIÀ un database, lo uso ($size)"
		say "                  i file dei dati passano all'utente di Eminenza nel container, permessi 0700"
		v=$(other_folders "$host_data")
		[ -n "$v" ] && say "                  queste cartelle non sono di Eminenza e non le tocco: $v"
		say "                  prima di partire ne faccio una copia lì dentro (prima-dell-aggiornamento)"
	elif [ -e "$host_data" ]; then
		say "  Dati            $host_data, vuota: passa all'utente di Eminenza nel container, permessi 0700"
	else
		say "  Dati            $host_data: non c'è, la creo"
	fi
	if [ -n "$new_owner" ]; then
		say "                  $files fra file e cartelle dei dati sono di utenti che il container non vede: cambio il proprietario da qui"
	fi
	if [ -n "${EMINENZA_CONFIG:-}" ]; then say "  Configurazione  presa da $EMINENZA_CONFIG"
	elif [ -n "$has_db" ]; then
		say "  Configurazione  nuova. Attenzione: dai dati di una versione prima della 1.0 mancano le impostazioni"
		say "                  del suo file di configurazione (cartelle, chi scarica, indexer). Meglio darlo: EMINENZA_CONFIG"
	fi
	if [ -n "$EMINENZA_BINARIO" ]; then
		say "  Programma       $EMINENZA_BINARIO"
		say "                  SHA-256 $sum$([ -n "${EMINENZA_SOMMA:-}" ] && echo ' (giusta)')"
	else
		say "  Programma       da GitHub, versione ${EMINENZA_VERSIONE:-ultima}, con la somma controllata"
	fi
	if [ -n "$KEY" ]; then say "  Chiave TMDB     data adesso"
	elif has_key "${EMINENZA_CONFIG:-}"; then say "  Chiave TMDB     nella configurazione di prima"
	else say "  Chiave TMDB     la chiede la pagina di Eminenza"; fi
	if [ -n "$tpl" ]; then say "  Modello         $tpl (c'è già)"; else say "  Modello         Debian 13, lo scarico su $EMINENZA_STORAGE_MODELLI"; fi
	say ""
	confirm "Procedo?" || { say "Non ho cambiato niente."; exit 0; }

	trap finish EXIT
	trap 'exit 130' INT TERM HUP

	if [ -z "$tpl" ]; then
		say "Scarico il modello di Debian 13…"
		pveam update >/dev/null || die "pveam update non è riuscito: c'è la rete?"
		tpl_file=$(pveam available --section system | awk -v a="_$(dpkg --print-architecture)." '$2 ~ /^debian-13-standard_/ && index($2, a) { print $2 }' | sort -V | tail -n 1)
		[ -n "$tpl_file" ] || die "Proxmox non offre un modello di Debian 13: aggiorna l'host (pve-container)"
		pveam download "$EMINENZA_STORAGE_MODELLI" "$tpl_file" >/dev/null || die "non riesco a scaricare $tpl_file"
		tpl=$EMINENZA_STORAGE_MODELLI:vztmpl/$tpl_file
		MADE_TEMPLATE=$tpl
	fi

	# Asked again: the questions may have taken long, and pct create does refuse
	# a number in use, but a clear word costs nothing.
	good_ct "$EMINENZA_CT" || die "$WHY"

	if [ -n "$host_data" ]; then
		if [ ! -e "$host_data" ]; then
			mkdir -m 0700 -- "$host_data" || die "non riesco a creare $host_data"
			MADE_DATA=1; new_owner=1
		fi
		if [ -n "$new_owner" ]; then
			strangers "$host_data" -exec chown -h "$FIRST:$FIRST" {} + ||
				die "non riesco a cambiare il proprietario di $host_data"
		fi
	fi

	net="name=eth0,bridge=$EMINENZA_PONTE,ip=$EMINENZA_RETE"
	[ "$EMINENZA_RETE" = dhcp ] || net+=",gw=$EMINENZA_GATEWAY"
	# nesting: systemd of Debian 13 makes mount namespaces for its own services
	# and for the protections of ours; without, an unprivileged container starts
	# with some of them failed. It is what the page of Proxmox proposes too.
	args=("$EMINENZA_CT" "$tpl" --hostname "$EMINENZA_NOME" --ostype debian --unprivileged 1 --features nesting=1
		--cores "$EMINENZA_CORE" --memory "$EMINENZA_MEMORIA" --swap 512
		--rootfs "$EMINENZA_STORAGE:$EMINENZA_DISCO" --net0 "$net" --onboot 1 --timezone host)
	[ -n "$EMINENZA_MEDIA_HOST" ] && args+=(--mp0 "$EMINENZA_MEDIA_HOST,mp=$EMINENZA_MEDIA")
	[ -n "$host_data" ] && args+=(--mp1 "$host_data,mp=$DATA_IN")
	say "Creo il container $EMINENZA_CT…"
	MADE_CT=1
	pct create "${args[@]}" >/dev/null || die "pct create non è riuscito"
	CREATED=1
	pct start "$EMINENZA_CT" || die "il container non parte"

	say "Aspetto la rete del container…"
	for ((i = 0; ; i++)); do
		inside_ct getent hosts deb.debian.org >/dev/null 2>&1 && break
		((i < ${EMINENZA_ATTESA_RETE:-60})) || die "il container non arriva a internet: controlla rete e DNS"
		sleep 1
	done

	inside_ct mkdir -p -m 0700 /root/eminenza || die "non riesco a lavorare dentro il container"
	pct push "$EMINENZA_CT" "$installer" /root/eminenza/eminenza-install.sh --perms 0700 || die "non riesco a copiare lo script nel container"
	env=(EMINENZA_SENZA_DOMANDE=1 "EMINENZA_MEDIA=$EMINENZA_MEDIA" "EMINENZA_MEDIA_HOST=$EMINENZA_MEDIA_HOST" "EMINENZA_DATI=$DATA_IN")
	for v in EMINENZA_SOMMA EMINENZA_VERSIONE EMINENZA_UID EMINENZA_PORTA EMINENZA_ATTESA; do
		[ -n "${!v:-}" ] && env+=("$v=${!v}")
	done
	if [ -n "$EMINENZA_BINARIO" ]; then
		pct push "$EMINENZA_CT" "$EMINENZA_BINARIO" /root/eminenza/programma --perms 0600 || die "non riesco a copiare il programma nel container"
		env+=(EMINENZA_BINARIO=/root/eminenza/programma)
	fi
	if [ -n "${EMINENZA_CONFIG:-}" ]; then
		pct push "$EMINENZA_CT" "$EMINENZA_CONFIG" /root/eminenza/configurazione --perms 0600 || die "non riesco a copiare la configurazione nel container"
		env+=(EMINENZA_CONFIG=/root/eminenza/configurazione)
	fi
	if [ -n "$KEY" ]; then
		# From this shell to a file only root reads, and from there to the container.
		TMP=$(umask 077 && mktemp -d)
		(umask 077 && printf '%s\n' "$KEY" >"$TMP/chiave")
		pct push "$EMINENZA_CT" "$TMP/chiave" /root/eminenza/chiave --perms 0600 || die "non riesco a passare la chiave al container"
		env+=(EMINENZA_TMDB_FILE=/root/eminenza/chiave)
	fi

	say "Installo Eminenza nel container…"
	say ""
	v=0
	# "pct exec" keeps the environment: the paths of this host mean nothing in there.
	inside_ct env -u EMINENZA_TMDB -u EMINENZA_TMDB_FILE -u EMINENZA_CONFIG -u EMINENZA_BINARIO "${env[@]}" bash /root/eminenza/eminenza-install.sh installa || v=$?
	# The secrets and the program do not stay there twice.
	inside_ct rm -f /root/eminenza/chiave /root/eminenza/configurazione /root/eminenza/programma || err "Attenzione: nel container è rimasta la cartella /root/eminenza, forse con la chiave di TMDB"
	[ "$v" = 0 ] || die "l'installazione dentro il container non è riuscita: il motivo è qui sopra"

	say ""
	say "Il container $EMINENZA_CT è pronto. Da questo host:"
	say "  stato            pct exec $EMINENZA_CT -- $CTL stato"
	say "  aggiornare       pct exec $EMINENZA_CT -- $CTL aggiorna"
	say "  entrare          pct enter $EMINENZA_CT"
	if [ -n "$EMINENZA_MEDIA_HOST$host_data" ]; then
		say "Le cartelle dell'host non entrano nei backup di Proxmox (vzdump): quelle le salvi tu."
	fi
}

main "$@"
