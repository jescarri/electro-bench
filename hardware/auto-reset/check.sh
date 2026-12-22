#!/usr/bin/env bash
# Checks the schematic: KiCad's electrical rules, and that it is the circuit that sim/run.sh simulates.
# Prints each problem; exits 1 if there is any, 2 if a program is missing.
#
#   check.sh                      auto-reset.kicad_sch
#   check.sh other.kicad_sch      another file, in any folder, such as a copy with a mistake in it: this has to fail
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
sch=${1:-$here/auto-reset.kicad_sch}

for p in kicad-cli python3; do
	command -v "$p" >/dev/null || { echo "$p is not installed" >&2; exit 2; }
done
[ -f "$sch" ] || { echo "no schematic: $sch" >&2; exit 1; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
failed=0

# On a copy next to the project's own files, so that a schematic from another folder finds the connector symbols too.
cp "$sch" "$work/auto-reset.kicad_sch"
cp "$here/auto-reset.kicad_pro" "$here/auto-reset.kicad_sym" "$here/sym-lib-table" "$work/"
sch=$work/auto-reset.kicad_sch

# Warnings count too: there are none, so a new one is worth a look.
if kicad-cli sch erc --severity-all --exit-code-violations --output "$work/erc.rpt" "$sch" >"$work/erc.log" 2>&1; then
	echo "electrical rules: ok"
else
	cat "$work/erc.log"
	[ ! -f "$work/erc.rpt" ] || cat "$work/erc.rpt"
	echo "electrical rules: FAILED"
	failed=1
fi

kicad-cli sch export netlist --format kicadxml --output "$work/netlist.xml" "$sch" >"$work/netlist.log" 2>&1 ||
	{ cat "$work/netlist.log"; exit 1; }
"$here/sim/run.sh" --circuit >"$work/circuit.cir"
python3 -I "$here/compare.py" "$work/netlist.xml" "$work/circuit.cir" || failed=1

exit "$failed"
