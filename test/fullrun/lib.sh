# Helpers of the full run and the soak: each CLI call ends the script on a jig error (exit 2), and each wait on the board on a
# board error (exit 3). Any other failure, of the script or this machine, ends it with its own code, usually 1: never 3.
# The script that sources this sets jig (the CLI) and step (the name of the current step).
# shellcheck shell=bash
: "${jig:?the script sets jig, the CLI}"
step=${step:-start}
declare -a notes=()

# field <path>: one value of the JSON on standard input, such as observed.result.position; text as it is, the rest as JSON.
field() { python3 -c 'import json,sys
try:
    v=json.load(sys.stdin)
except ValueError:
    print("fullrun: the jig answered something that is not JSON", file=sys.stderr)
    sys.exit(2)
for k in sys.argv[1].split("."): v=v[int(k)] if isinstance(v, list) else v.get(k) if isinstance(v, dict) else None
print(v if isinstance(v, str) else json.dumps(v))' "$1"; }

say() { printf 'fullrun: %s\n' "$*"; }
# verdict <exit status>: what a run's exit status means.
verdict() {
	case $1 in
	0) echo PASS ;;
	2) echo "FAIL at $step (exit 2): a jig error" ;;
	3) echo "FAIL at $step (exit 3): the board did not do what the step expects" ;;
	*) echo "FAIL at $step (exit $1): this script or this machine failed, or the record is incomplete" ;;
	esac
}
# build_testfw <environment>: build the test firmware when its output is missing or older than its sources.
build_testfw() {
	local built=firmware/testfw/.pio/build/$1/idedata.json
	[[ ! -f $built || -n $(find firmware/testfw/src firmware/testfw/platformio.ini -newer "$built" -print -quit) ]] || return 0
	say "building the test firmware for $1"
	(cd firmware/testfw && pio run -s -e "$1" && pio run -s -e "$1" -t idedata && touch ".pio/build/$1/idedata.json") >/dev/null ||
		{ say "the test firmware does not build" >&2; exit 64; }
}
note() { notes+=("$*"); say "$*"; }

# jig_error and board_error end the run; the EXIT trap saves the record.
jig_error() {
	say "FAIL at $step: jig error: $1" >&2
	exit 2
}
board_error() {
	say "FAIL at $step: the board: $1" >&2
	exit 3
}

# op <command...>: run a CLI command, print its JSON; a failure or refusal of the jig ends the run as a jig error.
op() {
	local answer status=0
	answer=$("$jig" "$@" 2>&1) || status=$?
	if ((status != 0)); then
		jig_error "jig $1 $2 (exit $status): $(field error.code <<<"$answer" 2>/dev/null || true): $(field error.reason <<<"$answer" 2>/dev/null || echo "$answer")"
	fi
	printf '%s' "$answer"
}

# retried <command...>: as op, but a retryable jig error is tried once more after 2 s, as the skill tells agents to do. The retry
# goes into the summary, so that a flaky part stays visible. Only for operations that changed nothing when they failed.
retries=$(mktemp)
retried() {
	local answer status=0
	answer=$("$jig" "$@" 2>&1) || status=$?
	if ((status == 0)); then
		printf '%s' "$answer"
		return
	fi
	if ((status == 1)) && [[ $(field error.retryable <<<"$answer" 2>/dev/null) == true ]]; then
		echo "retried at $step: jig $1 $2: $(field error.code <<<"$answer"): $(field error.reason <<<"$answer")" >>"$retries"
		say "retrying jig $1 $2 after $(field error.code <<<"$answer")" >&2
		sleep 2
	fi
	op "$@"
}

# refused <code> <command...>: the jig must refuse the command (exit 4) with that code; anything else ends the run as a jig error.
refused() {
	local want=$1 answer status=0
	shift
	answer=$("$jig" "$@" 2>&1) || status=$?
	if ((status != 4)) || [[ $(field error.code <<<"$answer" 2>/dev/null) != "$want" ]]; then
		jig_error "jig $1 $2 should be refused with $want, but ended with exit $status: $answer"
	fi
}

# opin <json> <command...>: as op, with the input as JSON on standard input, for passwords that must not be in the process list.
opin() {
	local input=$1 answer status=0
	shift
	answer=$("$jig" "$@" --input - <<<"$input" 2>&1) || status=$?
	if ((status != 0)); then
		jig_error "jig $1 $2 (exit $status): $(field error.code <<<"$answer" 2>/dev/null || true): $(field error.reason <<<"$answer" 2>/dev/null || echo "$answer")"
	fi
	printf '%s' "$answer"
}

# get <path> <command...>: one field of a CLI command's answer. Never pipe op into field: the pipe would hide a jig error's exit code.
get() {
	local path=$1 answer
	shift
	answer=$(op "$@")
	field "$path" <<<"$answer"
}

# waitfor <position> <pattern> <timeout ms> <what>: wait for the board's serial log to match; print the answer.
waitfor() {
	local answer
	answer=$(op serial wait --from "$1" --pattern "$2" --timeout-ms "$3")
	[[ $(field observed.matched <<<"$answer") == true ]] || board_error "$4: no /$2/ within $3 ms"
	printf '%s' "$answer"
}

# ask <command> <pattern> [timeout ms]: send a line to the test firmware and wait for its answer.
ask() {
	local pos
	pos=$(get observed.position serial write --text "$1" --newline)
	waitfor "$pos" "$2" "${3:-5000}" "$1"
}

# asksecret <command> <secret> <pattern> [timeout ms]: as ask, with the last word kept out of the log and timeline.
asksecret() {
	local pos
	pos=$(get observed.position serial write --text "$1 ")
	opin "{\"secret\":\"$2\",\"newline\":true}" serial write >/dev/null
	waitfor "$pos" "$3" "${4:-5000}" "$1 <secret>"
}

position() { get observed.position board status; }
random() { head -c "$1" /dev/urandom | od -An -tx1 | tr -d ' \n'; }
