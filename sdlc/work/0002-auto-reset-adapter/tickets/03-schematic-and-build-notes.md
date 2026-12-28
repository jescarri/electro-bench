# 03: Schematic, parts list and build notes

Status: done
Blocked by: 01, 02
Type: feature

## What to build

Everything Jesus needs to build the add-on on perfboard without asking anything: a KiCad 10 project in `hardware/auto-reset/`, and a `README.md` with
the parts list, wiring and build notes. The part values come from ticket 02 and the pin order from ticket 01.

## Acceptance criteria

- [x] The schematic shows every part with its value and package, and the pin names at both ends of each wire: the adapter's 9-pin side row, and J3, J6
      and J2 on the compute board (R8).
- [x] `check.sh` runs KiCad's electrical rules check from the command line and passes with no errors (R8). Any exclusion has its reason in the
      README.
- [x] `check.sh` also compares the schematic's netlist with the simulated circuit: same parts, values and connections.
- [x] The adapter's VCC and the V_BAT position of J3 are not connected, and the schematic says so (R7).
- [x] TXD goes to the board's RXD0 and RXD to its TXD0, each through 1 kΩ (R7).
- [x] The parts list gives quantity, value, package and marking. It includes the headers, the J3 plug, the breakout boards, the dummy load for ticket
      04 and the 1N5819HW-7-F for ticket 06.
- [x] The build notes list the checks before the compute board is connected: pin order, and 3.3 V, not 5 V, on TXD, RTS and DTR when idle (R9).
- [x] The build notes describe the U3 rework: lift pin 2, 1N5819HW-7-F between pin and pad, band (cathode) to the pin (R12).
- [x] A PDF of the schematic is next to it. KiCad's local files are ignored by git.
- [x] Jesus has read the schematic and build notes, and says they are enough to build from. Confirmed on 2026-12-27, after building it.
- [x] `make check` passes.

## Proof

Seam: the schematic check. Red first: `check.sh` fails with the 1N4148 reversed or left out of the schematic, then passes.
