# Spec 0001-esp32-jig: ESP32 development jig

Intent: ./intent.md
Risk: high  (new network API with token authentication, on a service that controls the Pi's network, radios and pins)

## Problem

An agent can build ESP32 firmware but cannot find out whether it works on a real board. Each flash, reset, button press,
WiFi setup and log read needs a person at the bench.

## Solution

A jig: a Go service on a Raspberry Pi 4, wired to one board, that does over the network what a person at the bench would do.
The agent uses it through a command-line tool on its own machine, with JSON output and a skill that explains how. The jig
says what it did and what it observed, or why it could not act. The agent judges the firmware.

## Terms

- **Jig**: the service on the Pi. **Board**: the ESP32 being tested. **CLI**: the command-line tool on the agent's machine.
- **Bundle**: one uploaded firmware build: images, their flash offsets and the target chip.
- **Operation**: one action the jig offers, defined once and used by HTTP, the CLI and later MCP.
- **Driver**: code that provides operations for one kind of instrument.
- **Bench config**: the file on the Pi that describes the board and its wiring.
- **Run**: a period in which one client holds the jig. **Timeline**: the ordered events of a run.
- **Safe state**: WiFi, broker and BLE off, and every GPIO line of the connected board at its configured idle state. Without a known board, the
  pins are released.

## User stories

1. As an agent, I want to upload a build and flash it, so that my change runs on real hardware.
2. As an agent, I want the serial log from the first boot line, so that I can see how the firmware started.
3. As an agent, I want to give the board a WiFi network, with or without internet, so that I can test its connectivity.
4. As an agent, I want to join the board's own WiFi and use its web interface, so that I can configure it.
5. As an agent, I want an MQTT broker shared with the board, so that I can check what it publishes and send it commands.
6. As an agent, I want to press buttons, simulate digital sensors and read outputs, so that I can test physical behaviour.
7. As an agent, I want to be a BLE device for the board, or connect to the board's services, so that I can test both BLE roles.
8. As an agent, I want jig failures kept apart from what the board did, so that I never blame firmware for a bench fault.
9. As an agent new to the jig, I want documentation and a skill that suffice alone, so that I need no help from a person.
10. As Jesus, I want the same commands by hand, and a saved record of each run, so that I can check what an agent did.
11. As Jesus, I want only token holders to use the jig, so that nothing else on the network can drive the bench.
12. As Jesus, I want to add an instrument without changing the core, so that the jig grows without becoming a monolith.

## Requirements

### Functional

**Firmware**

- R1: The CLI turns the build output of a PlatformIO, ESP-IDF or Arduino project into a bundle and uploads it. The jig accepts
  one bundle format only. (1)
- R2: Upload returns a bundle ID derived from the content. Uploading the same build again returns the same ID. (1)
- R3: Flashing by bundle ID writes and verifies the images, then resets the board. It can erase the whole flash first. (1)
- R4: Flashing is refused before anything is written if the bundle's chip is not the connected chip, or its images overlap or do
  not fit in the flash. (1, 8)
- R5: Flashing is a job with an ID and progress. It continues if the client disconnects, and its result can be fetched later. (1)

**Reset and serial**

- R6: The jig can reset the board into its firmware or into its bootloader. (1)
- R7: Serial output is recorded whenever the jig has the port open. After a reset or flash, the log includes the first line the
  boot ROM prints. (2)
- R8: Serial output can be read from any earlier position, followed live, and waited on until a pattern appears or a time limit
  passes. A time limit passing is an observation, not a jig error. (2, 8)
- R9: The agent can write to the board's serial input and change the baud rate. (2)

**WiFi**

- R10: WiFi is always in one of three modes: off, access point or client. A request that conflicts with the current mode is
  refused and names that mode; the jig never switches silently. (3, 4)
- R11: In access point mode the agent sets SSID, password and channel. The jig hands out addresses and reports each device
  joining and leaving. (3)
- R12: Internet access for the access point is a switch, off by default, changeable without restarting the access point. (3)
- R13: In client mode the jig scans, joins a network by SSID and password, and reports the address it was given. (4)
- R14: The agent can send HTTP requests to the board through the jig, in either WiFi mode, and gets status, headers and body. (3, 4)
- R15: Devices on the test WiFi reach only DHCP, DNS and the MQTT broker on the Pi, never the jig's API or a proxy
  in front of it. With internet access on, private addresses on the Ethernet side stay blocked. (3, 11)

- R34: The jig offers a web proxy, protected by the token, that reaches only devices on the test WiFi. A browser on the agent's machine,
  such as headless Chromium run by Playwright, can use the board's pages through it, including WebSockets. Each request or connection
  is on the timeline. The proxy works only for the client holding the jig. (3, 4, 11)

**MQTT**

- R16: Starting the broker requires access point mode. The board and the agent connect with separate credentials; anonymous
  clients are refused on both sides. (5)
- R17: The agent can publish and subscribe through the CLI without another MQTT client. Every message, and every client
  connecting and disconnecting, is on the timeline. (5)
- R18: The broker can be stopped and started during a run, so that reconnection can be tested. (5)

**GPIO**

- R19: Lines are used by name. The bench config sets each name's pin, direction, drive (open-drain or push-pull), pull, active
  level and idle state. Any other pin is refused. (6)
- R20: The agent can set a line, press it for a given time, play a timed sequence, read it, and wait for an edge. (6)

**Bluetooth LE**

- R21: As a device: the jig advertises services and characteristics described in a profile the agent uploads, accepts the board's
  connection, serves reads, records writes, and sends notifications on request or on a timed script. (7)
- R22: As a client: the jig scans, connects, lists services, reads, writes and subscribes to notifications. (7)
- R35: WiFi and Bluetooth LE are never in use at the same time, because the Pi 4's WiFi and Bluetooth share one radio. While WiFi is
  in access point or client mode, or scanning, a Bluetooth LE scan, connection or device role is refused, and the refusal names the
  WiFi mode and how to turn it off, or for a scan that it ends by itself. While a Bluetooth LE role is active or a scan runs, starting either WiFi mode or a WiFi scan is
  refused the same way. The jig never switches one off to start the other. The broker needs the access point (R16), so it excludes
  Bluetooth LE too. With a Bluetooth adapter that has its own radio, set on the Pi, the rule no longer applies. (3, 4, 5, 7, 8)

**Runs and results**

- R23: One client holds the jig at a time. Changing anything needs the hold; a refusal names the holder and when it expires. Any
  operation by the holder renews the hold, including one still running. It expires after a configured idle time (default 10
  minutes) and nobody can take it over sooner. (8, 10)
- R24: The jig goes to the safe state when a run starts, ends or expires, and when the service starts or stops. (6, 8)
- R25: Every operation and observation goes on one timeline with one clock, except that at most 100 GPIO edges a second do;
  the timeline says how many it left out. The run's record (timeline, serial log and bundle IDs)
  is saved and can be downloaded after the run ends. (10)
- R26: Every response is either an observation or a jig error with a stable code and a reason. "Nothing found" is reported only when
  the search ran. (8)
- R27: A health operation reports whether each part of the jig is usable, and why not. (8)

**Interface**

- R28: Every operation is available in the CLI with JSON output. Exit codes separate success, usage error, jig error, jig
  unreachable and refused. (8, 10)
- R29: Operations are defined once. HTTP routes, CLI commands and reference documentation come from that definition. (12)
- R30: Tokens have names, are created and revoked on the Pi, and all give the same rights. Every request needs a valid token,
  including health and documentation. A missing or wrong token gets a refusal that reveals nothing about the jig. (11)
- R31: A sample driver for a new kind of instrument adds its operations, visible in HTTP and the CLI, without a change to the
  core. (12)
- R32: A skill and an upload guide take an agent from an unknown project to a flashed board and its boot log. (9)

**Installation**

- R33: One documented install step takes the Pi from its current state to a running jig: programs installed, radios unblocked, WiFi
  country set, first token created. Repeating it is safe. (10)

### Non-functional

- N1: The jig keeps the board free of unwanted resets: opening the serial port or restarting the service does not reset it.
- N2: Timeline timestamps have 1 ms resolution. GPIO presses and sequence steps of 20 ms or more are within 10 ms of the request.
  Linux gives no hard guarantee, so the actual time is always reported.
- N3: No serial bytes are lost at 921,600 baud during a 10-minute run in which the board sends at a quarter of what the line carries
  (about 23 KB/s), once with WiFi and MQTT active and once with Bluetooth LE active (R35).
- N4: Flashing a 1 MB image at 460,800 baud finishes within 60 seconds.
- N5: The API's listen address is configurable and defaults to the Ethernet interface only. It works unchanged behind a reverse proxy
  that adds HTTPS, including live streams and uploads, and the CLI accepts `https://` addresses.
- N6: Tokens are stored hashed on the Pi. Tokens and WiFi and MQTT passwords never appear in logs or run records.
- N7: Old bundles and runs are deleted, oldest first, above a configured disk limit (default 5 GB). A full disk is a jig error.
- N8: The service starts on boot and recovers when the board is unplugged and plugged back in, without a restart.
- N9: Adding an ESP8266, ESP32-C3 or ESP32-S3 board is a bench config change. The jig reports what the chip lacks, such as
  Bluetooth on an ESP8266.
- N10: Input from the network never reaches a shell, and an uploaded archive cannot write outside its own folder. Uploads above a
  configured size (default 64 MB) are refused.

## Design

### Parts

- **Core**: the operation registry, the hold on the jig, the timeline, the bundle and run store, and jobs. It knows no
  instruments.
- **Drivers**: board (flash, reset, serial), WiFi, MQTT, GPIO, BLE. A driver has a name, a health check, a way to reach its safe
  state and a list of operations. It writes to the timeline through the core. MQTT asks for access point mode through a capability
  the WiFi driver offers, not by knowing that driver.
- **HTTP API**: generated from the registry, with token checking in front of every route.
- **CLI**: converts builds to bundles and calls the API. It reads the list of operations from the jig, so a new driver needs no
  new CLI.
- **Web proxy**: part of the WiFi driver. It accepts a standard browser proxy login with the token as password, and refuses any
  destination outside the test WiFi's current network.
- **Skill and guides**: the workflow by hand, the operation reference generated.

### Operation

Name, one-line description, input schema, output schema, whether it needs the hold, and whether it runs as a job.

### Result

    {"ok": true,  "observed": {...}, "at": "<time>", "run": "<id>"}
    {"ok": false, "error": {"code": "board_not_connected", "reason": "...", "retryable": true}}

### Bundle

An archive holding the images and a manifest: format version, target chip, flash mode, frequency and size, and for each image its
offset, length and SHA-256. The CLI takes offsets from what each build tool reports, never from built-in guesses, because the
bootloader offset differs between chips.

### Flash sequence

1. The recorder releases the serial port.
2. esptool checks the chip, writes and verifies, and leaves the board in its bootloader.
3. The recorder takes the port back.
4. The jig resets the board, so the first boot line is recorded.

If a step fails, the port still goes back to the recorder.

### External programs

esptool, hostapd, dnsmasq, wpa_supplicant and mosquitto run as child processes that the jig starts, watches and stops. Bluetooth
goes through BlueZ. NetworkManager must leave the WiFi interface alone. esptool's version is pinned (5.7.0 today).

### Board ID

Every board operation carries a board ID, defaulting to the connected board, so more boards later do not change the API. The bench
config lists each known board with its USB identity, chip and GPIO lines, so swapping the D1 Mini for the bare module needs no edit.
Two known boards connected at once is a jig error that names both.

## Testing decisions

- **Main seam: the HTTP API.** Tests start the service with fake drivers and call it as the CLI does: results against errors, hold
  and expiry, safe state, tokens, timeline, job survival.
- **CLI seam:** run the CLI against that service. Bundles are checked with saved build output from all three build tools.
- **Driver seam:** each driver has a fake for the outside program or device: a pseudo-terminal for serial, a stub esptool, the
  kernel's simulated GPIO chip, a real mosquitto on localhost.
- **Hardware suite:** the full run from the intent, on both boards, with a test firmware kept in this repo. Separate from
  `make check`, because it needs the bench.
- **Skill:** a fresh agent with only the documentation flashes a project it has not seen; kept as an eval.
- Prior art: none in this repo.
- Not tested automatically: radio range and throughput, and ESP8266, C3 and S3 boards on hardware.

## Out of scope

- MCP server; more than one board at a time; ESP8266, ESP32-C3 and ESP32-S3 proven on hardware
- Bluetooth pairing; Garmin Varia features
- PPK2, benchctl, sniffers, LoRa and other radios; analog and I2C simulation
- Deciding whether a firmware test passed
- Raw serial port access over the network for other tools
- A browser or Playwright scripts running on the Pi; general TCP forwarding to the board
- PWM and signals faster than N2 allows: Linux cannot time them
- Cutting power to the board: the jig resets it but cannot power-cycle it
- Decoding crash addresses: the agent has the ELF file and the tools on its own machine
- MQTT over TLS
- WiFi and Bluetooth LE at the same time (R35): needs a separate Bluetooth adapter on the Pi, kept as an idea in
  `sdlc/inbox/bluetooth-dongle.md`
- HTTPS in the jig itself: Jesus will add Caddy with Let's Encrypt certificates later

## Flagged concerns

- Traffic is not encrypted at first: Jesus. Resolved: accepted on the home network. Until Caddy is in place, anyone who can capture
  Ethernet traffic could read the token.
- Pi setup: Jesus. Resolved: the Pi runs 64-bit Debian 13 with glibc 2.41, so esptool's 64-bit build (needs 2.17) fits. Both radios
  are soft-blocked, no WiFi country is set, and hostapd, dnsmasq and mosquitto are not installed. Installing the jig must handle
  all of these (R33).
- The service runs as root: Jesus. Resolved: accepted. A flaw in the API would expose the whole Pi, so uploads are never executed on
  the Pi, archive paths are checked, and child programs never get their arguments through a shell (N10).
- Bluetooth and WiFi share one radio chip, so using both at once may slow either: Jesus. Resolved (2026-12-22): measured in ticket 14,
  connecting over Bluetooth LE with the jig's access point on and the board on it failed in 33 of 33 tries, and with no WiFi in 1 of 6.
  WiFi and Bluetooth LE are therefore exclusive (R35). A test of firmware that uses both at once is not possible on this jig until it
  has a separate Bluetooth adapter.
- Auto-reset circuit for the bare WROOM-32E is not built yet: Jesus. Assumed: work starts on the D1 Mini. Because: it has its own
  circuit. The full run on the bare module waits for the circuit. Confirm: Jesus.
- Timing and speed limits N2 to N4 are not measured yet: Jesus. Assumed: reachable on a Pi 4. Because: they are well within what
  the hardware normally does. Confirm: Jesus, from the first hardware results; missing one means changing the spec.
  Measured in ticket 14 (2026-12-22): N4 is met, 1 MB in about 36 s. N3 as first written, with the line full for 10 minutes, was missed:
  12 or 13 lines lost a few times in 10 minutes, most likely the USB adapter's 576-byte buffer overflowing during a pause in the Pi's USB
  polling, with no flow control on the D1 Mini. At a quarter and at half of the line nothing was lost.
- N3's pace is a quarter of the line: Jesus. Assumed: 25 %. Because: Jesus asked not to push the Pi and the board, which are low-power
  devices, and 25 % (23 KB/s) is far above what firmware logs; 50 % also held but left less margin. Confirm: Jesus, on this MR.

## Decisions

- Drivers are compiled in and registered in one list (Jesus): simplest contract, and a bridge to external processes can be added later
  as just another driver. Not taken: separate processes now, or both.
- No raw serial port over the network (Jesus): the jig is the port's only owner, so the boot log is never lost, and classic ESP32
  boards are reported to reset unreliably over RFC2217. Not taken: a plain TCP stream, or RFC2217.
- Plain HTTP, with Caddy in front later (Jesus): no certificate work in the jig. Not taken: a pinned self-made certificate, or SSH
  tunnels.
- The agent reaches the board's web pages with single requests or its own browser through the jig's proxy (Jesus): full Playwright
  features, with no agent code running on the Pi. Not taken: Chromium on the Pi, with fixed actions or uploaded scripts.
- The service runs as root (Jesus): simplest, and nothing fails for lack of permission. Not taken: a dedicated user with few rights.
- No takeover of a held jig (Jesus): a client waits for release or expiry, or Jesus restarts the service on the Pi. Not taken: admin
  tokens, or a force flag.
- The CLI reads its operations from the jig: a new driver needs no CLI release. Not taken: compiling the list into the CLI.
- WiFi and Bluetooth LE are exclusive for now (Jesus, 2026-12-22): the shared radio of the Pi 4 makes Bluetooth LE connections fail
  while the access point runs. A refusal names what holds the radio, as R10 does for WiFi modes. Not taken: switching one off
  silently, or allowing both and reporting failures as board faults. A dedicated Bluetooth adapter comes later.
- N3 is measured at a quarter of the line, not with the line full (Jesus, 2026-12-22): the board and the Pi are low-power devices and
  tests should not push them; a full line for 10 minutes is not a use the jig is for. Not taken: hardware flow control, which the
  D1 Mini's wiring does not offer.
- Changing the bench config needs access to the Pi: it describes physical wiring, and a wrong direction can damage a board. Not
  taken: editing it through the API.
