# 02: Simulate the circuit

Status: todo
Blocked by: None
Type: feature

## What to build

One command, `hardware/auto-reset/sim/run.sh`, simulates the circuit from the spec and says whether it meets the limits. It settles the part
values that the schematic then uses.

The model includes the adapter's output resistance, U3 pushing EN up, the 10 kΩ pull-up and 1 µF on EN, IO0's internal pull-up of about 45 kΩ, and the rise of EN after the
rework (R7 and C5 on the compute board). The compute board's values come from its schematic, in `~/workspace/iot/compute-board`. Models or
parameters for the BSS138, SI2301 and 1N4148 come from their makers or datasheets, with the source written in the file.

ngspice is installed on the development machine (`apt install ngspice`, by Jesus if it asks for a password).

## Acceptance criteria

- [ ] `run.sh` prints one line per check with the worst value and its limit, and exits non-zero if any fails.
- [ ] The four static states of RTS and DTR pull EN and IO0 low exactly as R1 says.
- [ ] The jig's two reset sequences and both of esptool's bootloader sequences are simulated, as described in `plan.md`. The jig's bootloader reset
      is run with 0 and 1 ms between DTR asserted and RTS released.
- [ ] R2: EN's hold after RTS is released is 2 to 25 ms (changed from 5 to 15 ms, see `spec.md`, Decisions), with the BSS138's threshold from 0.8 to 1.5 V and the capacitor at both ends of its
      tolerance. If no part values meet this, stop and show Jesus the numbers.
- [ ] N1: EN is below 0.6 V during a reset, with V_BAT at 3.5 and 4.2 V, U3 pushing 15 and 30 mA, before and after the rework.
- [ ] N2: in every corner, IO0 is below 0.8 V from before EN starts to rise until 1 ms after EN passes 2.5 V, before and after the rework.
- [ ] N3: at most 2 mA from any adapter pin in a steady state. N4: at most 4 mA through each serial line with one side off.
- [ ] Removing the 1N4148 or the 100 nF makes `run.sh` fail, which shows that the checks can fail.
- [ ] Changed part values are in `plan.md` under Deviations. ngspice is in `docs/installed-software.md`.
- [ ] `make check` passes, and covers `run.sh` with shellcheck.

## Proof

Seam: the simulation. Red first: `run.sh` with the 1N4148 and the 100 nF left out fails R2, then the full circuit passes.
