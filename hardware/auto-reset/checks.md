# Checks on the adapter, the parts and the compute board

Readings taken before the schematic is drawn (ticket 01 of `0002-auto-reset-adapter`). "Pending" means not measured yet.

| # | Check | How | Expected (spec) | Reading | Match |
| --- | --- | --- | --- | --- | --- |
| 1 | Pin order of the adapter's side row, from the USB end | Read from the adapter in hand | DCD, RSD, GND, RI, RXD, VCC, RTS, DTR, TXD | DCD, RSD, GND, R1, RXD, VCC, RTS, DTR, TXD, read by Jesus on 2026-12-22. "R1" is how the label for RI looks | Yes |
| 2 | Idle level of TXD, RTS and DTR | Multimeter to GND, jumper on 3.3 V, port closed, nothing connected | About 3.3 V each, not 5 V | 3.3 V on TXD, RTS, DTR and VCC, reported by Jesus on 2026-12-22 as "3.3v across the board", without separate figures | Yes |
| 3 | USB vendor, product and serial number | Read from Linux with the adapter plugged in | FT232R, usually `0403:6001`, with a serial number | `0403:6001`, serial `A5069RR4`, "FTDI FT232R USB UART", revision 6.00, read on the development machine on 2026-12-22 | Yes |
| 4 | A1SHB type and pinout, breakout board labels | SI2301 datasheet; no diode test, by Jesus's decision | P-channel, gate 1, source 2, drain 3 | A1SHB is the SOT-23 marking of an SI2301-type P-channel MOSFET (SI2301DS, HM2301B), identified by Jesus on 2026-12-22; the maker is not known. [Vishay's Si2301DS datasheet](https://docs.rs-online.com/c46d/0900766b8001d684.pdf) (marking "A1") gives P-channel, gate 1, source 2, drain 3. Breakout board labels: not read. The schematic names the pins G, S and D instead, by Jesus's decision | Yes, from the datasheet |
| 5 | 100 nF capacitors | Jesus's inventory, 2026-12-22; maker from the LCSC page of C415383 | Maker and tolerance known | To use: Murata GRM31M7U1H104JA01L (LCSC C415383), 50 V, U2J, ±5 %, 1206 SMD, 12 in stock. Also there: KEMET C1812C104J5JAUTO, ±5 %, 1812 SMD, 8 in stock; K104K15X7RF5TH5, 50 V, X7R, ±10 %, through-hole, 20 in stock, maker not looked up | Yes |
| 6 | First boot line of the compute board | RESET pressed by hand, terminal at 115200 baud, V_BAT at 3.5 V | ROM banner with the boot mode | `ets Jul 29 2019 12:21:46`, then `rst:0x1 (POWERON_RESET),boot:0x13 (SPI_FAST_FLASH_BOOT)`, on both resets in a log Jesus captured and pasted on 2026-12-22. Board at 3.5 V from an external bench supply, restarted with the RESET button, as confirmed by Jesus. The same kind of supply will power the board on the jig | Yes |

The product photo is `ftdi-adapter.avif`. Its side row has the order the spec gives.

When the adapter was plugged in, the kernel logged `ftdi_sio ttyUSB0: Unable to read latency timer: -32`. It still attached as `/dev/ttyUSB0`. Its cause was
not investigated.

A second FT232R adapter, serial `A50285BI`, was also plugged in that day. Its pin order and levels were not checked separately, so check them
before using it with the add-on. The jig will accept either adapter, because ticket 05 leaves the serial number out of the bench config (`plan.md`, Deviations).

The board prints the ROM's boot output although its status LED is on GPIO15, the pin that can silence it. An attempt to record it on the
development machine with the second adapter received nothing; the cause was not found, and the log above came from Jesus's own setup.
