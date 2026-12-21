#!/usr/bin/env bash
# Copy bin/arm64/jigd to the Pi and start it with a runtime systemd unit: deploy.sh user@pi
# The unit is gone after a reboot; ticket 06 installs it for good.
set -euo pipefail
pi=$1
cd "$(dirname "$0")/.."

scp -q bin/arm64/jigd deploy/fetch-esptool.sh deploy/bench.example.yaml deploy/jigd.service "$pi:/tmp/"
ssh "$pi" 'sudo bash -s' <<'REMOTE'
set -euo pipefail
install -d -m 755 /opt/jig
install -m 755 /tmp/jigd /opt/jig/jigd.new
install -m 755 /tmp/fetch-esptool.sh /opt/jig/fetch-esptool.sh
install -d -m 755 /etc/jig
[[ -e /etc/jig/bench.yaml ]] || install -m 644 /tmp/bench.example.yaml /etc/jig/bench.yaml
install -m 644 /tmp/jigd.service /run/systemd/system/jigd.service
rm -f /tmp/jigd /tmp/fetch-esptool.sh /tmp/bench.example.yaml /tmp/jigd.service
/opt/jig/fetch-esptool.sh /opt/jig >/dev/null
systemctl stop jigd 2>/dev/null || true
mv /opt/jig/jigd.new /opt/jig/jigd
systemctl daemon-reload
systemctl start jigd
for _ in $(seq 20); do
  if ss -ltnH 'sport = :8080' | grep -q .; then exit 0; fi
  sleep 0.5
done
journalctl -u jigd -n 20 --no-pager >&2
exit 1
REMOTE
echo "jigd runs on $pi"
