# 0001-esp32-jig: ESP32 development jig

Source: idea (research in [research.md](research.md))
Originator: Jesus Carrillo
Date: 2026-12-21

## Problem

An agent can write and compile ESP32 firmware, but it cannot put it on a board, watch it boot, or interact with it.
Jesus has to be at the bench to flash, reset, press buttons, set up WiFi and read the serial log, so the agent never
finds out by itself whether its change works on real hardware.

Evidence: Jesus asked for this after seeing the SensorsIot Embedded-AI-Harness, which solves part of it. That bench is hard
to extend, has no authentication, and has limited Bluetooth. Jesus wants something more powerful and modular.

## Proposed outcome

An agent on another machine can do everything a person at the bench would do to an ESP32, over the network, through a
jig running on a Raspberry Pi:

- upload compiled firmware, flash it and reset the board
- read the serial output, including the boot log from its first line
- give the board a WiFi network to join, with or without internet access, or join the board's own WiFi to configure it
- offer an MQTT broker that both the board and the agent can reach
- press buttons and simulate digital sensors through the Pi's GPIO, and read the board's outputs
- act as a Bluetooth LE device the board connects to, or connect to the board's own Bluetooth LE services

The jig acts and reports what happened, or says why it could not act. The agent decides what to test and whether it passed.

## Success criteria

- An agent on a different machine completes one full run that uses every action above, on both a bare ESP32-WROOM-32E and
  an ESP32 D1 Mini, with nobody touching the bench. The run's saved record shows each step.
- Firmware built with PlatformIO, ESP-IDF and the Arduino tools can each be uploaded and flashed. PlatformIO is used in the full
  run; the other two each flash a sample project that boots.
- An agent given only the jig's documentation and skill, with no other help, uploads and flashes a project it has not seen.
- Every action is available from the command line with JSON output.
- Requests without a valid token are refused.
- When the jig cannot carry out an action (for example, the board is unplugged), it reports a jig error and the reason, never an
  empty or successful result.
- Loading a sample driver for a new kind of instrument needs no change to the jig's core.

## Affected users

- Agents: they can test firmware on real hardware without a person.
- Jesus: no longer needed at the bench for each test; can run the same commands by hand.

## Affected systems

- Jig service on the Raspberry Pi: new
- Jig command-line tool on the agent's machine: new
- Agent skill and upload documentation: new
- Raspberry Pi WiFi, Bluetooth, GPIO and USB serial: controlled by the jig
- ESP32 projects such as the radar logger: used through their build output, not changed

## Constraints

- Raspberry Pi 4 Model B. The service is written in Go.
- All control traffic uses Ethernet. WiFi is only a test instrument, and is either an access point or a client, never both.
- The agent may run on another machine, with only network access to the jig.
- Firmware is uploaded with the command-line tool, not passed through an agent's context.
- Flashing uses Espressif's esptool, running on the Pi.
- GPIO is digital only, 0 V or 3.3 V.
- The design must allow for ESP8266, ESP32-C3 and ESP32-S3 boards, and for later instruments.
- Every action is defined once, so an MCP server can be added later without redefining them.
- The bare WROOM-32E needs an auto-reset circuit on the FTDI adapter, which Jesus will build. The D1 Mini does not.
- No deadline.

## Out of scope

- An MCP server
- Proving ESP8266, ESP32-C3 and ESP32-S3 boards on hardware
- More than one board at a time
- Bluetooth pairing
- Garmin Varia recording, replay and emulation
- PPK2, benchctl instruments, sniffers, LoRa and other radios
- Analog and I2C sensor simulation
- Deciding whether a firmware test passed

## Open questions

- When will the auto-reset circuit for the bare WROOM-32E be ready? Work can start on the D1 Mini: Jesus
- Which operating system is on the Pi, and is it 64-bit? esptool's standalone builds depend on it: Jesus
- Does anything still need the raw serial port over the network, for tools other than the jig's own? Jesus, during the spec
- How many consecutive full runs show the jig is dependable? Jesus, during the plan

## Decisions

- Command-line tool and skill instead of MCP for now: agents that compile firmware already have a shell, uploads need the tool
  anyway, and output can go to files instead of the agent's context.
- The jig reports and the agent judges: testing the firmware is the agent's job.
- One upload format on the jig, with the command-line tool converting PlatformIO, ESP-IDF and Arduino builds: a new build tool
  never requires a change on the Pi.
- esptool instead of a Go library: it is Espressif's own and has the longer track record, so a failed flash points to the board or
  wiring.
- No Bluetooth pairing: the Varia RTL515, the main later target, does not need it.
