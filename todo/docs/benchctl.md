# benchctl instruments

Goal: let a test use the bench instruments through the jig. Repo: <https://github.com/jescarri/benchctl> (`aff46ed`).

## What it does today

- Go CLI for a Siglent SDS1000X-E scope, SDG1000X generator and SDM3000X multimeter, over the network (VXI-11).
  A power supply and a spectrum analyzer are in its inventory but have no drivers.
- JSON on stdout. Exit codes: 0 ok, 1 instrument error, 2 usage, 3 unreachable, 4 verification failed.
- Finds instruments by serial number, because their addresses change. Reads settings back, because they clamp silently.
- One client per instrument through a local lock file. `safe` turns every output off.
- Wiring plans can be shown to a human and checked electrically.

## Integration choices

| Choice | For | Against |
| --- | --- | --- |
| Run the binary | Works now, no change to benchctl | A process per call; no streaming |
| Publish its packages | Typed calls, shared connections | Everything is under `internal/`, so benchctl must change first |

Suggested: start with the binary, behind the jig's `Instrument` capability, so the choice can change later.

## Design points

- **The lock is per machine.** If the agent runs benchctl on its host while the jig runs it on the Pi, neither sees the
  other. Send all access through the jig, or keep the instruments out of it.
- **Safety gap:** `raw`, `script` and raw plan steps bypass the output limits. Do not expose them through the jig, or
  check limits in the jig as well.
- **An ESP32 pin takes 3.3 V.** Set the generator limits to match before connecting it to one.
- Bench reset calls `benchctl safe`.
- Useful early tests: scope on a GPIO to measure real timing, generator as an analog sensor.
- benchctl has no licence file.
