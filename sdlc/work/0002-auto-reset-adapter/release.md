# Release 0002-auto-reset-adapter: Auto-reset add-on for the FTDI adapter

Intent: ./intent.md
Version: none; the repo has no tags. `main` at `ad6993e`.

"Production" is the bench: the Pi `electrobench`, the FTDI adapter, the add-on and the compute board.

## Changes

- The jig resets, flashes and reads the WROOM-32E compute board with no button touched, as board `compute-board`  (ticket 05, #27)
- The add-on is in `hardware/auto-reset/`: KiCad schematic and PDF, parts list, wiring and build notes  (ticket 03, #19, #23)
- `hardware/auto-reset/check.sh` checks the schematic, and `sim/run.sh` simulates the circuit across part tolerances  (tickets 02, 03, #17, #19)
- The readings of the adapter and parts, and the captures of the add-on alone, are kept next to it  (tickets 01, 04, #15, #26)
- No Go code changed (N6)

## Deviations from plan

The full list is in `plan.md`. The ones that matter for using the board:

- U3 is removed from the compute board, not reworked with a diode. Nothing holds the ESP32 in reset when the supply is low.
- Ticket 06 is dropped, not built. Its checks and the note on the compute board's schematic move to that board's next revision.
- The bench config entry has no serial number, so the jig takes any FT232R adapter (`0403:6001`) for the compute board.
- R2 (1 to 25 ms) and N2 were changed during the build.
- R2, N1 and N2 were measured on the add-on alone, not on the compute board. N3 is only simulated. Jesus accepted this.
- The board's old firmware was overwritten without a backup, by Jesus's decision.

## Deploy

1. Bench: already in place since 2026-12-27, because ticket 05 had to test there. The add-on is connected and `/etc/jig/bench.yaml` has the
   `compute-board` entry. On that day `jigd` was active and the Pi listed the adapter. **Nothing to run after the merge.**
2. To repeat it on another Pi: `make deploy`, add the entry from `deploy/bench.example.yaml` to `/etc/jig/bench.yaml` by hand, then
   `sudo systemctl restart jigd`. `make deploy` never changes an existing bench config. Triggered by Jesus; there is no CI.

## Verification

| Intent success criterion | How and when it is observed |
| --- | --- |
| KiCad's electrical rules check reports no errors | `hardware/auto-reset/check.sh`. Passed on 2026-12-27, for this release |
| Built from the schematic and parts list alone, with changes put back | Jesus confirmed on 2026-12-27 that they are enough to build from. No change to the circuit was reported |
| 20 of 20 resets show the first line of the boot log | `TestEveryResetLogsTheFirstBootLine` on the bench: 20 of 20 on 2026-12-27 (`results/reset-test.txt`). Seen again in ticket 17 of `0001-esp32-jig` |
| 10 of 10 flashes with no button touched | `TestFlashAnd1MBWithin60Seconds`, 10 times on the bench: 10 of 10 on 2026-12-27 (`results/flash-test.txt`). Seen again in the full runs of ticket 17 |
| Opening the port 50 times causes no reset | `TestOpeningThePortDoesNotResetTheBoard` on the bench: no reset on 2026-12-27 (`results/port-test.txt`). Seen again in ticket 17 |

- Smoke, by Jesus or an agent with a token, after the merge: `jig board status` names `compute-board`. Then hold the jig and run `jig board reset`:
  the serial log starts with the boot ROM's first line and shows `boot:0x13`.

## Rollback

`ssh jescarri@192.168.2.97 'sudo cp /etc/jig/bench.yaml.before-compute-board /etc/jig/bench.yaml && sudo systemctl restart jigd'`  (last rehearsed: never)

This makes the jig forget the board. On 2026-12-27 the two files differed only in the `compute-board` entry. If the bench config has been edited
since, delete that entry by hand instead, or the later edits are lost. Unplug the adapter too, and plug the D1 Mini back in.

It does not bring back U3 or the board's old firmware: neither can be undone from the Pi.

## Risks and watch items

- **Low supply**: without U3 the ESP32 can misbehave when the supply sags. Use the bench supply at 3.75 V, never a battery.
- **Every reset ends in the bootloader** (`boot:0x3` after a firmware reset): IO0 is stuck low. A piece of wire caught in the add-on caused this
  once. Check Q4's gate, which should be at 0 V (`hardware/auto-reset/results/README.md`).
- **Another FT232R on the Pi** is taken for the compute board. Unplug it, or add `serial` to the entry.
- **The second adapter, `A50285BI`, is not checked.** Do checks 1 and 2 of the build notes before using it.
- **Flashes that need retries**: esptool hides a marginal circuit. If flashes get slower than the 35.7 to 37.5 s per 1 MB seen so far, capture EN,
  IO0, RTS and DTR on the board, which has not been done.
- There is no alert for any of these. They show in the jig's run records, first during ticket 17.
