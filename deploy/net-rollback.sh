#!/usr/bin/env bash
# Undo or keep the jig's change to NetworkManager. Installed by pi-setup.sh as /opt/jig/net-rollback.sh; run as root.
#   net-rollback.sh arm       save the configuration and restore it in 90 seconds unless confirmed
#   net-rollback.sh extend    count the 90 seconds from now again; exits with 3 when there is nothing left to undo,
#                             and undoes the change at once when the countdown cannot start
#   net-rollback.sh confirm   keep the new configuration; fails when it was undone already
#   net-rollback.sh restore   put the saved configuration back now (the timer runs this)
set -euo pipefail
root=${JIG_ROOT:-} # as in pi-setup.sh

conf="$root/etc/NetworkManager/conf.d/90-jig.conf"
saved="$root/var/lib/jig-install/90-jig.conf.before"
absent="$root/var/lib/jig-install/90-jig.conf.absent"
unit=jig-net-rollback

countdown() { # its last command gives its status
  systemctl reset-failed "$unit.timer" "$unit.service" 2>/dev/null || true
  systemd-run --quiet --unit="$unit" --on-active=90 --timer-property=AccuracySec=1s "$root/opt/jig/net-rollback.sh" restore
}
# Stop the countdown, and see whether it was in time. A restore that has begun is waited for.
stop_in_time() {
  systemctl stop "$unit.timer" 2>/dev/null || true
  local _
  for _ in {1..50}; do
    systemctl is-active --quiet "$unit.service" || break
    sleep 0.2
  done
  [[ -e $saved || -e $absent ]]
}

case ${1:-} in
  arm)
    mkdir -p "$root/var/lib/jig-install"
    rm -f "$saved" "$absent"
    if [[ -e $conf ]]; then cp -p "$conf" "$saved"; else touch "$absent"; fi
    systemctl stop "$unit.timer" 2>/dev/null || true
    countdown
    ;;
  extend)
    stop_in_time || exit 3
    if ! countdown; then
      "$0" restore
      exit 1
    fi
    ;;
  confirm)
    if ! stop_in_time; then
      echo "net-rollback: nothing to confirm: the network change was undone, or confirmed before" >&2
      exit 1
    fi
    rm -f "$saved" "$absent"
    ;;
  restore)
    if [[ -e $absent ]]; then
      rm -f "$conf"
    elif [[ -e $saved ]]; then
      cp -p "$saved" "$conf"
    else
      echo "net-rollback: nothing saved to restore" >&2
      exit 1
    fi
    rm -f "$saved" "$absent"
    nmcli general reload conf
    if ! grep -qs 'interface-name:wlan0' "$conf"; then nmcli device set wlan0 managed yes || true; fi
    echo "net-rollback: restored the network configuration from before the install"
    ;;
  *)
    echo "use: net-rollback.sh arm|extend|confirm|restore" >&2
    exit 2
    ;;
esac
