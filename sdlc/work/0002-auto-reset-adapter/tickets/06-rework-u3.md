# 06: Rework U3 and test again

Status: todo
Blocked by: 05
Type: feature

## What to build

**Needs Jesus:** the rework and the scope probes.

On the compute board, U3's pin 2 is lifted off its pad and a 1N5819HW-7-F is soldered between them, band (cathode) to the pin. U3 can then still reset
the ESP32 when the battery is low, but no longer lifts EN to V_BAT or works against the jig. The tests from ticket 05 are repeated on the reworked board.

## Acceptance criteria

- [ ] The rework is done as the build notes describe. What was done differently is corrected in the notes (R10, R12).
- [ ] With the board at 4.2 V, EN and the 3.3 V rail each stay at or below 3.6 V, awake and in deep sleep, at room temperature and with the board warm.
      The readings and the temperature are written down.
- [ ] With V_BAT lowered slowly from 3.5 V, U3 pulls EN below 0.6 V at about 3.08 V. The threshold and EN's voltage are written down.
- [ ] Deep-sleep current is measured before and after the rework, at 3.5 V and with the same firmware, and has not gone up. The earlier figure for this
      board is 20.74 µA.
- [ ] The three Pi tests from ticket 05 pass again: 10 flashes, 20 resets with their boot mode, and 50 port openings (R3 to R6).
- [ ] The scope captures of both kinds of reset meet N1 and N2 again, at 3.5 and 4.2 V.
- [ ] The test output and captures are in `hardware/auto-reset/results/after-rework/`.
- [ ] The note next to U3 on the `compute-board` schematic is committed there through a PR (R12). A first version was already in that repo's working
      copy, uncommitted, on 2026-12-21. It names the diode as the fix and matches what was learned here. Jesus's other uncommitted changes stay out.
- [ ] `make check` passes.

## Proof

Seam: the same as ticket 05. The results from before the rework are the baseline to compare with.
