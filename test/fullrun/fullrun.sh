#!/usr/bin/env bash
# The full run (ticket 14): every action of the jig, on one board, from this machine, through the CLI only, with
# nobody at the bench. It stops at the first failure and keeps the run's record either way. Nothing is retried: a jig error ends
# the run. At the end recordcheck.py reads the record, and a run whose record does not show every action has not passed.
#
#   fullrun.sh <board ID>
#
# Needs bin/jig logged in (jig login) or JIG_URL and JIG_TOKEN, and the build tools for what it builds when the output is missing:
# PlatformIO (the test firmware), ESP-IDF in $IDF_PATH or ~/esp/esp-idf and arduino-cli (the two samples, on an ESP32).
# The web proxy is used with curl, as a browser would.
#
# It pauses PAUSE seconds (default 3) between steps: the Pi and the board are low-power devices. WiFi and Bluetooth LE run one after the other, never at once (R35).
#
# Exit codes: 0 every step passed; 2 the jig failed or refused (a jig error, never the board's fault); 3 the board did not do what
# the step expects; 64 wrong use; any other, such as 1, this script or this machine failed, or the record lacks an action (check.json says which). The record,
# check.json and summary.txt are in test/fullrun/out/<run>/.
set -euo pipefail
shopt -s inherit_errexit # a failure inside $(...) ends that subshell, and the assignment then ends the run
board=${1:?use: fullrun.sh <board ID>}
cd "$(dirname "$0")/../.."
root=$PWD
jig=$root/bin/jig
[[ -x $jig ]] || { echo "fullrun: no bin/jig; run make build" >&2; exit 64; }

step=start run="" out="" testfw=false
declare -a done_steps=()
without="" # what this board or its wiring does not have, for recordcheck.py
started=$(date +%s)

# shellcheck source=test/fullrun/lib.sh
. test/fullrun/lib.sh

# begin <name>: a new step. While the test firmware runs, the step's name goes into the serial log and the timeline too.
begin() {
	[[ $step == start ]] || { done_steps+=("$step"); sleep "${PAUSE:-3}"; }
	step=$1
	say "step $step"
	if $testfw; then ask "echo fullrun step $step" "fullrun step $step" >/dev/null; fi
}


finish() {
	local status=$?
	rm -f "$retries"
	[[ -n $run ]] || exit "$status"
	"$jig" hold release >/dev/null 2>&1 || true
	out=$root/test/fullrun/out/$run
	mkdir -p "$out"
	((status != 0)) || done_steps+=("$step")
	if ! "$jig" run record "$run" -o "$out/record.tar.gz" >/dev/null 2>&1; then
		say "the record of run $run could not be downloaded; it is kept on the Pi" >&2
		if ((status == 0)); then status=2 step=record; fi
	elif ! python3 test/fullrun/recordcheck.py "$out/record.tar.gz" --without "$without" >"$out/check.json" && ((status == 0)); then
		status=1 step="record-check (see check.json)"
		cat "$out/check.json" >&2
	fi
	{
		echo "run $run on $board: $(verdict "$status")"
		echo "took $(($(date +%s) - started)) s"
		echo "steps passed: ${done_steps[*]}"
		for n in "${notes[@]}"; do echo "$n"; done
	} >"$out/summary.txt"
	((status != 0)) || say "PASS: every step on $board, and the record shows every action"
	say "record and summary in $out"
	exit "$status"
}

# --- Take the jig and find the board ---------------------------------------------------------------------------------------
run=$(get observed.run hold take --label "fullrun $board")
trap finish EXIT
say "run $run"
status=$(op board status)
[[ $(field observed.board <<<"$status") == "$board" ]] || jig_error "the connected board is $(field observed.board <<<"$status"), not $board"
chip=$(field observed.chip <<<"$status")
case $chip in esp8266 | esp32s2 | esp32p4) bluetooth=false ;; *) bluetooth=true ;; esac

# --- Upload and flash the test firmware, and read its boot ---------------------------------------------------------------
begin upload
env=d1_mini_$chip
if [[ ! -f firmware/testfw/.pio/build/$env/idedata.json ]]; then
	say "building the test firmware for $env"
	(cd firmware/testfw && pio run -s -e "$env" && pio run -s -e "$env" -t idedata) >/dev/null || { say "the test firmware does not build" >&2; exit 64; }
fi
bundle=$(get observed.bundle bundle upload firmware/testfw --env "$env")

begin flash
job=$(op board flash --bundle "$bundle" --wait)
[[ $(field observed.state <<<"$job") == succeeded ]] || jig_error "the flash ended $(field observed.state <<<"$job"): $(field observed.error.reason <<<"$job")"
note "flash: test firmware, $(field observed.result.bytes <<<"$job") bytes in $(field observed.result.seconds <<<"$job") s"
waitfor "$(field observed.result.position <<<"$job")" 'testfw ready' 15000 "boot after the flash" >/dev/null
testfw=true
# The steps before the test firmware ran are named in the record too.
ask "echo fullrun steps upload and flash passed" "fullrun steps upload and flash passed" >/dev/null

