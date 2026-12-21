# 0002-auto-reset-adapter: Auto-reset add-on for the FTDI adapter

Source: idea
Originator: Jesus Carrillo
Date: 2026-12-21

## Problem

The jig can reset and flash a board only if the serial adapter can pull the board's EN and IO0 pins low. The D1 Mini has that
circuit built in. Jesus's own ESP32-WROOM-32E compute board does not: somebody has to press its RESET and ESP Program buttons.

Evidence: ticket 17 of `0001-esp32-jig` (full runs on the bare WROOM-32E) cannot start without this circuit. It is listed there as
"Needs Jesus first".

Jesus's words: "I want to design the FTDI + AutoReset hardware and produce a Kicad project".

## Proposed outcome

An add-on sits between the FTDI adapter Jesus already has and the compute board. With it, the jig resets the compute board, puts it
in bootloader mode, flashes it and reads its serial output, with nobody at the bench. The add-on is documented as a KiCad project in
this repo, clear enough to build it by hand from the schematic and parts list.

## Success criteria

- KiCad's electrical rules check on the schematic reports no errors.
- The add-on is built on perfboard from the schematic and parts list alone. Any change made while building is put back into both.
- 20 of 20 resets through the jig show the first line of the boot log.
- 10 of 10 flashes through the jig succeed with no button touched.
- Opening the serial port 50 times causes no reset.

## Affected users

- Agents: can use the WROOM-32E compute board without a person pressing buttons.
- Jesus: builds the add-on once, and no longer presses RESET and ESP Program for each flash.

## Affected systems

- Auto-reset add-on, as a KiCad project in this repo: new
- FTDI adapter (Gikfun FT232RL, AE1186): gets a pin header soldered to its side row
- Compute board (separate repo, `compute-board`, rev v1.1.0): wires soldered to its test pads, design not changed
- Jig: used as it is. Its reset code already expects the usual circuit: RTS alone holds EN low, DTR alone holds IO0 low, and both
  together do nothing.
- Bench config on the Pi: gets an entry for this board
- `0001-esp32-jig` ticket 17: unblocked

## Constraints

- Schematic only, for hand wiring on perfboard with through-hole parts.
- The adapter's 6-pin header has no RTS. Its side row has every signal needed, in this order: DCD, RSD, GND, RI, RXD, VCC, RTS, DTR,
  TXD. This was read from a product photo.
- The adapter's voltage jumper stays on 3.3 V.
- The compute board has its own power supply. The add-on never powers it, and does not connect to the V_BAT pin on J3.
- Connections on the compute board: TX, RX and GND on J3 (JST XH, 4 pins); IO0 on pad J2 or PC104 pin 25; EN on pad J6 only.
- The compute board already has a 10 kΩ pull-up and a 1 µF capacitor on EN, so the add-on must work with those and not add its own.
- KiCad 10, the version on Jesus's machine.
- No deadline.

## Out of scope

- A PCB layout or fabrication files
- A power supply for the compute board
- Changes to the compute board, including its supervisor chip
- Other boards and ESP chips
- The full jig runs on this board, which stay in ticket 17 of `0001-esp32-jig`

## Open questions

- Does the adapter in hand match the product photo, in pin labels and order? Jesus, before building
- Does the adapter's 3.3 V jumper set the level of its signals, or only its VCC pin? Jesus, with a multimeter on TXD before connecting
  the compute board
- What supplies the compute board on the bench, and at what voltage? It decides how far EN goes above its limit: Jesus, during the spec
- Does the adapter feed the compute board through the signal pins while its supply is off, and does that matter? Spec stage

## Decisions

- An add-on for the existing adapter, not a new board with its own FTDI chip: Jesus has the adapter.
- External supply only: the adapter's own 3.3 V output is far too weak for the ESP32's WiFi, and the compute board has regulators.
- Perfboard and no PCB: Jesus's choice, and the shortest route to ticket 17.
- The compute board's supervisor stays as it is, a risk Jesus accepted. The supervisor (U3, TPS3839) drives EN directly from V_BAT:
  - Each reset by the jig shorts its output, which is rated for 8 mA (10 mA absolute maximum). TI's datasheet (SBVS193D, 9.2.2.2) asks
    for a series resistor when something else drives the same line.
  - EN can rise to about V_BAT. Espressif allows 3.6 V at most on inputs.
  - The board has worked like this so far, with its RESET button causing the same short. If resets become unreliable or the supervisor
    fails, look here first. The known remedy is a small Schottky diode between U3 and EN, cathode towards U3.
