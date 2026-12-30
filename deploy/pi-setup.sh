#!/usr/bin/env bash
# The part of install.sh that runs on the Pi as root: pi-setup.sh <folder with the copied files>
# Every step checks first and changes only what is not in place yet; each change prints one "changed:" line.
# Prints "rollback-armed" when the network configuration is about to change; install.sh must then confirm it.
set -euo pipefail
# Empty, except in test/scripts/install_test.py: the folder that stands for the Pi's root. sudo does not pass it on.
root=${JIG_ROOT:-}
src=${1:?use: pi-setup.sh <folder>}
changes=0
changed() { echo "changed: $*"; changes=$((changes + 1)); }
export DEBIAN_FRONTEND=noninteractive

# 1. Packages from Debian. Their own services must not start, so policy-rc.d blocks them during the install.
policy="$root/usr/sbin/policy-rc.d"
policy_text=$'#!/bin/sh\nexit 101'
drop_policy() { # only the file that this script writes, never someone else's
  if cmp -s "$policy" <(printf '%s\n' "$policy_text"); then rm -f "$policy"; fi
}
drop_policy # left by an install that failed
missing=()
for p in hostapd mosquitto dnsmasq-base wpasupplicant iw rfkill nftables iproute2; do
  [[ $(dpkg-query -W -f '${db:Status-Status}' "$p" 2>/dev/null) == installed ]] || missing+=("$p")
