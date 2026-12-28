# 06: Check the reworked board on battery voltages

Status: done (dropped, not built: U3 is removed)
Blocked by: 05
Type: feature

## What to build

**Dropped by Jesus on 2026-12-27.** U3 is removed from this board, so there is no diode to check. None of the criteria below were tested. They, and the
note on the schematic, go to the compute board's next revision (v2), a separate project.

**Needs Jesus:** the supply, the meter and warming the board.

Ticket 05 fitted the diode at U3. This ticket shows that U3 still resets the ESP32 when the battery is low, and that the diode's leakage harms neither EN,
the 3.3 V rail nor the sleep current.

## Acceptance criteria

- [ ] With the board at 4.2 V, EN and the 3.3 V rail each stay at or below 3.6 V, awake and in deep sleep, at room temperature and with the board warm.
      The readings and the temperature are written down.
- [ ] With V_BAT lowered slowly from 3.5 V, U3 pulls EN below 0.6 V at about 3.08 V. The threshold and EN's voltage are written down.
- [ ] Deep-sleep current is measured at 3.5 V and compared with the earlier figure for this board, 20.74 µA. A rise is explained.
- [ ] The readings are in `hardware/auto-reset/results/`.
- [ ] The note next to U3 on the `compute-board` schematic is committed there through a PR (R12). A first version was already in that repo's working
      copy, uncommitted, on 2026-12-21. It names the diode as the fix and matches what was learned here. Jesus's other uncommitted changes stay out.
- [ ] `make check` passes.

## Proof

No automated test: these are readings of the real board. The verifier checks that there is a reading for each item, not only "ok".
