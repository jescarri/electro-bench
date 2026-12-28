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
- `hardware/auto-reset/auto-reset.kicad_pro`, `auto-reset.kicad_sch`, `auto-reset.pdf`: the schematic; `auto-reset.kicad_sym` and `sym-lib-table`: its
  connector symbols  (ticket 03)
- `hardware/auto-reset/check.sh`, `compare.py`: the schematic check. `sim/run.sh --circuit` prints the circuit it compares with  (ticket 03)
- `hardware/auto-reset/README.md`: parts list, wiring, build notes, U3 rework  (ticket 03, then corrected in 04 to 06)
- `.gitignore`: KiCad's local files: `*.kicad_prl`, `*-backups/`, `fp-info-cache`, `*.lck`  (ticket 03)
- `hardware/auto-reset/bench/`: benchctl plan for the add-on alone, and its captures  (ticket 04)
- `hardware/auto-reset/results/`: scope captures and test output from the compute board  (tickets 05, 06)
- `deploy/bench.example.yaml`: entry for the compute board  (ticket 05)
- `docs/installed-software.md`: ngspice (02), KiCad (03), benchctl (04), and the compute board's flash backup (05)
- `compute-board.kicad_sch` in the separate `compute-board` repo: the note next to U3, as its own PR
  there. A first version is in that repo's working copy, not committed  (ticket 06)

## Order of work

1. Check the adapter, the parts and the boot log. A wrong assumption here changes the circuit.  (ticket 01)
2. Simulate the circuit and settle the part values.  (ticket 02, in parallel with 01)
3. Draw the schematic and write the parts list and build notes.  (ticket 03)
4. Solder the add-on and test it alone against a dummy load.  (ticket 04)
5. Rework U3, connect the compute board and run the jig's tests.  (ticket 05)
6. Check the reworked board on battery voltages: EN, the 3.3 V rail, U3's reset and the sleep current.  (ticket 06)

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

**Compute board.** Read from its schematic, the part number Jesus gave, TI's datasheet, and the measurements in his blog posts
(`compute-board`, `compute-board-hal` and `compute-board-deepsleep` on jesus.identitylabs.mx):

- U3 is a TPS3839G33DBZR. It resets the board when V_BAT falls below 3.08 V (3.126 V at worst), and releases about 31 mV higher.
- The module is a WROOM-32E-N8 with 8 MB of flash. WiFi peaks reach about 354 mA. Deep sleep draws 20.74 µA for the whole board; the supply
  voltage of that measurement is not given.
- IO0 has no external pull-up, only the ESP32's internal one, about 45 kΩ.
- The ROM's boot output has been seen on this board, so the LED on GPIO15 does not always silence it. Ticket 01 still checks it.

**Supply voltage.** 3.5 V on the V_BAT connector until the diode is fitted. EN stays below its 3.6 V limit, and U3 has 0.37 V of margin. Do not feed
the 3.3 V rail instead: U3 would be unpowered and could hold EN low.

**Diode for the rework.** 1N5819, which Jesus has: through-hole, or the 1N5819HW-7-F (SOD-123). The figures below are for the HW type. It must be a Schottky: a Zener or a silicon diode drops 0.5 to 0.7 V, too close to
the 0.6 V below which EN has to go. Its leakage flows through R7 (10 kΩ) and lifts EN by 0.1 V per 10 µA. At 4 V it leaks 10 µA typical and 50 µA at
most at 25 °C, and about 1 mA at 100 °C. For the next board revision, a low-leakage type such as BAT54T1G (SOD-123, at most 2 µA at 25 V) is better.

**Possible fault on the 3.3 V rail, calculated, not measured.** Without the diode, U3 drives EN to V_BAT, and R7 carries up to 90 µA from there into the
3.3 V rail. In deep sleep the ESP32 needs only about 5 µA and the regulator cannot sink current, so the rail could rise well above 3.6 V, the
ESP32's absolute maximum, on a full battery. The diode should end this. Ticket 06 measures it.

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

- **The EN delay misses R2's 1 to 25 ms**: the simulation gives 2.0 to 23.4 ms. The short end is with the weakest BSS138, U3 at 30 mA, 1 ms between
  the two USB messages (not measured) and 3.3 V on RTS and DTR. It is 1.0 ms with a 2 ms gap or with 3.1 V, and 0.5 ms with 3.0 V. Noticed on
  the scope (04, 05), and by measuring RTS and DTR to 0.01 V in ticket 04.
- **The diode is missing, backwards or bypassed**: U3 pushes about 15 mA into the add-on, which is only simulated (up to 30 mA). Noticed by the
  checks after the rework, before the add-on is connected (05).
- **A soldering mistake damages the compute board**: noticed in ticket 04. Mitigation: the add-on is tested alone first, and there is no
  connection to V_BAT.
- **RTS and DTR do not change together when the port opens, or glitch when the adapter is plugged in**: noticed as resets in the port-opening
  test (05). Mitigation: a glitch when plugging in is accepted; one when the port opens is a failure of R6.
- **esptool's retries hide a marginal circuit**: 10 of 10 flashes pass anyway. Mitigation: the boot mode test has no retries, and decides.
- **The tests overwrite the compute board's firmware**: mitigation: ticket 05 reads and verifies its whole flash first.
- **The status LED on GPIO15 silences the boot log**: noticed in ticket 01. If so, R3 and R4 cannot be shown as written, and the work goes back
  to Jesus before anything is built.