begin reset-and-boot-log
pos=$(get observed.position board reset)
waitfor "$pos" 'testfw ready' 15000 "boot after the reset" >/dev/null
boot=$(get observed.text serial read --from "$pos" | tr -d '\0')
grep -Eq 'rst:|rst cause:' <<<"$boot" || board_error "the boot log has no reset reason of the boot ROM"

# --- GPIO: a button, a sensor and an output of the board ---------------------------------------------------------------------
gpio=$(op gpio status)
if grep -q '"line":"button"' <<<"$gpio" && grep -q '"line":"sensor"' <<<"$gpio" && grep -q '"line":"status"' <<<"$gpio"; then
	begin gpio
	ask 'gpio-pull 25 up' 'gpio pull 25 up' >/dev/null
	ask 'gpio-watch on' 'gpio watch on' >/dev/null
	pos=$(position)
	press=$(op gpio press --line button --ms 100)
	seen=$(waitfor "$pos" 'gpio edge 25 to 1 after (\d+) us' 5000 "the end of the button press")
	us=$(field observed.groups.0 <<<"$seen")
	((us > 90000 && us < 110000)) || board_error "it saw the button pressed for $us us, not 100 ms"
	note "gpio: a press of 100 ms took $(field observed.actual_ms <<<"$press") ms, and $us us on the board"
	pos=$(position)
	op gpio sequence --steps '[{"line":"sensor","state":"active","ms":50},{"line":"sensor","state":"inactive","ms":50},{"line":"sensor","state":"active","ms":0}]' >/dev/null
	waitfor "$pos" '(?s)26 to 1 .*26 to 0 .*26 to 1 ' 5000 "the sensor's sequence" >/dev/null
	op gpio set --line sensor --state inactive >/dev/null
	ask gpio-read 'gpio 25=1 26=0' >/dev/null
	ask 'gpio-watch off' 'gpio watch off' >/dev/null
	refused line_is_input gpio set --line status --state active
	ask 'gpio-drive low' 'gpio drive low' >/dev/null
	next=$(get observed.next gpio read --line status)
	ask 'gpio-drive high' 'gpio drive high' >/dev/null
	edge=$(op gpio wait --line status --edge active --from "$next" --timeout-ms 5000)
	[[ $(field observed.seen <<<"$edge") == true ]] || board_error "the jig saw no edge on status"
	ask 'gpio-pull 27 none' 'gpio pull 27 none' >/dev/null
else
	without+=,gpio
	note "gpio: skipped, the bench config has no button, sensor and status lines for $board"
fi

# --- The jig's access point, with and without internet --------------------------------------------------------------
begin access-point
ssid=fullrun-$(random 3) password=$(random 8)
opin "{\"ssid\":\"$ssid\",\"password\":\"$password\",\"internet\":false}" wifi ap-start >/dev/null
joined=$(asksecret "wifi-join $ssid" "$password" 'wifi (joined (\S+) gateway (\S+)|join failed.*)' 30000)
[[ $(field observed.groups.1 <<<"$joined") != null ]] || board_error "it did not join: $(field observed.match <<<"$joined")"
gateway=$(field observed.groups.2 <<<"$joined")
# dns and reach print what the board found: a resolved address or failed, connected or failed.
dns() { local a; a=$(ask 'dns example.com' 'dns example.com (\S+)' 15000); field observed.groups.0 <<<"$a"; }
# A refused connection ends at once, so it reached the host too; only a dropped one takes the firmware's 1.5 s.
reach() {
	local a
	a=$(ask 'tcp-try 1.1.1.1 80' 'tcp-try 1.1.1.1 80 (connected|failed) after (\d+) ms' 10000)
	if [[ $(field observed.groups.0 <<<"$a") == connected ]] || (($(field observed.groups.1 <<<"$a") < 1000)); then echo reached; else echo blocked; fi
}
if $bluetooth; then
	# WiFi and Bluetooth LE share the Pi 4's radio, so the jig refuses Bluetooth LE while its access point runs (R35).
	refused radio_in_use ble scan --timeout-ms 500
fi
found=$(dns)
[[ $found == failed ]] || board_error "example.com resolves without internet: $found"
found=$(reach)
[[ $found == blocked ]] || board_error "the board reaches 1.1.1.1 without internet"

begin internet
op wifi internet --on >/dev/null
found=$(dns)
[[ $found != failed ]] || board_error "example.com does not resolve with internet"
found=$(reach)
[[ $found == reached ]] || board_error "the board does not reach 1.1.1.1 with internet"
op wifi internet --on=false >/dev/null
found=$(reach)
[[ $found == blocked ]] || board_error "the board still reaches 1.1.1.1 after internet was switched off"

