#!/usr/bin/env bash
# The full run, a number of times in a row (ticket 16): the jig is dependable when every one passes with nobody at the bench. It
# stops at the first run that fails, and the count then starts again from 1 after the fix.
#
#   repeat.sh <board ID> [count, default 10]
#
# A run counts only when it leaves nothing out: a board without GPIO lines in the bench config passes fullrun.sh, but not this.
# It rests REST seconds (default 10) between runs: the Pi and the board are low-power devices.
#
# Exit codes as fullrun.sh; 64 also when a run left something out. The list of runs is in test/fullrun/out/repeat-<time>.txt, next to their records.
set -euo pipefail
board=${1:?use: repeat.sh <board ID> [count]}
count=${2:-10}
[[ $count =~ ^[1-9][0-9]*$ ]] || { echo "repeat: the count is a number from 1, not $count" >&2; exit 64; }
cd "$(dirname "$0")"
mkdir -p out
list=out/repeat-$(date -u +%Y%m%dT%H%M%S).txt
log=$(mktemp)
trap 'rm -f "$log"' EXIT

end() { # end <exit status> <text>
	echo "$2" | tee -a "$list"
	echo "repeat: the list is in test/fullrun/$list"
	exit "$1"
}

for ((n = 1; n <= count; n++)); do
	((n == 1)) || sleep "${REST:-10}"
	echo "repeat: run $n of $count"
	status=0
	./fullrun.sh "$board" 2>&1 | tee "$log" || status=${PIPESTATUS[0]}
	run=$(sed -n 's/^fullrun: run \([0-9A-Za-z-]*\)$/\1/p' "$log")
	((status == 0)) || end "$status" "$n of $count: FAIL (exit $status), run ${run:-never started}: $(grep -m1 FAIL "$log" || tail -n1 "$log")"
	left_out=$(python3 -c 'import json,sys; print(", ".join(json.load(open(sys.argv[1]))["skipped"]))' "out/$run/check.json")
	[[ -z $left_out ]] || end 64 "$n of $count: run $run passed but left out $left_out, so it does not count"
	echo "$n of $count: PASS, run $run, $(sed -n 's/^took //p' "out/$run/summary.txt")" | tee -a "$list"
done
end 0 "PASS: $count full runs in a row on $board"
