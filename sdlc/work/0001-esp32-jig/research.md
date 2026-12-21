# ESP32 development jig: research

Researched 2026-12-21. Background for the spec. Where it differs from `intent.md`, the intent wins. "Read in source" means checked
in a clone of the repo; nothing was run on hardware.

## Idea

A Go service on a Raspberry Pi (WiFi + Bluetooth) that bridges the agent harness and the physical world.

Round 1: program, reset and read an ESP32 over an FTDI interface; present a WiFi access point; join the
ESP32's own WiFi; present BLE endpoints and connect to the ESP32's; drive and read the Pi's GPIO to mimic button
presses and sensors; offer an MQTT broker the ESP32 and the agent can both reach.

Requirement: the agent may run on a different host from the jig, so the jig accepts an upload of the compiled
firmware and programs the board from it.

Designed for, not built in round 1: PPK2, benchctl instruments, Bluetooth and other layer 1-2 sniffers, radios.

## Decided (Jesus, 2026-12-21)

- Raspberry Pi 4 Model B. All control traffic goes over Ethernet, never WiFi.
- WiFi is a test instrument only. It is either an access point (the ESP32 joins it) or a client (the Pi joins the
  ESP32 to configure it), never both. No second adapter is needed.
- The agent can configure the WiFi, including giving the ESP32 network access when a test needs it.
- GPIO control from the jig is important: button presses and sensor signals into the ESP32's pins.
- Any ESP chip. The FTDI adapter has both DTR and RTS.
- GPIO is digital only for now: 0 V or 3.3 V, probably driving MOSFETs. Analog and I2C are later.
- MQTT: enabling it brings up the access point and a mosquitto broker reachable from both the ESP32's WiFi and the
  Ethernet side, so the agent can validate MQTT connectivity.
- No BLE pairing: the Varia RTL515 does not need it (confirmed by Jesus), and nothing else does yet.
- One board. The API still carries a board ID.
- API access uses a token.

## Reference: SensorsIot/Embedded-AI-Harness (MIT, Python)

Worth copying:

- Slot identity comes from the USB path, never `/dev/ttyUSB0`.
- Serial is recorded all the time, so the boot log exists before anyone asks for it.
- Leases with expiry; a refusal names the holder. A bench reset is the first call of every run.
- A test-partner ESP32 image, so the bench can be tested without a product's firmware.

Weaknesses to design out:

- `pi/portal.py` is 6,094 lines, and its own docs call it a monolith. Instruments are hard-wired in.
- MCP tools are maintained separately from the HTTP API and have fallen behind it.
- The API has no authentication.
- BLE is scan, connect and write only: no notifications, no GATT server, one connection.
- One WiFi radio, so it cannot be an access point and a client of the ESP32 at once.
- Classic ESP32 boards behind a USB-serial bridge do not reset reliably over RFC2217 (`0x13` wrong boot mode).
  They added local flashing on the Pi for this.
- Several v1.0 bugs were the bench reporting its own failure as a fact about the device, e.g. a scan that
  could not run returned `ok: true, networks: []`.

## benchctl

- Pure Go, ports and adapters, JSON output, distinct exit codes, per-instrument file lock, output limits,
  `safe` switches every output off. Good model for the jig's drivers.
- Everything is under `internal/`, so the jig cannot import it today. Either run the binary or move
  the ports and drivers to a public package.
- `raw`, `script` and raw plan steps bypass the output limits.
- No LICENSE file.

## Go building blocks

| Need | Candidate | Finding |
| --- | --- | --- |
| Flash | Espressif's `esptool`, run on the Pi as a separate process | Decided. Official, and gets new chips first. Pin the version. Ships a standalone Linux ARM64 build, so the Pi needs no Python setup. GPL-2.0, but running it as a program does not affect the jig's licence. |
| Reset | Our own Go code toggling DTR and RTS | No need to start esptool just to reset the board. |
| Serial | `go.bug.st/serial` v1.8.0 | Asserts DTR and RTS on open unless `InitialStatusBits` is set, which can reset the board. |
| BLE | `tinygo.org/x/bluetooth` v0.17.0, BSD | Read in source. On Linux (BlueZ over D-Bus): scan, connect, read, write, notify, advertise, GATT server. Pairing is not implemented on Linux and its security levels are ignored there. |
| MCP (later) | `modelcontextprotocol/go-sdk` v1.7.0 | Official SDK, stable. |
| WiFi | hostapd, dnsmasq, wpa_supplicant as managed processes | What the reference uses. NetworkManager must be told to leave the interface alone. |
| GPIO | `warthog618/go-gpiocdev`, MIT | Uses the kernel's GPIO character device: edge events, debounce, open-drain, pulls. |
| PPK2 (later) | `bearsh/ppk2-go` | GPL-2.0. Compiling it in would put the jig under the GPL when distributed; a separate process is the usual way round. |

