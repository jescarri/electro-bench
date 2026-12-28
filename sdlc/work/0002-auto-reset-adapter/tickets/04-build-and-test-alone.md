# 04: Solder the add-on and test it alone

Status: done
Blocked by: 03
Type: feature

## What to build

**Needs Jesus:** soldering, and wiring the instruments.

The add-on is built on perfboard from the schematic and parts list alone. It then passes a test without the compute board. The signal generator plays RTS and DTR, a dummy load stands in for the compute board, and the scope records the result.

- **Generator**: CH1 is DTR and CH2 is RTS, 0 to 3.3 V, never outside that range. The two channels keep a fixed phase to each other.
- **Dummy load**: 2 kΩ to 3.3 V on EN and on IO0. U3's push is left out, because the rework ends it before the board is connected (`plan.md`,
  Deviations).
- **Scope**: C1 EN, C2 IO0, C3 DTR, C4 RTS. All grounds are connected together.

benchctl (https://github.com/jescarri/benchctl) drives the instruments. Its wiring check sends test signals from the generator, so the plan must not let
it exceed 3.3 V on the add-on, or must skip it with `verify_wiring: false`.

## Acceptance criteria

- [ ] Before power, a multimeter shows no short between any two of GND, RTS, DTR, TXD, RXD, EN and IO0, and TXD and RXD each read 1 kΩ end to end.
      Not recorded. Accepted by Jesus on 2026-12-27; the four states below show no short between GND, RTS, DTR, EN and IO0.
- [x] The benchctl plans in `hardware/auto-reset/bench/quick/` run the test and switch the outputs off at the end. The captures and screenshots are there.
- [ ] The adapter's RTS and DTR are measured to 0.01 V when idle. Below 3.1 V, R2 is at risk (`plan.md`, Risks).
      Read as 3.3 V each on 2026-12-27, on the board with the port open, to 0.1 V only. Accepted by Jesus.
- [x] The captures show R1: RTS alone pulls only EN low, DTR alone only IO0, and both or neither pull nothing low.
- [x] A firmware reset and a bootloader reset are captured. EN is below 0.6 V (N1), and stays low 1 to 25 ms after RTS is released (R2).
- [x] In the bootloader reset, IO0 is below 0.8 V from before EN passes 0.6 V until 1 ms after EN passes 2.5 V (N2).
- [x] Each limit is checked by the plan, or by a script that reads the captures and exits non-zero. It is not judged by eye.
- [x] Any change made while building is in the schematic, parts list and simulation, and tickets 02 and 03's checks still pass (R10).
- [x] benchctl is in `docs/installed-software.md`, and `make check` passes.

## Proof

Seam: benchctl on the add-on alone. Red first: the check fails on a capture with the add-on unplugged from the generator, then passes.
