# Plan 0002-auto-reset-adapter: Auto-reset add-on for the FTDI adapter

Spec: ./spec.md
Tickets: ./tickets/

Everything new lives in `hardware/auto-reset/`. No Go code changes (N6). "Checked by Jesus" and "Needs Jesus" mark work at the bench that
an agent cannot do.

## Files that change

- `hardware/auto-reset/checks.md`: results of the checks on the adapter, the parts and the compute board  (ticket 01)
- `docs/ftdi-adapter.avif`: the adapter's product photo, not in git yet, moved to `hardware/auto-reset/`  (ticket 01)
- `hardware/auto-reset/sim/`: ngspice circuit, part models, and `run.sh`, which exits non-zero if a limit is missed  (ticket 02)
- `Makefile`: `hardware/auto-reset/**/*.sh` added to `OURS`, so `make check` runs shellcheck on them. `make check` does not run KiCad or
  ngspice  (ticket 02)
- `hardware/auto-reset/auto-reset.kicad_pro`, `auto-reset.kicad_sch`, `check.sh`: the schematic and its check  (ticket 03)
- `hardware/auto-reset/README.md`: parts list, wiring, build notes, U3 rework  (ticket 03, then corrected in 04 to 06)
- `.gitignore`: KiCad's local files: `*.kicad_prl`, `*-backups/`, `fp-info-cache`, `*.lck`  (ticket 03)
- `hardware/auto-reset/bench/`: benchctl plan for the add-on alone, and its captures  (ticket 04)
- `hardware/auto-reset/results/`: scope captures and test output from the compute board  (tickets 05, 06)
- `deploy/bench.example.yaml`: entry for the compute board  (ticket 05)
- `docs/installed-software.md`: ngspice (02), benchctl (04), and the compute board's flash backup (05)
- `compute-board.kicad_sch` in the separate `compute-board` repo: the note next to U3, as its own PR
  there. A first version is in that repo's working copy, not committed  (ticket 06)

## Order of work

1. Check the adapter, the parts and the boot log. A wrong assumption here changes the circuit.  (ticket 01)
2. Simulate the circuit and settle the part values.  (ticket 02, in parallel with 01)
3. Draw the schematic and write the parts list and build notes.  (ticket 03)
4. Solder the add-on and test it alone against a dummy load.  (ticket 04)
5. Connect the compute board and run the jig's tests.  (ticket 05)
6. Rework U3 and run the same tests again.  (ticket 06)

## Facts for the implementer

**`make check` needs mosquitto** on the development machine. It was missing on 2026-12-21, so the MQTT tests failed before this work started.
Install it as `docs/installed-software.md` says.

**Reset sequences.** The add-on must handle both of these. The lines are changed one USB message at a time.

- Jig (`internal/drivers/board/board.go:246-276`). Firmware: DTR released, RTS asserted, 100 ms, RTS released. Bootloader: DTR released,
  RTS asserted, 100 ms, DTR asserted, RTS released, 50 ms, DTR released.
- esptool, used by the flash operation (`internal/drivers/board/flash.go:205`): alternates between two sequences. One is like the jig's.
  The other goes through "both asserted" and swaps the lines in one message. It retries up to 7 times.

**The delay starts at DTR, not at RTS.** In the jig's bootloader reset, DTR is asserted just before RTS is released. That already turns off
the EN channel's P-MOSFET, so the 100 nF starts to discharge then. EN's hold after RTS is released is shorter by the time between the two USB
messages, which has not been measured. The simulation uses 0 to 1 ms.

**Bench config.** The Pi's file is `/etc/jig/bench.yaml`. `make deploy` creates it only when it is missing, so the new entry is added by hand,
followed by `sudo systemctl restart jigd`. An unknown key or an invalid value stops the service. The serial number is case-sensitive. Only one
known board may be plugged in, so unplug the D1 Mini. When the adapter is not listed yet, `jig board status` shows its IDs in the reason.

**Tests on the Pi.** `make check-pi` runs the whole suite. To run one test:

