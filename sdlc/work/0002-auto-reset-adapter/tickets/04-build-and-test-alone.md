# 04: Solder the add-on and test it alone

Status: todo
Blocked by: 03
Type: feature

## What to build

**Needs Jesus:** soldering, and wiring the instruments.

The add-on is built on perfboard from the schematic and parts list alone. It then passes a test with neither the adapter nor the compute board
connected. The signal generator plays RTS and DTR, a dummy load stands in for the compute board, and the scope records the result.

- **Generator**: CH1 is RTS and CH2 is DTR, 0 to 3.3 V, never outside that range. The two channels keep a fixed phase to each other.
- **Dummy load**: from a bench supply at 4.2 V, 270 Ω to EN for U3's push of about 15 mA. EN also has 10 kΩ to 3.3 V and 1 µF to GND, and IO0 has
  10 kΩ to 3.3 V.
- **Scope**: C1 RTS, C2 DTR, C3 EN, C4 IO0. All grounds are connected together.

benchctl (https://github.com/jescarri/benchctl) drives the instruments. Its wiring check sends test signals from the generator, so the plan must not let
it exceed 3.3 V on the add-on, or must skip it with `verify_wiring: false`.

## Acceptance criteria

- [ ] Before power, a multimeter shows no short between any two of GND, RTS, DTR, TXD, RXD, EN and IO0, and TXD and RXD each read 1 kΩ end to end.
- [ ] `benchctl apply hardware/auto-reset/bench/alone.yaml` runs the test, switches the outputs off at the end, and saves its captures in `bench/`.
- [ ] The adapter's RTS and DTR are measured to 0.01 V when idle. Below 3.1 V, R2 is at risk (`plan.md`, Risks).
- [ ] The captures show R1: RTS alone pulls only EN low, DTR alone only IO0, and both or neither pull nothing low.
- [ ] A firmware reset and a bootloader reset are captured. EN is below 0.6 V (N1), and stays low 1 to 25 ms after RTS is released (R2).
- [ ] In the bootloader reset, IO0 is below 0.8 V from before EN passes 0.6 V until 1 ms after EN passes 2.5 V (N2).
- [ ] Each limit is checked by the plan, or by a script that reads the captures and exits non-zero. It is not judged by eye.
- [ ] Any change made while building is in the schematic, parts list and simulation, and tickets 02 and 03's checks still pass (R10).
- [ ] benchctl is in `docs/installed-software.md`, and `make check` passes.

## Proof

Seam: benchctl on the add-on alone. Red first: the check fails on a capture with the add-on unplugged from the generator, then passes.
