# 15: GPIO

Status: todo
Blocked by: 06, 14
Type: feature

## What to build

**Needs Jesus first:** the wiring in `plan.md` on the D1 Mini.

An agent presses the board's button, simulates a sensor and reads an output, using names from the bench config.

Use `github.com/warthog618/go-gpiocdev`. Before switching any line to an output, check from the board's side that the wiring matches the table. The Pi
keeps output levels after a crash, so the safe state at start must set every line to idle. The test firmware gains commands to report pin levels and
edges, and to drive IO27. Add GPIO to the skill and to the full run.

## Acceptance criteria

- [ ] Lines are used by name with the direction, drive, pull, active level and idle state from the bench config. Any other pin is refused (R19).
- [ ] A bench config with a pin used twice or an unknown setting is refused at start, with the reason (R19).
- [ ] The agent sets a line, presses it for a time, plays a timed sequence, reads it, and waits for an edge (R20).
- [ ] Setting a line configured as an input is refused (R19).
- [ ] Presses and steps of 20 ms or more are within 10 ms of the request, and the actual time is reported (N2).
- [ ] An open-drain line is released, never driven high (R19).
- [ ] The safe state sets every line to idle, also after the service was killed during a press (R24).
- [ ] A press or sequence stops when the run ends (R24).

## Proof

Driver seam: a fake GPIO line in `make check`, for names, sequences and the safe state. On the Pi, with the wiring: the board reports each press and level, and the jig sees the board's edges; 100 presses are measured for N2. First red test: an unlisted pin is refused.