Flashing sequence: the serial recorder lets go of the port, esptool writes and verifies with `--after no-reset`, the
recorder takes the port back, then the jig resets the board. That way the boot log is captured from the first line.
Keep esptool behind the `Flasher` capability. Alternative:
`tinygo.org/x/espflasher` (Go, BSD-3). It supports every board listed below and would run inside the jig, but it dates
from February 2026, has had several flash and reset fixes this autumn, and has an open report (#43) of a crash when flashing a
data partition.

Boards Jesus uses, all to be supported:

- **ESP8266:** bare module, D1 Mini, NodeMCU. No Bluetooth. Its boot ROM prints at 74,880 baud, so the serial recorder
  must be able to change speed.
- **ESP32:** D1 Mini ESP32, NodeMCU ESP32-S, WROOM-32E and 32D modules, TTGO T-Beam (LoRa).
- **ESP32-C3:** DevKitM-1, HT-CT62 (LoRa). **ESP32-S3:** DevKitC. Bluetooth is LE only on both.
- Bare modules need EN and IO0 wired to the FTDI adapter's auto-reset circuit. Dev boards have their own USB chip; do not let it
  and the FTDI drive the same RX pin.

RFC2217 in Go: found no established library. Needed only if external tools (esptool, `idf.py`) must reach the board.

## Hardware constraints

- Onboard radio: one mode at a time avoids the AP + client firmware crash reported in raspberrypi/linux #7092
  (Pi 5, kernel 6.12). Sniffing with it needs patched nexmon firmware, so a later sniffer gets its own adapter.
- GPIO is 3.3 V on both sides, so pins can connect directly with a common ground. A series resistor protects both
  if the two ends ever drive against each other.
- The Pi has no analog output. Analog sensors need a DAC, or the bench function generator through benchctl.
- Linux does not give exact pin timing. Fine for buttons and slow signals; fast protocols need hardware help.
- Acting as an I2C sensor is harder than toggling a pin: the Pi would have to be an I2C target. The BCM2711 has
  hardware for it, but Linux support is unverified. A small microcontroller as a later driver may be simpler.
- FTDI: auto-reset needs both DTR and RTS wired to EN and IO0. Some FTDI breakouts expose only DTR.
  An FT2232H would also give JTAG.
- PPK2: the DUT must not also be powered from the FTDI or USB, and UART lines can back-power a board that is
  switched off. Either one corrupts current readings.

## Proposed shape

One Go daemon on the Pi, with a small core and drivers around it.

- **Core:** resource inventory, leases, event timeline, artifact store (firmware, logs, captures), bench reset.
- **Capabilities, not devices:** `Flasher`, `Resetter`, `Console`, `AccessPoint`, `Station`, `BLECentral`,
  `BLEPeripheral`; later `PowerMeter`, `Capture`, `Instrument`. A driver declares which it provides.
- **Remote by default:** the agent needs only network access to the jig: no shared disk, no SSH, no local USB.
- **Firmware upload, then flash, as two steps:** upload a bundle (images, their flash offsets, target chip, and
  optionally the ELF for decoding crashes) and get back an ID derived from its hash; flash by that ID.
  Re-flashing needs no second upload, and every test result can name the exact firmware it ran.
  ESP-IDF's `flasher_args.json` already lists offsets and chip. Refuse a bundle built for another chip.
- **Binaries travel over plain HTTP or the CLI, not inside MCP tool arguments,** which would push them through
  the model's context. Later MCP tools would take the bundle ID. Captures and logs come back the same way.
- **Flashing is a job:** it returns an ID with progress, and a dropped connection does not abort a flash.
- **WiFi is one state machine:** `off`, `access point` or `client`. The agent sets SSID, security, channel and
  addressing. In access point mode, internet access through Ethernet is a switch, off unless the test asks for it,
  so offline behaviour can be tested too. The ESP32 must not reach the jig's own API unless allowed.
- **MQTT is a service on top of the access point:** enabling it starts the access point if needed, then mosquitto
  with one listener per side. Mosquitto 2 accepts only local clients until listeners are configured. Separate
  credentials for the ESP32 and the agent; the Ethernet side is never anonymous. It fails with a clear error if WiFi
  is in client mode, instead of silently switching. The jig also subscribes to everything and puts messages on the
  timeline, so "published 300 ms after joining WiFi" is testable. Stopping the broker mid-test checks reconnection.
  The broker works without internet access. TLS is a later option.
- **GPIO by name, not number:** the bench config maps "boot button" or "door sensor" to a pin, direction and idle
  state. Actions: press for N ms, set, pulse, PWM, play a timed sequence, wait for an edge. Each line is
  either open-drain (a direct button: pull low or let go) or push-pull (a MOSFET gate or a digital sensor). A MOSFET
  gate needs a pull resistor so it stays off while the Pi boots. Unlisted pins are refused. Bench reset and a lost lease release every pin.
- **BLE profiles are data:** a file describes services, characteristics, security and a timed script of
  notifications. A recording of a real device has the same format, so capture and replay are one feature.
- **Two driver homes, one contract:** compiled in for round 1; a separate process later, for GPL code,
  Python-only vendor tools and anything that may hang.
- **One operation registry:** HTTP and CLI are generated from it, and MCP can be added later the same way.
- **One timeline:** serial lines, resets, WiFi joins, BLE events and later current samples share a clock.
  This is the main gain over the reference: "current rose 80 mA 12 ms after the WiFi join" becomes a query.
- **The jig reports, the agent judges:** each action returns either what was observed, or why the jig could not do it.
  Never report a jig failure as a fact about the board.
- **High-rate data is a file, not an API response:** PPK2 and sniffer captures go to the artifact store.

Prior art: labgrid splits resources, drivers and places, and has reservations. Python; worth borrowing the model.

## Later work

Everything known about later features, including the Varia protocol and captures, is in `todo/docs/`.

## Open questions

See `intent.md`. For later: should the jig run the benchctl binary, or should benchctl publish its packages?
