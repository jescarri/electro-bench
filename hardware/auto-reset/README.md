# Auto-reset add-on for the FTDI adapter

A small board between the FT232R adapter and the WROOM-32E compute board. It lets the jig reset and flash the compute board with nobody
pressing its buttons: RTS low pulls EN low, DTR low pulls IO0 low, and both low do nothing.

| File | What it is |
| --- | --- |
| `auto-reset.kicad_sch`, `auto-reset.pdf` | The schematic (KiCad 10), and the same as a PDF |
| `check.sh` | Checks the schematic: electrical rules, and that it is the circuit that was simulated |
| `sim/run.sh` | Simulates the circuit across part tolerances |
| `checks.md` | What was measured on the adapter, the parts and the compute board |

After changing the schematic, run `./check.sh` and write the PDF again:
`kicad-cli sch export pdf -o auto-reset.pdf auto-reset.kicad_sch`. If a part or a value changed, change it in the simulation too (`sim/run.sh`
or `sim/circuit.cir`) and run `sim/run.sh`.
There are no exclusions from the electrical rules check.

## Parts

Part names are those of the schematic. Color bands are for 1 % resistors with five bands. Measure each resistor before soldering it.

### The add-on

| Part | Qty | Value | Package | Marking |
| --- | --- | --- | --- | --- |
| Q1, Q3 | 2 | SI2301, P-channel MOSFET | SOT-23 | `A1SHB` |
| Q2, Q4 | 2 | BSS138, N-channel MOSFET | SOT-23 | `SS` and a date code on onsemi's; other makers differ |
| D1 | 1 | 1N4148 | DO-35, through-hole | `4148`; the band is the cathode (K) |
| C1 | 1 | 100 nF, 50 V, ±5 %, Murata GRM31M7U1H104JA01L (LCSC C415383) | 1206 SMD | None: take it straight from its tape |
| R1, R4, R5 | 3 | 1 kΩ, 1 %, 1/4 W | Axial | Brown, black, black, brown, brown |
| R2 | 1 | 150 kΩ, 1 %, 1/4 W | Axial | Brown, green, black, orange, brown |
| R3 | 1 | 100 kΩ, 1 %, 1/4 W | Axial | Brown, black, black, orange, brown |
| For Q1 to Q4 | 4 | SOT-23 breakout board | 2.54 mm pins | Labels not checked: see step 1 below |
| P1 | 1 | Female header, 9 positions | 2.54 mm | |
| For the adapter | 1 | Male header, 9 pins, soldered into the adapter's side row | 2.54 mm | |
| P2 | 1 | JST XHP-4 housing, for J3 on the compute board | JST XH, 2.50 mm | |
| For P2 | 3 | JST SXH-001T-P0.6 crimp contacts. Three, not four: the V_BAT position stays empty | JST XH | |
| P3, P4 | 2 | Wires to pads J6 and J2 on the compute board | Thin stranded wire | Label them EN and IO0 |
| | 1 | Perfboard and wire | 2.54 mm | |

### The test without the compute board (ticket 04)

| Part | Qty | Value | Package | Marking |
| --- | --- | --- | --- | --- |
| Dummy load, U3's push on EN | 1 | 270 Ω, 1/4 W | Axial | Red, violet, black, black, brown |
| Dummy load, pull-ups on EN and IO0 | 2 | 10 kΩ, 1/4 W | Axial | Brown, black, black, red, brown |
| Dummy load, capacitor on EN | 1 | 1 µF ceramic, 10 V or more | Any | `105` on through-hole parts |

### The rework of the compute board (ticket 06)

| Part | Qty | Value | Package | Marking |
| --- | --- | --- | --- | --- |
| Diode at U3 | 1 | 1N5819HW-7-F, Schottky | SOD-123 | `SL` and a date code; the band is the cathode |

## Wiring

The adapter has a row of 9 holes on each long edge. Use the one that **starts with DCD at the USB end and ends with TXD**; "side row" means that one
everywhere here. Do not use the opposite row (PWREN to GND) or the 6-pin header at the end: they have other signals. Names are as printed.

| P1 pin, from the USB end | Adapter | Goes to | Compute board |
| --- | --- | --- | --- |
| 1 | DCD | Not connected | |
| 2 | RSD (this is DSR) | Not connected | |
| 3 | GND | The add-on's GND, then P2 pin 4 | J3 pin 4, GND |
| 4 | RI (looks like "R1") | Not connected | |
| 5 | RXD | R5 (1 kΩ), then P2 pin 3 | J3 pin 3, TXD0 |
| 6 | VCC | **Not connected** | |
| 7 | RTS | Q1 G and Q3 S | |
| 8 | DTR | Q1 S and Q3 G | |
| 9 | TXD | R4 (1 kΩ), then P2 pin 2 | J3 pin 2, RXD0 |
| | | P2 pin 1: **empty, no contact** | J3 pin 1, V_BAT |
| | | Q2 D, wire P3 | Pad J6 (RST), EN |
| | | Q4 D, wire P4 | Pad J2 (ESP_PROG), IO0 |

