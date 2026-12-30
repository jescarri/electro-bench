#!/usr/bin/env bash
# Unpacks Ubuntu's or Debian's mosquitto into bin/mosquitto/, for a machine where it is not installed and there is no sudo.
# Installs nothing: no service, no AppArmor rule. `make test` uses it when it is there. To remove it: rm -r bin/mosquitto
set -euo pipefail
cd "$(dirname "$0")/.."
dest=$PWD/bin/mosquitto

for p in apt-get apt-cache dpkg-deb ldd; do
	command -v "$p" >/dev/null || { echo "$p is missing: install mosquitto as docs/installed-software.md says" >&2; exit 2; }
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/debs" "$work/root"

# Newest version first. The esm versions need an Ubuntu Pro login, so the next one is tried after them.
fetch() {
	local v
	for v in $(apt-cache madison "$1" | awk -F'|' '{ gsub(/ /, "", $2); if (!seen[$2]++) print $2 }'); do
		if (cd "$work/debs" && apt-get download "$1=$v") >>"$work/log" 2>&1; then
			echo "$1 $v"
			return
		fi
	done
	cat "$work/log" >&2
	echo "cannot download $1" >&2
	return 1
}

fetch mosquitto
for p in $(apt-cache depends mosquitto | awk '$1 == "Depends:" && $2 ~ /^lib/ { print $2 }'); do
	dpkg-query -W -f '${Status}' "$p" 2>/dev/null | grep -q '^install ok installed' || fetch "$p"
done
for d in "$work"/debs/*.deb; do dpkg-deb -x "$d" "$work/root"; done

# Every folder with an unpacked library, relative to the root. None when all of them were installed already.
mapfile -t folders < <(find "$work/root" -name 'lib*.so*' -printf '%P\n' | xargs -r -d '\n' dirname | sort -u)
path_under() { # the folders as a library path under $1
	local IFS=:
	echo "${folders[*]/#/$1/}"
}
missing=$(LD_LIBRARY_PATH=$(path_under "$work/root") ldd "$work/root/usr/sbin/mosquitto" | awk '/not found/ { print $1 }')
[ -z "$missing" ] || { echo "libraries still missing: $missing" >&2; exit 1; }

rm -rf "$dest"
mkdir -p "$dest"
mv "$work/root" "$dest/root"
cat >"$dest/mosquitto" <<EOF
#!/bin/sh
LD_LIBRARY_PATH='$(path_under "$dest/root")' exec '$dest/root/usr/sbin/mosquitto' "\$@"
EOF
chmod +x "$dest/mosquitto"
echo "unpacked: $dest/mosquitto"
