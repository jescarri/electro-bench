#!/usr/bin/env bash
# Install the jig on the Pi, or update it: install.sh user@pi
#
# Takes the Pi from any earlier state to a running jig that starts on boot. Repeating it is safe: what is already
# in place is left alone, tokens and the bench config are kept, and a token is printed only when the Pi has none.
#
# The change to NetworkManager could cut off SSH. pi-setup.sh therefore starts a timer on the Pi that undoes it,
# and this script stops the timer only after a new SSH connection has worked. JIG_INSTALL_CONFIRM=no skips that
# confirmation, to test the rollback.
set -euo pipefail
pi=${1:?use: install.sh user@pi}
cd "$(dirname "$0")/.."

[[ -x bin/arm64/jigd ]] || { echo "install: bin/arm64/jigd is missing; run make build" >&2; exit 1; }
dir=$(ssh "$pi" mktemp -d)
scp -q bin/arm64/jigd deploy/pi-setup.sh deploy/net-rollback.sh deploy/fetch-esptool.sh deploy/bench.example.yaml \
  deploy/jigd.service "$pi:$dir/"
status=0
# shellcheck disable=SC2029 # the folder is meant to expand here
out=$(ssh "$pi" "sudo bash $dir/pi-setup.sh $dir; status=\$?; sudo rm -rf $dir; exit \$status") || status=$?
printf '%s\n' "$out" | grep -v '^rollback-armed$' || true

if ((status)); then
  if grep -qx 'rollback-armed' <<<"$out"; then
    echo "install: failed; the Pi undoes its network change within 90 seconds" >&2
  elif ((status == 255)); then # ssh itself failed, so the last lines may be missing
    echo "install: the connection to the Pi broke; the Pi may undo its network change within 90 seconds" >&2
  else
    echo "install: failed" >&2
  fi
  exit "$status"
fi
if grep -qx 'rollback-armed' <<<"$out"; then
  if [[ ${JIG_INSTALL_CONFIRM:-yes} == no ]]; then
    echo "install: not confirmed; the Pi restores its network configuration within 90 seconds"
    exit 0
  fi
  # A new connection, not the one that made the change: it proves that SSH still works.
  status=0
  ssh -o ConnectTimeout=10 -o ControlPath=none "$pi" sudo /opt/jig/net-rollback.sh confirm || status=$?
  if ((status && status != 255)); then
    echo "install: the network change was not confirmed, or undone before that; run the install again" >&2
    exit 1
  elif ((status)); then
    echo "install: no new SSH connection; the Pi restores its network configuration within 90 seconds" >&2
    exit 1
  fi
  echo "changed: network configuration confirmed"
fi
host=${pi#*@}
echo "the jig runs on http://$host:8080"
