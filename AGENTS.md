# electro-bench

An ESP32 AI harness for autonomous hardware development, bridging the physical world and the agentic world.

## Commands

- Check everything: `make check` (must pass before any MR)
- Build the CLI for this machine and the service for the Pi: `make build` (output in `bin/`)
- Put the service on the Pi and start it: `make deploy`
- Build the test firmware for both boards: `cd firmware/testfw && pio run && pio run -t idedata`. Building one environment again
  deletes its `idedata.json`: run `-t idedata` for it again, or `make check-pi` stops.
- Tests on the real Pi and board: `make check-pi`, or some of them: `deploy/check-pi.sh <pi> -test.run Bluetooth`; every action through the
  CLI: `make fullrun`, 10 times in a row: `make fullruns`; the serial line under load: `make soak`. They reset and flash
  the board, so one person or agent at a time. A browser through the web proxy: `make check-browser`.
- After changing an operation: `make reference` writes `docs/reference.md` again; `make check` fails until it matches.
- Driving the jig by hand, as an agent does: `skills/jig/SKILL.md`. Bench tasks (tokens, bench config, freeing the jig): `docs/bench-guide.md`.

## Conventions

- An operation is defined once, with `core.Op`; the HTTP route, the CLI command and the reference follow from it.
- Return errors with a code and reason (`core.Fail`, `Refuse`, `BadInput`, ...). A jig failure is never reported as something the board did.
- A driver implements `core.Driver`, is added to `internal/drivers/drivers.go`, and reports what it sees with `Core.Event`.
  `internal/drivers/sample` is the example.
- Operations that change something take the `core.Hold` option. Work that takes longer than a request is a `core.JobOp`.
- A driver that needs another's work asks for a capability (`core.Capability[core.AccessPoint]`), offered with `Core.Offer` in `Start`,
  never for the driver itself.
- Outside programs run through `internal/proc`, never through a shell.
- Tests go through the HTTP API or the CLI with fake drivers, not into the core (`internal/jigtest`). A driver's outside world is faked at
  its edge: the test binary as hostapd or dnsmasq, a real mosquitto, a fake BlueZ on a private `dbus-daemon` (`internal/drivers/ble/fakebluez`).
- Mark secret input fields with `jig:"secret"`; they are then kept out of logs and run records.
- Everything installed on a machine goes into `docs/installed-software.md`.

## Architecture

- `cmd/jigd`: the service on the Pi. `cmd/jig`: the command-line tool.
- `internal/core`: operations, the hold, runs with their timeline, the bundle and run store. It knows no instruments; those are drivers under `internal/drivers`.
- `internal/bundle`: the firmware format, and the converters from PlatformIO, ESP-IDF and Arduino build output.
- `internal/httpapi` and `internal/cli`: generated from the core's operation list, so a new driver changes neither.

## Process

This repo follows the AI-native SDLC in `sdlc/PROCESS.md`: one artifact and one MR per stage, merge = acceptance. Run `/sdlc` to see status and the next step. Domain terms: `GLOSSARY.md`. Decisions: `sdlc/adr/`. Review rules: `REVIEW.md`.

## Things agents get wrong

- Three boards share the bench, one at a time: two ESP32s and an ESP8266. Ask `jig board status` which one is connected. The ESP8266's boot ROM
  prints at 74880 baud, and it has no Bluetooth. It has the USB identity of `d1-mini-esp32-2`,
  and only one of the two is in the bench config: the jig takes the other for it, so check the chip in the boot log after a swap.
- Opening a serial port that is already open raises DTR and RTS, also for a program that only wants to look.
- Do not close the serial port while the board prints: its CP2102 replays the last packet when the port opens again (`probe` in
  `internal/drivers/board/port.go`).
- BlueZ is called with `dbus.FlagNoAutoStart`: otherwise a call starts a stopped bluetoothd, and the jig reports the wrong fault.
- The ESP32's BLE library (Arduino-ESP32 4.0) drops a characteristic whose permissions do not match its properties, with no error; and
  `setValue` on a `const char*` stores the pointer. Wrap text in `String`.
- The test machine needs `mosquitto` and `dbus-daemon`, and on Ubuntu an AppArmor rule for mosquitto: see `docs/installed-software.md`. Without mosquitto and
  sudo, run `make local-mosquitto` once; do not unpack a copy by hand or report `make check` as failing for it.
- A check you write yourself can pass a wrong design. Take each limit word for word from the spec and each model value from the
  datasheet, and run the check on a deliberate mistake, including a short between two nets, before reporting a pass.
- `gh pr edit` fails here with a "Projects (classic)" error and changes nothing. Use `gh api -X PATCH repos/{owner}/{repo}/pulls/<n> -F body=@<file>`.
- A ticket added to a branch that is already open gets its own verifier and all three review axes before the PR, like any other ticket. Ticket 18 of `0001-esp32-jig`
  was merged with a code review only.
- Code that changes after a review is reviewed again before the PR: a code review of those commits, and a security review too when they touch secrets, tokens,
  the network or the install. #33 skipped both for its last commits, #37 the security review.
- After a change on the bench, a scope reading can be `null` or still the old one. Wait for a new trace, and never judge from such a reading.

<!-- /sdlc-retro adds a line here when an agent makes the same mistake twice. Keep this file under a page. -->