# --- MQTT, with a broker restart ---------------------------------------------------------------------------------------
begin mqtt
board_pass=$(random 8) agent_pass=$(random 8)
broker="{\"board_user\":\"board\",\"board_password\":\"$board_pass\",\"agent_user\":\"agent\",\"agent_password\":\"$agent_pass\"}"
opin "$broker" mqtt start >/dev/null
asksecret "mqtt-start $gateway 1883 board" "$board_pass" 'mqtt connected' 15000 >/dev/null
mqtt_exchange() {
	local got sub
	got=$(mktemp)
	"$jig" mqtt subscribe --topic testfw/state --count 1 --timeout-ms 10000 >"$got" 2>&1 &
	sub=$!
	sleep 1
	ask "mqtt-pub testfw/state $1" 'mqtt published' >/dev/null
	wait "$sub" || { cat "$got" >&2; jig_error "jig mqtt subscribe failed"; }
	grep -q "\"payload\":\"$1\"" "$got" || { rm -f "$got"; board_error "the agent did not get the board's message $1"; }
	rm -f "$got"
	local pos
	pos=$(position)
	op mqtt publish --topic testfw/cmd --payload "$1-cmd" >/dev/null
	waitfor "$pos" "mqtt message testfw/cmd text $1-cmd" 5000 "the agent's message" >/dev/null
}
mqtt_exchange before

begin mqtt-broker-restart
pos=$(position)
op mqtt stop >/dev/null
waitfor "$pos" 'mqtt disconnected' 15000 "noticing the broker stopped" >/dev/null
pos=$(position)
opin "$broker" mqtt start >/dev/null
waitfor "$pos" 'mqtt connected' 20000 "reconnecting to the broker" >/dev/null
mqtt_exchange after
ask mqtt-stop 'mqtt stopped' >/dev/null
op mqtt stop >/dev/null
ask wifi-off 'wifi off' >/dev/null
op wifi off >/dev/null

# --- Client mode: the jig joins the board's network, uses its pages and the web proxy ----------------------------------------
begin client-mode
ssid=fullrun-board-$(random 3) password=$(random 8)
ap=$(asksecret "ap-start $ssid" "$password" 'ap (started (\S+)|failed)' 10000)
address=$(field observed.groups.1 <<<"$ap")
[[ $address != null ]] || board_error "its access point did not start"
opin "{\"ssid\":\"$ssid\",\"password\":\"$password\"}" wifi join >/dev/null

begin http
page=$(op wifi http --url "http://$address/")
if [[ $(field observed.status <<<"$page") != 200 ]] || ! grep -q testfw <<<"$(field observed.body <<<"$page")"; then
	board_error "GET / answered $(field observed.status <<<"$page"): $(field observed.reason <<<"$page")"
fi
value=fullrun$(random 2)
pos=$(position)
saved=$(op wifi http --url "http://$address/setting" --method POST --headers '{"Content-Type":"application/x-www-form-urlencoded"}' --body "value=$value" --no-redirect)
[[ $(field observed.status <<<"$saved") == 303 ]] || board_error "POST /setting answered $(field observed.status <<<"$saved")"
waitfor "$pos" "web setting $value" 5000 "the saved setting" >/dev/null

begin web-proxy
# The proxy's password is the token, so it comes from JIG_TOKEN or the CLI's own saved login.
login() { python3 -c 'import json,os,sys; print(json.load(open(os.path.expanduser("~/.config/jig/config.json")))[sys.argv[1]])' "$1"; }
url=${JIG_URL:-$(login url)} || { say "no JIG_URL and no saved login for the web proxy" >&2; exit 64; }
token=${JIG_TOKEN:-$(login token)} || { say "no JIG_TOKEN and no saved login for the web proxy" >&2; exit 64; }
host=$(python3 -c 'import sys, urllib.parse; print(urllib.parse.urlsplit(sys.argv[1]).hostname)' "$url")
# The token goes to curl on standard input, never on its command line, where other users could read it.
through=$(curl -sS --max-time 15 --proxy "http://$host:8081" -K - "http://$address/api/setting" <<<"proxy-user = \"$run:$token\"") ||
	jig_error "the web proxy did not answer"
grep -q "\"value\":\"$value\"" <<<"$through" || board_error "through the proxy, /api/setting answered $through"
op wifi off >/dev/null
sleep 2 # the board handles the jig leaving before its access point stops
ask ap-stop 'ap stopped' >/dev/null

