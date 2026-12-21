# Nordic PPK2 power profiler

Goal: measure the ESP32's current on the same timeline as serial, WiFi, MQTT and BLE events.
Not tested on hardware; protocol facts were read in the source of `bearsh/ppk2-go`.

## Protocol

USB serial port. Linux shows the product name as `PPK2` or `nRF Connect USB CDC ACM`; a PPK2 can expose more than one port.
Commands are raw bytes with no reply, except the metadata request.

| Command | Bytes |
| --- | --- |
| Start / stop measuring | `06` / `07` |
| DUT power on / off | `0c 01` / `0c 00` |
| Ammeter mode / source mode | `11 01` / `11 02` |
| Set voltage | `0d hi lo` |
| Read calibration (text, ends with `END`) | `19` |
| Reset | `20` |

Voltage: 800 to 5000 mV. `v = mV - 800 + 32`, `hi = 3 + v / 256`, `lo = v % 256`.

Each sample is a 32-bit little-endian word: bits 0-13 ADC value, 14-16 measuring range, 18-23 counter,
24-31 the eight logic inputs. Use the counter to detect lost samples. Turning the ADC value into current needs the
per-range calibration read with `19`, plus filtering when the range changes.

The device samples at 100,000 per second (from general knowledge, check the user guide), so about 400 kB/s. Write to a
file and return summaries: average, peak, charge between two events.

## Design points

- **The logic inputs are the sync signal.** Wire a Pi GPIO to one of them, toggle it, and the samples line up with the
  jig's timeline without relying on USB timing.
- **One power source.** In source mode, the ESP32 must not also get power from USB or the FTDI adapter.
- **Back-powering.** With the DUT off, the FTDI's TX line and any Pi GPIO held high can still feed the ESP32 through its
  pins. Release them before measuring sleep current.
- **Voltage limit.** Source mode reaches 5 V. The bench config needs a maximum, 3.3 V by default, checked before output.
- Bench reset and a lost lease turn DUT power off.

## Open

- **Licence:** `ppk2-go` and the Python library it came from are GPL-2.0. Run it as a separate driver process, or write
  our own driver. Get a view on the second before starting, since the known protocol comes from that code.
- Which way is the board powered: 3.3 V pin or battery input? The regulator and USB chip on a dev board add their own current.
