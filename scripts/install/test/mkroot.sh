#!/bin/bash
# mkroot.sh DIR SHIMS: a small Debian in DIR for the tests: /usr of this machine
# read only, everything else new and empty, SHIMS first in the PATH. Only
# inside the namespaces of run.sh.
set -euo pipefail
r=$1 shims=$2
mkdir -p "$r"
mount -t tmpfs tmpfs "$r"
mkdir -p "$r"/{usr,proc,dev,etc/ssl/certs,etc/alternatives,etc/systemd/system,run/systemd/system,tmp,var/lib,srv,mnt,opt,root,shims,state}
for d in bin sbin lib lib64; do ln -s "usr/$d" "$r/$d"; done
mount --bind /usr "$r/usr"
mount --bind /etc/alternatives "$r/etc/alternatives"
mount -t tmpfs tmpfs "$r/usr/local"
mkdir -p "$r"/usr/local/{bin,sbin}
mount --rbind /proc "$r/proc"
mount --rbind /dev "$r/dev"
mount --bind "$shims" "$r/shims"
cp /etc/ld.so.cache "$r/etc/" 2>/dev/null || true
printf 'root:x:0:0:root:/root:/bin/bash\nnobody:x:65534:65534::/:/usr/sbin/nologin\n' >"$r/etc/passwd"
printf 'root:x:0:\nnogroup:x:65534:\n' >"$r/etc/group"
printf 'passwd: files\ngroup: files\nhosts: files\n' >"$r/etc/nsswitch.conf"
printf '127.0.0.1 localhost\n192.0.2.80 deb.debian.org\n' >"$r/etc/hosts"
printf 'ID=debian\nVERSION_ID="13"\n' >"$r/etc/os-release"
touch "$r/etc/ssl/certs/ca-certificates.crt"
