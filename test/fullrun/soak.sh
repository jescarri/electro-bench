#!/usr/bin/env bash
# The serial line under load (N3, ticket 14): the test firmware streams numbered lines with a CRC-32 at 921,600 baud, at a share of
# what the line carries, while one radio feature is active: on the jig's access point publishing over MQTT (wifi), or notifying the
# jig over Bluetooth LE (ble). The two cannot run at once on the Pi 4 (R35), so each is a run of its own. Afterwards n3check.py reads
# the run's record and counts every missing or damaged line.
#
#   soak.sh <board ID> [seconds, default 600] [percent of what the line carries, default 25] [wifi or ble, default wifi]
#
# It pauses PAUSE seconds (default 3) between steps: the Pi and the board are low-power devices.
#
# Exit codes as fullrun.sh; 3 also when a line is missing or damaged. The record, the check and summary.txt are in
# test/fullrun/out/<run>/.
set -euo pipefail
shopt -s inherit_errexit
board=${1:?use: soak.sh <board ID> [seconds] [percent] [wifi|ble]}
seconds=${2:-600}
pace=${3:-25}
radio=${4:-wifi}
[[ $radio == wifi || $radio == ble ]] || { echo "soak: the radio is wifi or ble, not $radio" >&2; exit 64; }
cd "$(dirname "$0")/../.."
root=$PWD
jig=$root/bin/jig
[[ -x $jig ]] || { echo "soak: no bin/jig; run make build" >&2; exit 64; }
step=start run=""
# shellcheck source=test/fullrun/lib.sh
. test/fullrun/lib.sh

begin() {
	[[ $step == start ]] || sleep "${PAUSE:-3}"
	step=$1
	say "step $step"
}

finish() {
	local status=$?
	[[ -n $run ]] || exit "$status"
	# Back to the board's own speed, so that the next user can read it; the firmware is flashed again by whoever comes next.
	"$jig" serial baud --baud 0 >/dev/null 2>&1 || true
	"$jig" hold release >/dev/null 2>&1 || true
	local out=$root/test/fullrun/out/$run
	mkdir -p "$out"
	if "$jig" run record "$run" -o "$out/record.tar.gz" >/dev/null 2>&1; then
		if python3 test/fullrun/n3check.py "$out/record.tar.gz" >"$out/n3.json"; then
			say "N3: no line lost or damaged"
		else
			say "N3: lines lost or damaged, or no stream" >&2
			if ((status == 0)); then status=3 step="n3-check (see n3.json)"; fi
		fi
		cat "$out/n3.json"
	else
		say "the record of run $run could not be downloaded; it is kept on the Pi" >&2
		((status != 0)) || status=2
	fi
	{
		echo "soak run $run on $board, $seconds s at 921600 baud, paced at $pace%, with $radio: $(verdict "$status")"
		for n in "${notes[@]}"; do echo "$n"; done
		cat "$retries"
		rm -f "$retries"
	} >"$out/summary.txt"
	say "record and summary in $out"
	exit "$status"
}

run=$(get observed.run hold take --label "soak $board $radio")
trap finish EXIT
say "run $run"
status=$(op board status)
[[ $(field observed.board <<<"$status") == "$board" ]] || jig_error "the connected board is $(field observed.board <<<"$status"), not $board"
chip=$(field observed.chip <<<"$status")
own=$(field observed.baud <<<"$status") # the board's own speed: 74880 on an ESP8266

begin flash
bundle=$(get observed.bundle bundle upload firmware/testfw --env "d1_mini_$chip")
job=$(op board flash --bundle "$bundle" --wait)
[[ $(field observed.state <<<"$job") == succeeded ]] || jig_error "the flash ended $(field observed.state <<<"$job")"
waitfor "$(field observed.result.position <<<"$job")" 'testfw ready' 15000 "boot after the flash" >/dev/null

if [[ $radio == ble ]]; then
	[[ $chip != esp8266 ]] || { say "soak: $chip has no Bluetooth" >&2; exit 64; }
	begin bluetooth
	serving=$(ask 'ble-serve a' 'ble serving a as ([0-9a-f:]{17})' 10000)
	retried ble connect --address "$(field observed.groups.0 <<<"$serving")" --timeout-ms 20000 >/dev/null
	op ble subscribe --characteristic e1ec7b00-0000-4000-8000-000000000004 >/dev/null
else
	begin wifi-and-mqtt
	ssid=soak-$(random 3) password=$(random 8) board_pass=$(random 8) agent_pass=$(random 8)
	opin "{\"ssid\":\"$ssid\",\"password\":\"$password\"}" wifi ap-start >/dev/null
	joined=$(asksecret "wifi-join $ssid" "$password" 'wifi (joined (\S+) gateway (\S+)|join failed.*)' 30000)
	[[ $(field observed.groups.1 <<<"$joined") != null ]] || board_error "it did not join: $(field observed.match <<<"$joined")"
	opin "{\"board_user\":\"board\",\"board_password\":\"$board_pass\",\"agent_user\":\"agent\",\"agent_password\":\"$agent_pass\"}" mqtt start >/dev/null
	asksecret "mqtt-start $(field observed.groups.2 <<<"$joined") 1883 board" "$board_pass" 'mqtt connected' 15000 >/dev/null
fi

begin baud
ask 'baud 921600' 'baud 921600' >/dev/null
op serial baud --baud 921600 >/dev/null
ask 'echo at 921600' '(?m)^at 921600' >/dev/null

begin stream
pos=$(get observed.position serial write --text "stream $seconds $pace" --newline)
deadline=$(($(date +%s) + seconds + 60))
while :; do
	# Several shorter waits, so that the hold sees an operation now and then.
	answer=$(op serial wait --from "$pos" --pattern 'stream done (\d+)' --timeout-ms 240000)
	[[ $(field observed.matched <<<"$answer") == true ]] && break
	(($(date +%s) < deadline)) || board_error "no 'stream done' within $((seconds + 60)) s"
done
note "stream: the board says it sent $(field observed.groups.0 <<<"$answer") lines"

begin baud-back
ask "baud $own" "baud $own" >/dev/null
op serial baud --baud 0 >/dev/null
ask 'echo back' '(?m)^back' >/dev/null