done
if ((${#missing[@]})); then
  if [[ ! -e $policy ]]; then
    trap drop_policy EXIT
    printf '%s\n' "$policy_text" >"$policy"
    chmod 755 "$policy"
  fi
  apt-get update -qq
  apt-get install -y -qq --no-install-recommends "${missing[@]}" >/dev/null
  drop_policy
  changed "installed ${missing[*]}"
fi

# 2. The packages' own services stay off for good: the jig runs these programs itself.
for s in mosquitto hostapd dnsmasq; do
  if [[ $(systemctl is-enabled "$s.service" 2>/dev/null) != masked ]]; then
    systemctl stop "$s.service" 2>/dev/null || true
    systemctl mask --quiet "$s.service" 2>/dev/null
    changed "masked $s.service"
  fi
done

# The ports of jigd and its broker must be free, or held by the jig itself: jigd and the mosquitto that it starts are
# both in jigd.service.
holders() { # holders PORT: a line "program unit" for each program that listens on it, at any address
  local state address rest pid
  ss -ltnpH | while read -r state _ _ address _ rest; do
    [[ $state == LISTEN && ${address##*:} == "$1" ]] || continue
    if [[ $rest != *pid=* ]]; then echo "unknown -"; continue; fi
    while [[ $rest =~ \(\"([^\"]*)\",pid=([0-9]+) ]]; do
      pid=${BASH_REMATCH[2]}
      echo "${BASH_REMATCH[1]// /_} $(ps -o unit= -p "$pid" || echo -)"
      rest=${rest#*"pid=$pid"}
    done
  done
}
ports_free() {
  local port program unit free=0
  for port in 8080 8081 1883 18830; do
    while read -r program unit; do
      [[ $unit == jigd.service ]] && continue
      echo "install: $program ($unit) already listens on port $port, which the jig needs; stop it and install again" >&2
      free=1
    done < <(holders "$port" | sort -u)
  done
  return $free
}
ports_free || exit 1

# 3. The pinned esptool.
install -d -m 755 "$root/opt/jig"
if [[ ! -x "$root/opt/jig/esptool-5.7.0/esptool" ]]; then
  bash "$src/fetch-esptool.sh" "$root/opt/jig" >/dev/null
  changed "installed esptool 5.7.0"
fi
for f in fetch-esptool.sh net-rollback.sh; do
  if ! cmp -s "$src/$f" "$root/opt/jig/$f"; then
    install -m 755 "$src/$f" "$root/opt/jig/$f"
    changed "installed $root/opt/jig/$f"
  fi
done

# 4. Both radios unblocked. NetworkManager blocks WiFi on boot when its saved radio state is off, also for an
# interface it leaves alone; systemd-rfkill saves and restores the rest.
if [[ $(nmcli radio wifi) != enabled ]]; then
  nmcli radio wifi on
  changed "WiFi radio on in NetworkManager"
fi
for r in wlan bluetooth; do
  if rfkill -n -o SOFT -r list "$r" | grep -q '^blocked'; then
    rfkill unblock "$r"
    changed "unblocked $r"
  fi
done

# 5. WiFi country CA, now and on every boot.
country="$root/etc/modprobe.d/jig-wifi-country.conf"
want='options cfg80211 ieee80211_regdom=CA'
if [[ $(cat "$country" 2>/dev/null) != "$want" ]]; then
  echo "$want" >"$country"
  changed "WiFi country CA in $country"
fi
if ! iw reg get | grep -q '^country CA'; then
  iw reg set CA
  changed "WiFi country set to CA"
fi

# 6. The bench config, only when there is none.
install -d -m 755 "$root/etc/jig"
if [[ ! -e "$root/etc/jig/bench.yaml" ]]; then
  install -m 644 "$src/bench.example.yaml" "$root/etc/jig/bench.yaml"
  changed "installed $root/etc/jig/bench.yaml from the example"
fi

# 7. The service, started on boot. A unit left in /run by an older deploy would hide this one.
restart=no
if ! cmp -s "$src/jigd" "$root/opt/jig/jigd"; then
  install -m 755 "$src/jigd" "$root/opt/jig/jigd.new"
  mv "$root/opt/jig/jigd.new" "$root/opt/jig/jigd"
  restart=yes
  changed "installed $root/opt/jig/jigd"
fi
if [[ -e "$root/run/systemd/system/jigd.service" ]]; then
  rm -f "$root/run/systemd/system/jigd.service"
  restart=yes
  changed "removed $root/run/systemd/system/jigd.service"
fi
if ! cmp -s "$src/jigd.service" "$root/etc/systemd/system/jigd.service"; then
  install -m 644 "$src/jigd.service" "$root/etc/systemd/system/jigd.service"
  restart=yes
  changed "installed $root/etc/systemd/system/jigd.service"
fi
[[ $restart == no ]] || systemctl daemon-reload
if [[ $(systemctl is-enabled jigd.service 2>/dev/null) != enabled ]]; then
  systemctl enable --quiet jigd.service
  changed "enabled jigd.service"
fi

# 8. NetworkManager leaves wlan0 to the jig; eth0 stays as it is. The rollback is armed first, in case this cuts
# off SSH.
nm="$root/etc/NetworkManager/conf.d/90-jig.conf"
nm_want=$'# The jig runs WiFi on wlan0 itself (electro-bench, deploy/pi-setup.sh).\n[keyfile]\nunmanaged-devices=interface-name:wlan0'
# An install that failed less than 90 seconds ago made the change, and it would still be undone: count from now again, so
# that this install has the time to confirm it.
if systemctl is-active --quiet jig-net-rollback.timer; then
  extended=0
  "$root/opt/jig/net-rollback.sh" extend || extended=$?
  case $extended in
    0) echo rollback-armed ;;
    3) ;; # just undone: it is made again below
    *) echo "install: the countdown for the network change could not start again" >&2; exit 1 ;;
  esac
fi
if [[ $(cat "$nm" 2>/dev/null) != "$nm_want" ]]; then
  "$root/opt/jig/net-rollback.sh" arm
  echo rollback-armed # at once: install.sh must know it also when the rest fails
  printf '%s\n' "$nm_want" >"$nm"
  nmcli general reload conf
  nmcli device set wlan0 managed no
  changed "wlan0 left alone by NetworkManager ($nm)"
fi

if [[ $restart == yes ]] || ! systemctl is-active --quiet jigd.service; then
  systemctl restart jigd.service
  changed "started jigd"
fi
jigd_on() { [[ $'\n'$(holders "$1")$'\n' == *$'\njigd jigd.service\n'* ]]; }
wait_for_jigd() { # wait_for_jigd TRIES: until jigd itself has both ports
  local _
  for _ in $(seq "$1"); do
    if jigd_on 8080 && jigd_on 8081; then return 0; fi
    sleep 0.5
  done
  return 1
}
# jigd tries 8081 only when it starts, so one that has only 8080 is restarted, once.
if ! wait_for_jigd 40 && jigd_on 8080; then
  systemctl restart jigd.service
  changed "restarted jigd, which did not listen on port 8081"
  wait_for_jigd 40 || true
fi
for port in 8080 8081; do
  jigd_on "$port" && continue
  journalctl -u jigd -n 20 --no-pager >&2
  ports_free || true
  echo "install: jigd does not listen on port $port" >&2
  exit 1
done

# 9. The first token, only when there is none. It is shown once.
if [[ -z $("$root/opt/jig/jigd" token list) ]]; then
  token=$("$root/opt/jig/jigd" token create first)
  changed "created the token \"first\""
  echo "token: $token"
  echo "on your machine: echo <token> | jig login http://$(hostname -I | cut -d' ' -f1):8080"
fi

((changes)) || echo "nothing changed"
