#!/usr/bin/env bash
# Compile the tests in test/pi, copy them to the Pi and run them there as root: check-pi.sh user@pi [go test flags]
set -euo pipefail
pi=$1
shift
cd "$(dirname "$0")/.."

# The tests flash the bundle for the chip that is connected.
for chip in esp8266 esp32; do
  go run ./test/pi/pack firmware/testfw "d1_mini_$chip" >"bin/testfw-$chip.tar"
done
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -tags pi -c -o bin/arm64/pi.test ./test/pi
dir=$(ssh "$pi" mktemp -d)
trap 'ssh "$pi" "sudo rm -rf $dir"' EXIT
scp -q bin/arm64/pi.test "$pi:$dir/"
scp -q bin/testfw-*.tar "$pi:$dir/"
# @Q quotes each flag for the Pi's shell, which would otherwise read the | of a filter.
# shellcheck disable=SC2029 # the folder and flags are meant to expand here
ssh "$pi" "cd $dir && sudo ./pi.test -test.v -test.timeout 20m ${*@Q}"
