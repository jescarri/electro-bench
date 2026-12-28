# 05: Compute board on the jig

Status: todo
Blocked by: 04
Type: feature

## What to build

**Needs Jesus:** the U3 rework, soldering wires to pads J2 and J6, connecting the board, setting the supply, and the scope probes.

The jig resets, flashes and reads the compute board through the adapter and the add-on, with no button touched. The commands, the order of the tests and
how to change the bench config are in `plan.md` under "Facts for the implementer".

## Acceptance criteria

- [ ] Before the add-on is connected, U3 is reworked as the build notes describe, with a 1N5819, band to U3's pin 2. The diode-mode readings are written
      down. What was done differently is corrected in the notes (R10, R12).
- [ ] Without the add-on, EN (J6) stays at or below 3.6 V while the supply goes from 3.5 to 4.2 V, and the board boots.
- [ ] The checks from the build notes are repeated with the adapter and add-on together, before the compute board is connected (R9). This applies
      to each adapter that is used: only `A5069RR4` has been checked so far (`hardware/auto-reset/checks.md`).
- [ ] The compute board runs from a bench supply at 3.5 V through its V_BAT connector, and V_BAT is not connected to the add-on (R7). The D1 Mini is unplugged.
- [ ] `deploy/bench.example.yaml` and the Pi's `/etc/jig/bench.yaml` have an entry `compute-board` with chip `esp32` and the adapter's vendor and
      product. It has no serial number, so the jig accepts either of Jesus's two adapters; a comment shows how to add one. A copy of the Pi's old file is kept, and `jig board status` shows the board (R11).
- [ ] Before the first flash, the board's whole flash is read and verified, and kept on the Pi readable only by its owner.
      `docs/installed-software.md` says where it is and how to restore it.
- [ ] `TestFlashAnd1MBWithin60Seconds` passes 10 times in a row (R5, N5).
- [ ] `TestEveryResetLogsTheFirstBootLine` passes: 10 resets into firmware and 10 into the bootloader, each with its boot mode (R3, R4).
- [ ] `TestOpeningThePortDoesNotResetTheBoard` passes (R6).
- [ ] DTR, RTS, EN and IO0 are captured together during a jig reset of each kind, at 3.5 and 4.2 V. They meet N1, N2 and R2, checked by the
      script from ticket 04. The time between DTR asserted and RTS released is written down.
- [ ] With the adapter powered and one line low, the levels of RTS and DTR are written down, and at most 2 mA flows from either pin (N3).
- [ ] The test output and captures are in `hardware/auto-reset/results/`.
- [ ] No Go code changed (N6). Any wiring change is back in the schematic and parts list (R10). `make check` passes.

## Proof

Seam: the jig's existing Pi tests and the scope capture. A failure is fixed at its cause and the count starts again.
