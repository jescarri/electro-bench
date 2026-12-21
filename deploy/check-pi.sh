#!/usr/bin/env bash
# Compile the tests in test/pi, copy them to the Pi and run them there as root: check-pi.sh user@pi [go test flags]
set -euo pipefail
pi=$1
shift
cd "$(dirname "$0")/.."

CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -tags pi -c -o bin/arm64/pi.test ./test/pi
dir=$(ssh "$pi" mktemp -d)
trap 'ssh "$pi" "sudo rm -rf $dir"' EXIT
scp -qr bin/arm64/pi.test "$pi:$dir/"
[[ -d test/pi/testdata ]] && scp -qr test/pi/testdata "$pi:$dir/"
# shellcheck disable=SC2029 # the folder and flags are meant to expand here
ssh "$pi" "cd $dir && sudo ./pi.test -test.v -test.timeout 20m $*"
