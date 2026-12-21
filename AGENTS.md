# electro-bench

An ESP32 AI harness for autonomous hardware development, bridging the physical world and the agentic world.

## Commands

- Check everything: `make check` (must pass before any MR)
- Build the CLI for this machine and the service for the Pi: `make build` (output in `bin/`)
- Put the service on the Pi and start it: `make deploy`
- Build the test firmware for both boards: `cd firmware/testfw && pio run && pio run -t idedata`
- Tests on the real Pi and board: `make check-pi`. They reset and flash the board, so one person or agent at a time.

## Conventions

- An operation is defined once, with `core.Op`; the HTTP route, the CLI command and the reference follow from it.
- Return errors with a code and reason (`core.Fail`, `Refuse`, `BadInput`, ...). A jig failure is never reported as something the board did.
- A driver implements `core.Driver`, is added to `internal/drivers/drivers.go`, and reports what it sees with `Core.Event`.
  `internal/drivers/sample` is the example.
- Operations that change something take the `core.Hold` option. Work that takes longer than a request is a `core.JobOp`.
- Outside programs run through `internal/proc`, never through a shell.
- Tests go through the HTTP API or the CLI with fake drivers, not into the core.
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

- Two boards share the bench, one at a time: an ESP32 and an ESP8266. Ask `jig board status` which one is connected. The ESP8266's boot ROM
  prints at 74880 baud, and it has no Bluetooth.
- Opening a serial port that is already open raises DTR and RTS, also for a program that only wants to look.
- Do not close the serial port while the board prints: its CP2102 replays the last packet when the port opens again (`probe` in
  `internal/drivers/board/port.go`).

<!-- /sdlc-retro adds a line here when an agent makes the same mistake twice. Keep this file under a page. -->