- **EN goes above 3.6 V, and each reset overloads U3, until the rework**: the rework comes before the first reset through the jig (05). Until
  it is checked, the bench supply stays at 3.5 V.
- **The 1N5819HW leaks too much when warm**: EN or the 3.3 V rail goes above 3.6 V on a full battery. Noticed in ticket 06, which measures both with
  the board warm. Mitigation: replace it with a BAT54T1G.
- **The rework damages the compute board**: noticed in ticket 05. Mitigation: the add-on has passed its own test by then, and the board is
  checked without the add-on first.

## Proof

- Seams under test, all agreed with Jesus:
  - **Simulation**, `hardware/auto-reset/sim/run.sh`: catches wrong values and timing across tolerances. Misses wiring faults and what U3 really
    does.
  - **Schematic check**, `hardware/auto-reset/check.sh`: KiCad's electrical rules, and the same parts and connections as the simulated circuit.
    Misses a wrong value that both share.
  - **benchctl, add-on alone**, the plans in `hardware/auto-reset/bench/quick/`: catches soldering faults and wrong parts. Misses the real
    board and the real adapter's timing.
  - **Jig tests on the compute board**, the three Pi tests above and a scope capture of DTR, RTS, EN and IO0: the whole path. Run on
    the reworked board.
- Done when: `make check` passes, all four seams pass, and the three Pi tests pass on the reworked board.
- Verification: the verifier runs the first two seams itself. For the others it reads the saved captures and test output, and compares them with
  the limits in the spec. Only one person or agent uses the bench at a time.

## Options not taken

- Breadboard build before soldering: Jesus chose the simulation. The benchctl test on the finished add-on catches most of what it would have.
- Testing only on the compute board: a wiring mistake would then be found with the board connected.
- Running KiCad and ngspice in `make check`: every machine that builds the jig would need them.
- Changing the jig to set both lines in one step: it would remove the USB gap, but N6 rules out Go changes.
- Testing on the unmodified board first: the original order, changed by Jesus on 2026-12-27 (`spec.md`, Decisions).

## Deviations

<!-- Filled during build: when implementation departs from this plan, record it here in the same commit. -->

- Ticket 01: no diode test on the A1SHB, although the spec's Flagged concerns asked for one before soldering. Jesus identified the part, and Vishay's Si2301DS datasheet confirms the type and pinout. A wrong or
  mislabelled part would show in ticket 04, before the compute board is connected. No effect on the circuit. The breakout boards'
  labels were not read either: the schematic names the transistor pins G, S and D.
- Ticket 05: the compute board's bench config entry will have the adapter's vendor and product, but no serial number, unlike the spec's Design section.
  Jesus has two FT232R adapters and wants either to work. With one plugged in, the jig takes it. With both, it answers `several_boards`, lists
  their USB ports, and asks to unplug one. To fix the choice to one adapter, add `serial`. The cost: the jig takes any FT232R (`0403:6001`) for the compute board.
  No Go code changes (N6).
- Ticket 02: the EN channel's discharge resistor is 150 kΩ, not 100 kΩ. No value met R2's original 5 to 15 ms in every corner: 100 kΩ gives 0.9 to
  16.3 ms. Jesus changed R2 to 1 to 25 ms on 2026-12-22 (`spec.md`). All other part values are as in the spec.
- Ticket 02: the MOSFET and diode models are fitted to the makers' datasheets, with the sources in `models.lib`, not the makers' SPICE files. U3's push is a
  current source of 15 or 30 mA, because TI gives no short-circuit current. The adapter's lines are taken as 3.3 V, as read in ticket 01.
- Ticket 02: N2 now counts from EN passing 0.6 V, not from "before EN starts to rise". Jesus changed it on 2026-12-22 (`spec.md`).
- Ticket 03: the check needs more files than planned: `compare.py`, because the netlist is XML, a symbol library for the connectors, so that they carry the real pin
  names, and `run.sh --circuit`, so that the part values are written down once. The add-on's connectors are P1 to P4, because J2, J3 and J6 are the compute board's.
- Ticket 04: tested with 2 kΩ from EN and IO0 to 3.3 V, without the 270 Ω to 4.2 V that stood in for U3's push and without the 1 µF. After the rework
  U3 no longer pushes, and 2 kΩ is a heavier load than the board's 10 kΩ. The generator has DTR on CH1 and RTS on CH2. Three benchctl plans in
  `bench/quick/` replace `bench/alone.yaml`, because benchctl cannot take a screenshot inside a plan. The unpowered FTDI adapter was plugged in during the test, and
  about 5.5 mA flowed between DTR and RTS. Jesus accepted the measurements on 2026-12-27. Ticket 05 checks the lines with the adapter powered.
- Tickets 05 and 06: the U3 rework moves from 06 to the start of 05 (`spec.md`, Decisions).
- Ticket 05: U3 is removed instead of reworked, so its diode checks do not apply. The board's flash was not backed up, by Jesus's decision. RTS and DTR
  were not captured on the board, so R2, N1, N2 and N3 are measured on the add-on alone or simulated only. Jesus accepted this on 2026-12-27.
- Ticket 06 is dropped: it checked the diode at U3. That work moves to the compute board's next revision (`spec.md`, Decisions).
