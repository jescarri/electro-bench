# Spec 0002-auto-reset-adapter: Auto-reset add-on for the FTDI adapter

Intent: ./intent.md
Risk: low  (one hand-wired bench circuit, removed by unplugging it; no change to the jig's code, API or data)

## Problem

The jig cannot reset or flash the WROOM-32E compute board by itself. The board has no auto-reset circuit, so a person has to press
its RESET and ESP Program buttons. The usual two-transistor circuit would probably not work on this board either, because its
supervisor chip actively holds EN high.

## Solution

An add-on between the FTDI adapter and the compute board, documented as a KiCad schematic with a parts list and build notes. It
turns the adapter's RTS and DTR lines into strong pull-downs on EN and IO0, and passes the serial lines through. The jig then
resets, flashes and reads the compute board as it does the D1 Mini.

## User stories

1. As an agent, I want to reset the compute board into its firmware or bootloader through the jig, so that nobody has to press buttons.
2. As an agent, I want to flash the compute board and read its serial log from the first line, so that I can test firmware on it.
3. As an agent, I want the board left alone when the serial port opens, so that a reset in the log is one I asked for.
4. As Jesus, I want a checked schematic, parts list and build notes, so that I can build the add-on by hand without asking anything.
5. As Jesus, I want to power the compute board from a bench supply or a battery, so that the bench matches how the board is used.
6. As Jesus, I want the EN fault on the compute board written down with a fix, so that it is not forgotten after this work.

## Requirements

### Functional

- R1: RTS asserted alone pulls EN low. DTR asserted alone pulls IO0 low. With both or neither asserted, the add-on pulls neither
  low, apart from the delay in R2. "Asserted" means the adapter's pin is low. (1, 3)
- R2: EN stays below 0.6 V for 1 to 25 ms after RTS is released, also when DTR is asserted at that moment. The jig changes the two lines one
  after the other, and without this delay the ESP32 could start before IO0 is low. (1)
- R3: A reset into the bootloader through the jig starts the ROM bootloader, shown by the boot mode in the serial log. (1)
- R4: The first line of the boot log is recorded in 20 of 20 resets through the jig: 10 into firmware, 10 into the bootloader. (1, 2)
- R5: 10 of 10 flashes through the jig succeed with no button touched. (2)
- R6: Opening the serial port 50 times causes no reset. (3)
- R7: The add-on carries TXD, RXD and GND between the adapter and J3 on the compute board. It has no connection to V_BAT and never
  powers the compute board. (2, 5)
- R8: The KiCad project holds the schematic, every part's value and package, and the pin names at both ends of each wire. KiCad's
  electrical rules check reports no errors. (4)
- R9: The build notes give the checks to make before the compute board is connected: pin order of the adapter's side row, and
  3.3 V, not 5 V, on TXD, RTS and DTR when idle. (4)
- R10: Any change made while building is put back into the schematic and parts list. (4)
- R11: The bench config on the Pi and its example in this repo have an entry for the compute board. (1, 2)
- R12: U3 is removed from the existing compute board. R3 to R6 are checked on that board. The fix that keeps U3 belongs to the board's next
  revision; the build notes keep the description of the diode rework. (5, 6)

### Non-functional

- N1: EN is below 0.6 V during a reset, on the board without U3.
- N2: At the end of a reset into the bootloader, IO0 is below 0.8 V from before EN passes 0.6 V, the highest level at which the
  ESP32 is sure to stay in reset, until at least 1 ms after EN passes 2.5 V.
- N3: The add-on draws at most 2 mA from any adapter pin in a steady state.
- N4: With one side powered and the other off, at most 4 mA flows through each serial line.
- N5: Serial works at 115200 and 460800 baud, the jig's default log and flash speeds.
- N6: No change to the jig's Go code.

## Design

### Circuit

Each channel has a P-channel MOSFET that decodes the two lines and an N-channel MOSFET that pulls the board's pin to GND.

| | EN channel | IO0 channel |
| --- | --- | --- |
| P-MOSFET (A1SHB) | source DTR, gate RTS | source RTS, gate DTR |
| From its drain to the N-MOSFET's gate | 1 kΩ, then a 1N4148, cathode towards the gate | direct |
| N-MOSFET's gate to GND | 150 kΩ and 100 nF | 100 kΩ |
| N-MOSFET (BSS138) | drain EN, source GND | drain IO0, source GND |

TXD and RXD each have 1 kΩ in series. The add-on has no pull-ups and no capacitor on EN or IO0. It takes its power from the RTS and
DTR lines, so the adapter's VCC pin is not used.

- **Strength.** The supervisor U3 pushes EN up with an estimated 15 mA when EN is held near 0 V. The BSS138 takes that to GND with a
  few ohms. In the usual circuit the current would go into the RTS pin, which is specified for 0.5 V at 2 mA.
- **Delay.** The 100 nF discharges through 150 kΩ until the BSS138 lets go of EN. The simulation in ticket 02 gives 2.0 to 23.4 ms, with
  the BSS138's threshold from 0.8 to 1.5 V, a 5 % capacitor and up to 1 ms between the two USB messages. The short end is before the
  rework: U3 pushes 15 to 30 mA, and a weak BSS138 lets go early. The 1N4148 is needed: without it, the
  P-MOSFET's body diode would empty the capacitor as soon as DTR is asserted.
- **Margin.** The jig and esptool hold IO0 low for at least 50 ms after releasing RTS. After the rework, R7 and C5 on the compute
  board add about 14 ms to the rise of EN. In the worst case EN passes 2.5 V after about 37 ms.
- **Adapter unplugged or idle.** Both lines are at the same level, so both channels are off and the board runs normally.

### Connections

- Adapter side: the 9-pin side row. Used: GND, RXD, RTS, DTR, TXD. The voltage jumper stays on 3.3 V.
- Compute board side: J3 for TX, RX and GND, with the V_BAT position left empty in the plug; pad J6 for EN; pad J2 for IO0.
- The adapter's TXD goes to the board's RXD0, and its RXD to the board's TXD0.

### Rework of the compute board (R12)

**Not done on the existing board: U3 is removed there instead** (Decisions, 2026-12-27). This is the design for a board that keeps U3.

Lift U3's pin 2 off its pad and solder a small Schottky diode between them, cathode to the pin. U3 can still pull EN low when the
battery is low, but no longer lifts EN to V_BAT or works against the jig. R7 then pulls EN up to 3.3 V. The permanent fix belongs to
the next revision, in the compute board's own repo; a note next to U3 on its schematic records it.

### Jig

Used as it is. The bench config entry has chip `esp32` and the FT232R's USB vendor, product and serial number, read from the
adapter when it is plugged in.

## Testing decisions

- Seams: KiCad's electrical rules check for the schematic; the jig's own operations for the finished add-on.
- Prior art: the hardware tests on the Pi already cover 20 resets with their boot mode, and 50 port openings. For the 10 flashes, the
  existing flash test is repeated 10 times. Only these tests run, not the whole suite.
- On the first build, EN and IO0 are measured with an oscilloscope during both kinds of reset (N1, N2). The values above are
  calculated, not measured.
- A passing flash alone does not prove R2: esptool retries up to 7 times and can hide a marginal circuit. The boot mode check in R3
  and R4 has no retries, so it decides.
- Not tested: `make check` cannot show timing faults on RTS and DTR, because its fake board does not model them.

## Out of scope

- A PCB layout or fabrication files
- A power supply for the compute board
- The compute board's next revision
- Other boards and ESP chips
- The full jig runs on this board, and the GPIO wires they need: ticket 17 of `0001-esp32-jig`, which also waits for its ticket 16

## Flagged concerns

- **EN goes above its limit on battery**: Jesus. EN follows V_BAT, up to 4.2 V, and Espressif allows 3.6 V. The add-on cannot fix
  this. Resolved: U3 is removed, so nothing connects V_BAT to EN any more. R7 pulls EN up to 3.3 V.
- **Each reset overloads U3 until the rework**: Jesus. An estimated 15 mA for about 0.1 s, against an absolute maximum of 10 mA. The
  RESET button does the same today. Resolved: U3 is removed.
- **Two intent constraints change**: Jesus. Resolved: the MOSFETs are SOT-23 on breakout boards instead of through-hole, and the
  existing compute board gets a rework that the intent ruled out.
- **The A1SHB marking is not unique to one maker**: Jesus. Assumed: it is an SI2301 with gate, source and drain on pins 1, 2 and 3.
  Because: several SI2301 datasheets list this marking. Confirm: diode test on one part before soldering.
- **The status LED may silence the boot log**: Jesus. GPIO15 decides at reset whether the ROM prints, and the LED on that pin loads
  its weak pull-up. Assumed: the log prints. Confirm: press RESET with a serial terminal open, before building.
- **An oscilloscope is needed for N1 and N2**: Jesus. Assumed: one is available. Confirm: if not, R3 and R4 are the only evidence.
- **The adapter may differ from the product photo**: Jesus. Pin order and signal levels are unconfirmed. Confirm: R9, before the compute
  board is connected.

## Decisions

- MOSFETs that pull to GND: strong enough against U3, and Jesus has the parts. Not taken: the usual two-transistor circuit, which
  probably cannot bring EN below 0.6 V; the same idea with four bipolar transistors, which needs parts to be bought.
- The delay is in the add-on: this keeps the jig unchanged. Not taken: changing both lines in one step in the jig's code.
- Rework first, then the add-on on the board: Jesus's choice on 2026-12-27, changed from add-on first. It keeps EN within its limit and ends U3's
  overload before the first reset through the jig. The cost: if the first test on the board fails, the cause can be either one. The add-on is
  simulated for both states, but on an unmodified board it is not tested.
- U3 is removed from the existing board, not reworked with a diode: Jesus's choice on 2026-12-27. The fix goes into the next revision (v2), a separate
  project. The cost: nothing holds the ESP32 in reset when the supply is low, so this board is for the bench supply, not for a battery. "Bench
  supply or battery" below no longer holds for it.
- A Schottky diode for the rework: it also keeps V_BAT off EN. Not taken: about 1 kΩ in series, which only limits the current. TI's
  example of 47 kΩ does not fit, because with the 10 kΩ pull-up U3 could no longer reset the ESP32.
- Bench supply or battery, up to 4.2 V: Jesus's choice.
- 1 kΩ in series on the serial lines: limits current into whichever side is off, and is still fast enough for 460800 baud.
- The electrical rules check is not part of `make check`: that would require KiCad on every machine that builds the jig.
- R2 is 1 to 25 ms, changed from 5 to 15 ms on 2026-12-22, by Jesus: no part values meet 5 to 15 ms in every corner, because the BSS138's
  threshold and U3's push spread the delay too much. R2 is there so that IO0 is low before the ESP32 starts, and N2 checks that directly. Not
  taken: 5 to 15 ms with 91 kΩ, which only holds after the rework.
- The lower limit of R2 is 1 ms, not 2 ms: with 3.3 V on RTS and DTR and 1 ms between the USB messages the simulation gives 2.0 ms, and with 3.1 V,
  or with 2 ms between them, 1.0 ms. IO0 is low before EN passes 0.6 V in all of these.
- N2 counts from when EN passes 0.6 V, changed from "before EN starts to rise" on 2026-12-22, by Jesus. Before the rework, EN creeps up by about
  50 mV between the two USB messages, while IO0 is still high. That does no harm, because the ESP32 stays in reset below 0.6 V.
