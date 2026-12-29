# Release 0001-esp32-jig: ESP32 development jig

Intent: ./intent.md
Version: none; the repo has no tags. `main` at `719dd09`. After the deploy, `jig health` shows the commit it was built from.

"Production" is the bench: the Pi `electrobench` (192.168.2.97), with `jigd` as a systemd service, and the board that is plugged in.

## Changes

This is the first release of the jig. An agent on another machine can now, over the network and with JSON output:

- Install, update and repair the jig on a Pi with one command, `make deploy`  (tickets 01, 06, #6, #7)
- Take the jig, so that one client uses it at a time, and get a saved record of each run  (ticket 02, #6)
- Read the serial log from the first boot line, write to it, wait for a pattern, and reset the board  (ticket 03, #6)
- Upload PlatformIO, ESP-IDF and Arduino builds in one format, and flash them  (tickets 04, 05, #6)
- Give the board a WiFi network with or without internet, or join the board's own and use its pages with requests or a browser  (tickets 07 to 09, #7)
- Share an MQTT broker with the board  (ticket 10, #7)
- Be a Bluetooth LE device for the board, or connect to its services  (tickets 11, 12, #10). A connect now survives dropped links  (ticket 18, #31)
- Press buttons, play sensors and read outputs through named GPIO lines  (ticket 15, #20)
- Learn all of this from `skills/jig/SKILL.md`, the upload guide and the generated reference  (ticket 13, #10)

The full run that proves it passed 10 times in a row on a D1 Mini and on the bare WROOM-32E  (tickets 14, 16, 17, #14, #21, #31).

## Deviations from plan

The full list is in `plan.md`. The ones that matter for using the jig:

- **WiFi and Bluetooth LE never run at the same time** (spec R35). They share one radio on the Pi 4, and Bluetooth connects failed with the access point on.
- **The spec promises a serial log without loss only up to a quarter of the line** (N3), 23 KB/s at 921,600 baud. With the line full for 10 minutes, 12 or 13 lines were lost.
- Ticket 18 was added during the build, and merged with ticket 17.
- The D1 Mini of the ten full runs is `d1-mini-esp32-2`. It needs a 1 µF capacitor between EN and GND, or it resets or hangs when its port opens.
- `d1-mini-esp32-2` and the ESP8266 have the same USB identity. Only one of them can be in the bench config unless each has a `path`.

## Deploy

There is no CI. Jesus runs the deploy after the merge, or tells an agent to.

1. Check that nobody uses the jig: the deploy restarts `jigd`, which ends a run in progress. It does not reset the board.
2. Pi `electrobench`: `git switch main && git pull && make deploy`. It keeps the tokens and `/etc/jig/bench.yaml`.

The Pi already runs this code, because the tickets had to be tested there. Its version says `67d121f-dirty`: it was built before the last commits were made.
On 2026-12-29 the same source as `main` at `719dd09`, built with that label, gave the same SHA-256 as `/opt/jig/jigd`. So the deploy changes the
version it reports, not what it does.

## Verification

| Intent success criterion | Seen before this release | Check in production, after the deploy |
| --- | --- | --- |
| A full run with every action, from another machine, on both boards, nobody at the bench, each step in the record | WROOM-32E: 10 of 10 on this code, 2026-12-28 (`20261228T232030-38595e78` to `20261228T234604-be3611dd`). D1 Mini: 10 of 10 on 2026-12-23, **before ticket 18** (`20261223T155523-6a07e0ae` to `20261223T162106-a92196df`) | Agent, same day: `make fullruns BOARD=compute-board COUNT=1`. D1 Mini: the same with `BOARD=d1-mini-esp32-2`, once Jesus has swapped the board and moved the GPIO wires |
| PlatformIO, ESP-IDF and Arduino builds are uploaded and flashed, and boot | Steps `flash`, `sample-esp-idf` and `sample-arduino` of the same runs | The same full run: `flash`, `sample-esp-idf` and `sample-arduino` are in `shown` in its `check.json` |
| An agent with only the documentation flashes a project it has not seen | Eval `jig-flash-unseen` passed on 2026-12-21 (`20261221T230723-e0b874d1`). The skill has changed since | Agent, same day, with `JIG_URL` and `JIG_TOKEN` set: `sdlc/bin/evals jig-flash-unseen` |
| Every action is in the CLI with JSON output | The full run uses only the CLI, except curl for the web proxy | The same full run |
| Requests without a valid token are refused | 2026-12-29, on the Pi: no token and a wrong token both got 401 `unauthorized`, with the same text | Smoke, below |
| A jig fault is reported as a jig error with its reason | Board's USB unbound during a full run: exit 2 and `port_unavailable` (`20261222T182026-fd7e008d`). `TestReplugging` and `TestBluetoothFaultsOnThePi` passed on this code on 2026-12-28 | Jesus, at the board swap: with no board plugged in, `jig board status` gives an error and a reason, not `"ok":true` |
| A sample driver needs no change to the core | `TestANewDriverIsUsableThroughHTTPAndTheCLI`, in `make check`, passed on 2026-12-29 | Not visible in production: the sample driver is only in the tests |

Smoke, right after the deploy, by whoever ran it:

- `bin/jig health`: `version` is the commit of `main`, without `-dirty`, and every part has `"usable":true`.
- `bin/jig board status` names the board that is plugged in, `compute-board` today.
- `curl -s -o /dev/null -w '%{http_code}\n' http://192.168.2.97:8080/v1/health` prints `401`.

## Rollback

From this repo, on the development machine:

`d=$(mktemp -d) && git worktree add --detach "$d/jig" ad6993e && make -C "$d/jig" deploy`  (last rehearsed: never on the Pi; the build part worked on 2026-12-29)

It puts back the jig from before ticket 18, the code that both boards passed their first ten full runs on. The tokens, runs, bundles and bench config stay.
What comes back with it: `ble.connect` fails at the first dropped link, 4 of 44 times when it was measured.

There is no release before this one to go back to. To take the jig out of use instead: `ssh jescarri@192.168.2.97 sudo systemctl disable --now jigd`.
The rest of the install is undone by hand, with the Remove column of `docs/installed-software.md`.

## Risks and watch items

There is no alert for any of these. They show in `jig health`, in the run records (`jig run list`) and in `journalctl -u jigd` on the Pi.

- **A flash that gets no data from the board**: 2 of 110 flashes failed on 2026-12-28, with `No serial data received`. None of 133 failed after the programmer was reconnected,
  so a bad contact is likely, not proven. Watch for `flash_failed` on `compute-board`. Next steps are in `sdlc/inbox/flash-no-serial-data.md`.
- **Dropped Bluetooth links**: `ble.connect` hides them from the caller unless it looks at `attempts`. Watch `ble_links_dropped_connecting` in `check.json`. In the test
  of 100 connects, 19 links dropped, at most 3 in a row.
- **The code of ticket 18 had a code review only**: no verifier, conformance or security pass. The 100 connects ran on its first version, not the final one.
- **The wrong board name after a swap**, when two boards share a USB identity: the jig then drives the wrong GPIO lines. Check the chip in the boot log.
- **Faults found by reading the code, not reproduced and not fixed**, listed in #31. The ones to know: the broker can outlive the access point, a failed `wifi.internet` can leave the
  path partly open, and the hold can go to a client that is gone.
- **A flaky test**: `TestWhatTheBoardDoesIsOnTheTimeline` failed in 67 of 200 repeats, because a write can reach the timeline before `connected`. Run `make check` again
  if only that one fails.
- **The token crosses the network unencrypted** until Caddy is in front of the jig, and `jigd` runs as root. Jesus accepted both in the spec.