```
(cd firmware/testfw && pio run && pio run -t idedata)     # once; both environments are needed
make deploy
deploy/check-pi.sh jescarri@192.168.2.97 -test.run <TestName>
```

| Test | Proves |
| --- | --- |
| `TestFlashAnd1MBWithin60Seconds` with `-test.count 10 -test.failfast` | R5, N5 at 460800 baud |
| `TestEveryResetLogsTheFirstBootLine` | R3, R4, N5 at 115200 baud |
| `TestOpeningThePortDoesNotResetTheBoard` | R6 |

Flash first. The port-opening test waits until the board stops printing, and never ends if the firmware on the board prints all the time.

## Risks

- **The EN delay misses R2's 5 to 15 ms**: the BSS138's threshold alone spreads the delay by a factor of 2, and the capacitor's tolerance and
  the USB gap come on top. Noticed in the simulation (02) and on the scope (04, 05). Mitigation: ticket 02 picks the values, for example a
  5 % capacitor. If no values meet R2 in every corner, ticket 02 stops and shows Jesus the numbers. N2 has to hold in every corner regardless.
- **U3 pushes harder than the estimated 15 mA**: EN stays above 0.6 V. Noticed on the scope in ticket 05. Mitigation: the simulation goes up
  to 30 mA, and the dummy load draws about 15 mA before the real board is connected.
- **A soldering mistake damages the compute board**: noticed in ticket 04. Mitigation: the add-on is tested alone first, and there is no
  connection to V_BAT.
- **RTS and DTR do not change together when the port opens, or glitch when the adapter is plugged in**: noticed as resets in the port-opening
  test (05). Mitigation: a glitch when plugging in is accepted; one when the port opens is a failure of R6.
- **esptool's retries hide a marginal circuit**: 10 of 10 flashes pass anyway. Mitigation: the boot mode test has no retries, and decides.
- **The tests overwrite the compute board's firmware**: mitigation: ticket 05 reads and verifies its whole flash first.
- **The status LED on GPIO15 silences the boot log**: noticed in ticket 01. If so, R3 and R4 cannot be shown as written, and the work goes back
  to Jesus before anything is built.
- **EN goes above 3.6 V, and each reset overloads U3, until the rework**: accepted in the spec. Until ticket 06 the bench supply stays at 3.6 V,
  apart from the short N1 measurement at 4.2 V.
- **The rework damages the compute board**: noticed when ticket 06 repeats the tests. Mitigation: the add-on is already proven by then, so a new
  failure points to the rework.

## Proof

- Seams under test, all agreed with Jesus:
  - **Simulation**, `hardware/auto-reset/sim/run.sh`: catches wrong values and timing across tolerances. Misses wiring faults and what U3 really
    does.
  - **Schematic check**, `hardware/auto-reset/check.sh`: KiCad's electrical rules, and the same parts and connections as the simulated circuit.
    Misses a wrong value that both share.
  - **benchctl, add-on alone**, `benchctl apply hardware/auto-reset/bench/alone.yaml`: catches soldering faults and wrong parts. Misses the real
    board and the real adapter's timing.
  - **Jig tests on the compute board**, the three Pi tests above and a scope capture of DTR, RTS, EN and IO0: the whole path. Run before and
    after the rework.
- Done when: `make check` passes, all four seams pass, and the three Pi tests pass on the reworked board.
- Verification: the verifier runs the first two seams itself. For the others it reads the saved captures and test output, and compares them with
  the limits in the spec. Only one person or agent uses the bench at a time.

## Options not taken

- Breadboard build before soldering: Jesus chose the simulation. The benchctl test on the finished add-on catches most of what it would have.
- Testing only on the compute board: a wiring mistake would then be found with the board connected.
- Running KiCad and ngspice in `make check`: every machine that builds the jig would need them.
- Changing the jig to set both lines in one step: it would remove the USB gap, but N6 rules out Go changes.
- Doing the U3 rework first: the spec has the add-on proven on the board as it is.

## Deviations

<!-- Filled during build: when implementation departs from this plan, record it here in the same commit. -->
