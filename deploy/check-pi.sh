#!/usr/bin/env bash
# Compile the tests in test/pi, copy them to the Pi and run them there as root: check-pi.sh user@pi [go test flags]
set -euo pipefail
pi=$1
shift
cd "$(dirname "$0")/.."

fw=firmware/testfw/.pio/build/d1_mini_esp8266/firmware.bin
[[ -e $fw ]] || { echo "build the test firmware first: cd firmware/testfw && pio run -e d1_mini_esp8266" >&2; exit 1; }
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -tags pi -c -o bin/arm64/pi.test ./test/pi
dir=$(ssh "$pi" mktemp -d)
trap 'ssh "$pi" "sudo rm -rf $dir"' EXIT
scp -q bin/arm64/pi.test "$pi:$dir/"
scp -q "$fw" "$pi:$dir/testfw.bin"
# shellcheck disable=SC2029 # the folder and flags are meant to expand here
ssh "$pi" "cd $dir && sudo ./pi.test -test.v -test.timeout 20m $*"