Inside the add-on:

| From | To |
| --- | --- |
| Q1 D | R1, then D1's anode (the end without the band) |
| D1's cathode (band) | Q2 G, one end of R2, one end of C1 |
| Q3 D | Q4 G, one end of R3 |
| GND | Q2 S, Q4 S, the other ends of R2, C1 and R3 |

## Building it

1. **Breakout boards.** Seen from above with the marking readable and the single pin at the top, a SOT-23 has G at the bottom left (pin 1), S at the
   bottom right (pin 2) and D at the top (pin 3). This holds for both types. Solder one transistor to each breakout board, then use a
   multimeter to find which header pin goes to which leg, and write G, S and D on the board. Do not trust its printed labels.
2. **Tell the types apart.** Q1 and Q3 are `A1SHB`; Q2 and Q4 are the BSS138. In diode mode, the BSS138 conducts with red on S and black on D,
   the A1SHB with red on D and black on S. First touch G to S on each, so that it is off.
3. **C1** is 3.2 mm long and fits across two neighboring perfboard pads. Place C1, R2 and D1 close to Q2 G.
4. **Adapter.** Solder the male header into the side row, the one from DCD to TXD. Set the voltage jumper to 3.3 V. The header has no key and fits both
   ways round, so mark "USB" next to P1 pin 1 on the add-on. Plugged in backwards, the adapter's RTS would be on the add-on's GND.
5. **P2.** Crimp contacts for positions 2, 3 and 4 only. To find pin 1 on J3, use a multimeter with the board unpowered: pin 4 has continuity
   to GND, and pin 1 to the plus side of the V_BAT connector.
6. **Wires.** Keep all of them under about 20 cm. Solder P3 to J6 and P4 to J2 only after the checks below pass, and hold them with tape or
   glue, because a pull can lift the pads.

## Checks before the compute board is connected

Do these in order, and stop at the first one that is wrong.

1. **Adapter alone, pin order.** Compare the side row with the wiring table, starting at the USB end. The second adapter (serial `A50285BI`)
   has not been checked, so do this for it too.
2. **Adapter alone, plugged into USB, port closed.** Measure TXD, RTS and DTR to GND: each about 3.3 V. **If any reads 5 V, stop** and check the
   voltage jumper. Write RTS and DTR down to 0.01 V: below 3.1 V, the delay on EN can get too short.
3. **Add-on alone, unpowered.** No continuity between any two of GND, RTS, DTR, TXD, RXD, EN and IO0. From P1 pin 9 to P2 pin 2, and from P1 pin 5 to
   P2 pin 3: 1 kΩ each. From P1 pin 3 (GND) to P2 pin 4, Q2 S and Q4 S: continuity.
4. **Add-on alone, unpowered.** P1 pin 6 (VCC) has no continuity to anything on the add-on, and P2 position 1 has no contact in it.
5. **The test with the dummy load** (ticket 04) passes.

Then connect the compute board with everything off. Power it from its V_BAT connector. **With U3 as it was made, at most 3.5 V**: U3 lifts EN
to V_BAT, and the ESP32 allows at most 3.6 V there. With U3 removed, as on Jesus's board, it runs at 3.75 V. Never feed its 3.3 V rail. The add-on does not power the board.

## Rework of U3 on the compute board

**Not done on Jesus's board: U3 is removed there.** That board has no reset at low voltage, so do not run it from a battery. The steps below are for a
board that keeps U3, and have not been tried.

Only after the add-on has passed its tests on the unchanged board (ticket 05). U3 (TPS3839G33, SOT-23) pushes EN up to V_BAT. With a Schottky
diode in its output it can still pull EN low when the battery is low, but no longer push it up. R7 then pulls EN up to 3.3 V.

U3's pins: 1 is GND, 2 is the output to EN, 3 is V_BAT (the single pin).

1. Disconnect the supply, the battery and the add-on.
2. Find pin 2: it has continuity to pad J6. Pin 1 has continuity to GND.
3. Heat pin 2 and lift it off its pad with a fine needle or tweezers. Bend it up only as far as needed, because the leg breaks easily.
4. Check that pin 2 no longer has continuity to J6.
5. Solder the 1N5819HW-7-F between them: **band (cathode) to the lifted pin**, the other end (anode) to the pad.
6. Check in diode mode: red on J6 and black on U3 pin 2 reads about 0.2 to 0.3 V. The other way round it reads higher or open, because
   U3 itself is in the path.
7. Check that pin 2 touches neither pin 1 nor the pad, and fix the diode in place with a drop of glue.

It must be a Schottky. A 1N4148 or a Zener drops 0.5 to 0.7 V, too close to the 0.6 V below which EN has to go.
