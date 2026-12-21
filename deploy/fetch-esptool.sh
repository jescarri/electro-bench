#!/usr/bin/env bash
# Download the pinned standalone esptool and install it. Run on the Pi as root:
#   fetch-esptool.sh [install dir, default /opt/jig]
# Repeating it is safe: nothing is downloaded when the pinned version is already there.
set -euo pipefail

VERSION=5.7.0
dest=${1:-/opt/jig}

case $(uname -m) in
  aarch64) arch=aarch64 sum=fdfca2b662987d76c0c22acee8ef0f07cb57e2e3a54d374cf17409bc14778e07 ;;
  x86_64) arch=amd64 sum=f35ac7ab299b1fcdcf2a583ef447705dcc2409c48ecf34178bb30587253b042b ;;
  *) echo "fetch-esptool: no pinned build for $(uname -m)" >&2; exit 1 ;;
esac

target=$dest/esptool-$VERSION
if [[ ! -x $target/esptool ]]; then
  mkdir -p "$dest"
  tmp=$(mktemp -d "$dest/.esptool.XXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  archive=$tmp/esptool.tar.gz
  curl -fsSL --retry 3 -o "$archive" \
    "https://github.com/espressif/esptool/releases/download/v$VERSION/esptool-v$VERSION-linux-$arch.tar.gz"
  echo "$sum  $archive" | sha256sum -c --quiet -
  mkdir "$tmp/x"
  tar -xzf "$archive" -C "$tmp/x" --strip-components=1 --no-same-owner
  chmod -R u+rwX,go+rX "$tmp/x"
  rm -rf "$target"
  mv "$tmp/x" "$target"
fi
ln -sfn "esptool-$VERSION/esptool" "$dest/esptool"
"$dest/esptool" version
