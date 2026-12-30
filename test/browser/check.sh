#!/usr/bin/env bash
# Ticket 09 on the real bench: headless Chromium on this machine opens the board's pages through the jig's web proxy.
#   check.sh <pi address>
# Needs JIG_TOKEN or bin/jig logged in (jig login), and the test firmware built (cd firmware/testfw && pio run && pio run -t idedata).
# It flashes the test firmware, starts its access point, has the jig join it, runs proxy.mjs, and checks the timeline.
set -euo pipefail
pi=${1:?use: check.sh <pi address>}
cd "$(dirname "$0")/../.."
jig=bin/jig
field() { python3 -c 'import json,sys; v=json.load(sys.stdin)
for k in sys.argv[1].split("."): v=v[int(k)] if isinstance(v, list) else v[k]
print(v)' "$1"; }

[[ -d test/browser/node_modules/playwright ]] || (cd test/browser && npm ci --no-fund --no-audit >/dev/null && npx playwright install chromium >/dev/null)
run=$($jig hold take --label browser-check | field observed.run)
trap '$jig hold release >/dev/null || true' EXIT
chip=$($jig board status | field observed.chip)
bundle=$($jig bundle upload firmware/testfw --env "d1_mini_$chip" | field observed.bundle)
job=$($jig board flash --bundle "$bundle" | field observed.job)
[[ $($jig job wait --job "$job" | field observed.state) == succeeded ]] || { echo "check: the flash failed" >&2; exit 1; }
$jig serial wait --pattern 'testfw ready' --timeout-ms 10000 >/dev/null

ssid=jig-browser-$RANDOM
password=$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n')
pos=$($jig serial write --text "ap-start $ssid " | field observed.position)
# On standard input: flags are in the process list.
printf '{"secret":"%s"}' "$password" | $jig serial write --newline --input - >/dev/null
board=$($jig serial wait --pattern 'ap started (\S+)' --from "$pos" | field observed.groups.0)
printf '{"password":"%s"}' "$password" | $jig wifi join --ssid "$ssid" --input - >/dev/null
echo "check: the jig joined $ssid; the board's pages are at http://$board"

# Its own assignment, so that a missing login stops the check.
token=${JIG_TOKEN:-$(python3 -c 'import json,os; print(json.load(open(os.path.expanduser("~/.config/jig/config.json")))["token"])')}
JIG_PROXY="http://$pi:8081" JIG_RUN="$run" JIG_TOKEN="$token" \
  BOARD="http://$board" node test/browser/proxy.mjs

events=$($jig run timeline --limit 1000)
for want in '"type":"proxy_request"' '"type":"proxy_tunnel"' 'ws message hello'; do
  grep -q "$want" <<<"$events" || { echo "check: the timeline has no $want" >&2; exit 1; }
done
echo "check: the timeline has the proxy's requests and tunnels"
