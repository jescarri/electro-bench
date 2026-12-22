#!/usr/bin/env bash
# Simulates the auto-reset add-on (circuit.cir) and checks it against the limits in
# sdlc/work/0002-auto-reset-adapter/spec.md. Prints one line per check with its worst value; exits 1 if any fails.
#
#   run.sh                       the circuit as designed
#   run.sh --without diode|cap   leaves out the 1N4148 (a wire instead) or the 100 nF: this has to fail. Repeat it for both
#   run.sh --set rdis=100k       tries another part value: rdis, cdel, rchg
#   run.sh --circuit             prints the circuit with its part values and simulates nothing: ../check.sh compares the schematic with it
set -euo pipefail
cd "$(dirname "$0")"

rdis=150k cdel=100n rchg=1k without="" circuit=""
rser=1k # in series with TXD, and with RXD
while [ $# -gt 0 ]; do
	case "$1" in
	--without) case "${2:-}" in diode | cap) without="$without $2" ;; *) echo "--without diode or cap" >&2; exit 2 ;; esac ;;
	--set)
		case "${2:-}" in
		rdis=?*) rdis=${2#*=} ;;
		cdel=?*) cdel=${2#*=} ;;
		rchg=?*) rchg=${2#*=} ;;
		*) echo "--set rdis=, cdel= or rchg=" >&2; exit 2 ;;
		esac
		;;
	--circuit) circuit=1; shift; continue ;;
	*) echo "unknown option $1" >&2; exit 2 ;;
	esac
	shift 2
done
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# deck <file> <bss138> <C tolerance> <R tolerance> <adapter ohms> <board> <C5 tolerance>: the circuit for one corner, without sources.
# board: before:<V_BAT>:<U3 current> or after:<V_BAT> (the U3 rework).
deck() {
	local when vbat iu3 diode cap u3
	IFS=: read -r when vbat iu3 <<<"$6"
	diode="D1 a gen d1n4148" cap="Cdel gen 0 {cdel*ctol}"
	[[ $without != *diode* ]] || diode="Rwire a gen 1m"
	[[ $without != *cap* ]] || cap="* no capacitor"
	if [ "$when" = before ]; then
		u3="Bu3 vbat en I = iu3*tanh((V(vbat)-V(en))/0.5)"
	else
		u3=$'Ru3 vbat u3 100\nD5819 en u3 d1n5819'
	fi
	{
		echo "auto-reset add-on"
		echo ".include \"$PWD/models.lib\""
		echo ".param rdis=$rdis cdel=$cdel rchg=$rchg ctol=$3 rtol=$4 radp=$5 vbat=$vbat iu3=${iu3:-0} c5tol=$7"
		awk -v d="$diode" -v c="$cap" -v u="$u3" -v n="bss138_$2" '
			/DELAY_DIODE/ { print d; next } /DELAY_CAP/ { print c; next } /BOARD_U3/ { print u; next }
			{ sub(/BSS138$/, n); print }' circuit.cir
	} >"$1"
}

if [ -n "$circuit" ]; then
	deck "$work/circuit" hi 1 1 100 after:3.5 1
	echo ".param rser=$rser" >>"$work/circuit"
	cat "$work/circuit"
	exit
fi
command -v ngspice >/dev/null || { echo "ngspice is not installed: apt install ngspice" >&2; exit 2; }

# lines <sequence>: "<ms> <DTR> <RTS>" at each change, 1 = asserted. The release of RTS that starts the chip comes with "go".
# The jig: internal/drivers/board/board.go, resetTo. esptool: reset.py, ClassicReset and UnixTightReset.
lines() {
	case "$1" in
	jig-firmware) echo "5 0 1; 105 0 0 go" ;;
	jig-bootloader-0ms) echo "5 0 1; 105 1 1; 105.002 1 0 go; 155 0 0" ;;
	jig-bootloader-1ms) echo "5 0 1; 105 1 1; 106 1 0 go; 156 0 0" ;;
	esptool-classic-0ms) echo "5 0 1; 105 1 1; 105.002 1 0 go; 155.002 0 0" ;;
	esptool-classic-1ms) echo "5 0 1; 105 1 1; 106 1 0 go; 157 0 0" ;;
	esptool-tight) echo "4 1 1; 5 0 1; 105 1 0 go; 155 0 0" ;;
	esac
}

