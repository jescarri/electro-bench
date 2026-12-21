#!/usr/bin/env bash
# Copy bin/arm64/jigd to the Pi and start it as a transient systemd unit: deploy.sh user@pi
# It does not start on boot; ticket 06 installs a real unit.
set -euo pipefail
pi=$1
cd "$(dirname "$0")/.."

scp -q bin/arm64/jigd deploy/fetch-esptool.sh "$pi:/tmp/"
ssh "$pi" 'sudo bash -s' <<'REMOTE'
set -euo pipefail
install -d -m 755 /opt/jig
install -m 755 /tmp/jigd /opt/jig/jigd.new
install -m 755 /tmp/fetch-esptool.sh /opt/jig/fetch-esptool.sh
rm -f /tmp/jigd /tmp/fetch-esptool.sh
/opt/jig/fetch-esptool.sh /opt/jig >/dev/null
systemctl stop jigd 2>/dev/null || true
systemctl reset-failed jigd 2>/dev/null || true
mv /opt/jig/jigd.new /opt/jig/jigd
systemd-run --quiet --unit=jigd --property=Restart=on-failure --property=StateDirectory=jig \
  --property=StateDirectoryMode=0700 /opt/jig/jigd serve
for _ in $(seq 20); do
  if ss -ltnH 'sport = :8080' | grep -q .; then exit 0; fi
  sleep 0.5
done
journalctl -u jigd -n 20 --no-pager >&2
exit 1
REMOTE
echo "jigd runs on $pi"