# --- Bluetooth LE, both roles --------------------------------------------------------------------------------------------
if $bluetooth; then
	begin ble-jig-as-device
	op ble device-start --profile '{"name":"jig-fullrun","services":[{"uuid":"180d","characteristics":[
		{"uuid":"2a37","flags":["read","notify"],"value_hex":"0048"},
		{"uuid":"2a39","flags":["read","write","write-without-response"]}]}]}' >/dev/null
	# And the other way round: no WiFi while the jig is a Bluetooth LE device (R35).
	refused radio_in_use wifi scan
	ask 'ble-connect jig-fullrun 15000' 'ble connected' 20000 >/dev/null
	ask 'ble-read 180d 2a37' 'ble read 2a37 hex 0048' >/dev/null
	ask 'ble-write 180d 2a39 0102' 'ble wrote 2a39' >/dev/null
	ask 'ble-sub 180d 2a37' 'ble subscribed 2a37' >/dev/null
	pos=$(position)
	op ble device-notify --characteristic 2a37 --value-hex 0070 >/dev/null
	waitfor "$pos" 'ble notify 2a37 hex 0070' 5000 "the jig's notification" >/dev/null
	ask ble-disconnect 'ble disconnected' >/dev/null
	op ble device-stop >/dev/null

	begin ble-jig-as-client
	# A fresh boot: the board was a client of the jig until now.
	pos=$(get observed.position board reset)
	waitfor "$pos" 'testfw ready' 15000 "boot before serving" >/dev/null
	serving=$(ask 'ble-serve a' 'ble serving a as ([0-9a-f:]{17})' 10000)
	addr=$(field observed.groups.0 <<<"$serving")
	op ble connect --address "$addr" --timeout-ms 20000 >/dev/null
	chr() { echo "e1ec7b00-0000-4000-8000-0000000000$1"; }
	counter=$(get observed.value_hex ble read --characteristic "$(chr 02)")
	[[ $counter == "$(printf 'counter 1' | od -An -tx1 | tr -d ' \n')" ]] || board_error "the counter reads $counter, not 'counter 1'"
	pos=$(position)
	op ble write --characteristic "$(chr 03)" --value-hex 0102 >/dev/null
	waitfor "$pos" 'ble server write hex 0102' 5000 "the jig's write" >/dev/null
	op ble subscribe --characteristic "$(chr 04)" >/dev/null
	ask 'ble-notify 0a0b' 'ble server notified [1-9]' >/dev/null
	got=$(op ble wait --characteristic "$(chr 04)" --timeout-ms 5000)
	[[ $(field observed.received <<<"$got") == true && $(field observed.notification.value_hex <<<"$got") == 0a0b ]] ||
		board_error "no notification 0a0b: $got"
	op ble disconnect >/dev/null
else
	without+=,ble
	note "ble: skipped, $chip has no Bluetooth"
fi

# --- Sample projects of ESP-IDF and Arduino --------------------------------------------------------------------------
sample() { # sample <name> <folder> <build dir> <boot pattern>
	begin "sample-$1"
	local b j
	b=$(get observed.bundle bundle upload "$2" --build-dir "$3")
	j=$(op board flash --bundle "$b" --wait)
	[[ $(field observed.state <<<"$j") == succeeded ]] || jig_error "the flash ended $(field observed.state <<<"$j"): $(field observed.error.reason <<<"$j")"
	testfw=false
	waitfor "$(field observed.result.position <<<"$j")" "$4" 15000 "boot of the $1 sample" >/dev/null
	note "flash: $1 sample, $(field observed.result.bytes <<<"$j") bytes in $(field observed.result.seconds <<<"$j") s"
}
if [[ $chip == esp32 ]]; then
	samples=test/fullrun/samples
	if [[ ! -f $samples/idf_sample/build/flasher_args.json ]]; then
		say "building the ESP-IDF sample"
		(
			cd $samples/idf_sample
			export IDF_PATH=${IDF_PATH:-$HOME/esp/esp-idf}
			# shellcheck disable=SC1091
			. "$IDF_PATH/export.sh" >/dev/null 2>&1
			idf.py set-target esp32 >/dev/null && idf.py build >/dev/null
		) || { say "the ESP-IDF sample does not build: see docs/upload-guide.md" >&2; exit 64; }
	fi
	if [[ ! -f $samples/arduino_sample/build/esp32.esp32.d1_mini32/flash_args ]]; then
		say "building the Arduino sample"
		arduino-cli compile --fqbn esp32:esp32:d1_mini32 --export-binaries $samples/arduino_sample >/dev/null ||
			{ say "the Arduino sample does not build" >&2; exit 64; }
	fi
	sample esp-idf $samples/idf_sample $samples/idf_sample/build 'fullrun idf sample up'
	sample arduino $samples/arduino_sample $samples/arduino_sample/build/esp32.esp32.d1_mini32 'fullrun arduino sample up'
else
	without+=,samples
	note "samples: skipped, only built for the esp32 so far"
fi