# pwl <dtr|rts> <sequence>: the pin's level as an ngspice PWL source. Each edge takes 1 us.
pwl() {
	lines "$2" | tr ';' '\n' | awk -v col="$1" '
		BEGIN { v = 3.3; printf "PWL(0 3.3" }
		{ n = ($(col == "dtr" ? 2 : 3)) ? 0 : 3.3
		  if (n != v) printf " %sm %s %sm %s", $1, v, $1 + 0.001, n; v = n }
		END { print ")" }'
}

# Reset sequences in every corner.
export work
i=0
for seq in jig-firmware jig-bootloader-0ms jig-bootloader-1ms esptool-classic-0ms esptool-classic-1ms esptool-tight; do
	go=$(lines "$seq" | tr ';' '\n' | awk '/go/ { print $1 }')
	for fet in lo hi; do for tol in 0.95:0.99 1.05:1.01; do for radp in 100 1100; do for c5 in 0.8 1.2; do
		for board in before:3.5:15m before:3.5:30m before:4.2:15m before:4.2:30m after:3.5 after:4.2; do
			i=$((i + 1))
			f=$work/r$i
			deck "$f.cir" "$fet" "${tol%:*}" "${tol#*:}" "$radp" "$board" "$c5"
			{
				echo "Vd vdtr 0 $(pwl dtr "$seq")"
				echo "Vr vrts 0 $(pwl rts "$seq")"
				printf '.tran 20u 200m 0 50u\n.control\nrun\nset wr_singlescale\nwrdata %s.dat v(en) v(io0)\n.endc\n.end\n' "$f"
			} >>"$f.cir"
			echo "$seq $go threshold=$fet,C=${tol%:*},adapter=${radp}ohm,C5=$c5,$board" >"$f.name"
		done
	done; done; done; done
done

# Static states of the two lines (1 = asserted), and the current of each adapter pin.
for state in "0 0" "0 1" "1 0" "1 1"; do
	read -r d r <<<"$state"
	for fet in lo hi; do for radp in 100 1100; do for board in before:3.5:15m before:4.2:30m after:4.2; do
		i=$((i + 1))
		f=$work/s$i
		deck "$f.cir" "$fet" 1 1 "$radp" "$board" 1
		{
			echo "Vd vdtr 0 $([ "$d" = 1 ] && echo 0 || echo 3.3)"
			echo "Vr vrts 0 $([ "$r" = 1 ] && echo 0 || echo 3.3)"
			printf '.control\nop\nwrdata %s.dat v(en) v(io0) i(vd) i(vr)\n.endc\n.end\n' "$f"
		} >>"$f.cir"
		echo "$d $r DTR=$d,RTS=$r,threshold=$fet,adapter=${radp}ohm,$board" >"$f.name"
	done; done; done
done

# A serial line with one side off: 3.3 V, the 1 kOhm, and the other side's input diode into a rail at 0 V. The same for either direction.
for radp in 0 100; do
	f=$work/l$radp
	cat >"$f.cir" <<-DECK
		serial line, one side off
		.include "$PWD/models.lib"
		Vtx tx 0 3.3
		Rout tx a {$radp + 1m}
		Rser a b $rser
		Desd b off desd
		Voff off 0 0
		.control
		op
		wrdata $f.dat i(voff)
		.endc
		.end
	DECK
	echo "driver=${radp}ohm" >"$f.name"
done

# shellcheck disable=SC2016
find "$work" -name '*.cir' -print0 | xargs -0 -P "$(nproc)" -I{} sh -c '
	ngspice -b "$1" >"$1.log" 2>&1 && [ -s "${1%.cir}.dat" ] || { echo "ngspice failed:" >&2; head -40 "$1.log" >&2; exit 255; }' _ {}

for f in "$work"/*.name; do
	awk -v kind="$(basename "$f" | cut -c1)" -f measure.awk "$f" "${f%.name}.dat"
done | awk -f report.awk
