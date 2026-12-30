# Release 0003-review-leftovers: Fix the faults that reviews found and nobody fixed

Intent: ./intent.md
Version: none; the repo has no tags. `main` at `d8c74c3`. After the deploy, `jig health` shows the commit it was built from.

"Production" is the bench: the Pi `electrobench` (192.168.2.97), with `jigd` as a systemd service, and the board that is plugged in.

## Changes

All from ticket 01, #37, except the last one. The table in #37 has each of the 29 entries with its commits and tests.

- **Secrets**: no part of a secret of 4 bytes or more is on the timeline, however its line is split. A shorter one works, and the answer has a warning. `wifi.http` has
  `secret_headers`. What is still not hidden is listed at the top of `docs/reference.md`.
- **WiFi**: a failed switch of internet access is undone or says what is still open. `wifi.http` says `answered: false` only for what the device did; the jig's own faults are now errors.
- **MQTT**: no broker is left running when the access point ends while it starts. The jig's client reconnects and marks the gap on the timeline. The broker restarts when the
  address of `eth0` changes.
- **Bluetooth LE**: a failed `ble.connect` gives its phase and number of attempts, and says so when BlueZ stopped.
- **Hold and runs**: a client that is gone gets no run, `hold.status` says `ending`, and stopping the service during a flash no longer panics.
- **Tokens**: a token file that cannot be read gives 503, not 401.
- **Install**: a failed install shows what it had done and leaves no `policy-rc.d` behind. It refuses when another program holds port 8080, 8081, 1883 or 18830.
- **SDLC and scripts**: `sdlc/bin/status` is no longer misled by an old local branch. `make check-browser` accepts `JIG_TOKEN`, and `make local-mosquitto` works with libraries that are already installed.
- **Bluetooth LE events in order**: a board's messages are on the timeline in the order they arrive. This came with the retro of `0001-esp32-jig` (#33), after that release, so no
  release note has it yet.

No field was removed or renamed. A client that relied on one of the wrong answers above sees a different one.

## Deviations from plan

The full list is in `plan.md`. The ones that matter for using the jig:

- When the new `eth0` address disappears again during the restart, the broker comes back for the board only.
- While the broker restarts, `mqtt.publish` and a new `mqtt.subscribe` get the error `mqtt_restarting`.
- A redirect to another device does not take `secret_headers` along.
- An install repeated within 90 seconds of a failed one confirms the network change of the first.

Entry 7, and half of entry 9, turned out **not to be faults**: BlueZ itself takes about 2 s to disconnect. The limit is now 5 s.

## Deploy

There is no CI. jescarri runs the deploy after the merge, or tells an agent to.

1. Check that nobody uses the jig (`bin/jig hold status`): the deploy restarts `jigd`, which ends a run in progress.
2. Pi `electrobench`: `git switch main && git pull && make deploy`. It keeps the tokens, the runs and `/etc/jig/bench.yaml`.
3. On every other machine with the CLI: `git pull && make build`, for the new `--secret-headers` and the help about secrets.

**The Pi already runs this code**, because the ticket had to be tested there. On 2026-12-30 the SHA-256 of `/opt/jig/jigd` was that of a build of `a8d1041`, and `main` differs from that commit
only in documents under `sdlc/`. So the deploy changes the version it reports, not what it does.

## Verification

"Before" is on 2026-12-30, on `a8d1041`, with `compute-board`. "After" is on the day of the deploy, by whoever runs it.

| Intent success criterion | Before this release | After the deploy |
| --- | --- | --- |
| Each of the 29 entries is fixed, or not a fault with evidence | The table in #37, none open | Not visible in production; jescarri accepted it by merging #37 |
| Each Go fix has a test that failed before it; scripts have a check where practical | #37 names the tests and says where there is none. `make check` passed again on `main` at `d8c74c3` | `make check` on `main` |
| No secret of 4 characters or more on the timeline, however its line is split | `TestASecretSplitBy…` in `make check` | Smoke 3 sees a whole secret only. The splits are only in the tests |
| A secret under 4 characters works, with a warning | Seen on the Pi, run `20261230T182729-076e6283` | Smoke 3 |
| The end of the run stops a `ble.connect` within 1 s; safe state within 5 s with a link up, 5 of 5 | 2.12, 2.15, 2.25, 2.19 and 2.22 s with a link up; 0.09 s during a connect | `deploy/check-pi.sh jescarri@192.168.2.97 -test.run TestBluetoothIsSafeWithinFiveSeconds` |
| `make check`, `make check-pi`, `make check-browser` and one `make fullrun` pass on the final code | All passed. Browser: `20261230T014417-b71d2fe9`. Full run: `20261230T014509-b89d90b3`, nothing missing or skipped | `make fullrun BOARD=compute-board`: `missing` and `errors` in its `check.json` are empty |

The eval `jig-flash-unseen` also passed, in run `20261230T014950-fde53e2d`.

Smoke, right after the deploy:

1. `bin/jig health`: `version` is the commit of `main`, without `-dirty`, and every part has `"usable":true`.
2. Without a token, `curl -s -o /dev/null -w '%{http_code}\n' http://192.168.2.97:8080/v1/health` prints `401`, and the same for `http://192.168.2.97:8081/` prints `407`.
3. With the jig taken (`bin/jig hold take`), `printf '{"secret":"zq"}' | bin/jig serial write --input -` answers with `warnings`. The same with `zq-long-secret` gives no warning, and
   `bin/jig run timeline` does not show that text. Then `bin/jig hold release`.

## Rollback

From this repo, on the development machine:

`d=$(mktemp -d) && git worktree add --detach "$d/jig" 8862542 && make -C "$d/jig" deploy`  (last rehearsed: never on the Pi; the build part worked on 2026-12-30)

It puts back the jig from before this work, with the Bluetooth change of #33. Its Go code ran on the Pi as `46b5ffc` on 2026-12-29 and passed `make check-pi`. The tokens, runs, bundles
and bench config stay: their formats did not change.

- All the faults above come back. The one to know: parts of a secret can be on the timeline again.
- The old service refuses `secret_headers` as an unknown field. Use the CLI and the skill of the old version too: they are in `$d/jig`.
- Remove the worktree afterwards: `git worktree remove --force "$d/jig"`.

## Risks and watch items

There is no alert for any of these. They show in `jig health`, in the run records and in `journalctl -u jigd` on the Pi.

- **A real change of the `eth0` address was never tried on the Pi**, only in tests. When the router gives the Pi a new address during an MQTT test, look for `restarted` or `restart_failed` on the timeline.
- **The final code ran on `compute-board` only**, not on the D1 Mini or the ESP8266. Run `make fullrun BOARD=d1-mini-esp32-2` at the next board swap.
- **The install now refuses when another program holds one of the four ports.** It names the program; stop that and install again.
- **Hiding too much**: secrets are now also hidden in parts, so `[secret]` can stand in a line where nobody expects it. The raw serial log has the original.
- **The 5 s limit for Bluetooth LE** rests on 10 measurements on one Pi, 2.04 to 2.80 s.
- **The security review did not cover the last fixes**; the second code review and the verifier did.
- **`sdlc/bin/status` is a copy from the ai-sdlc harness.** An upgrade can bring the old fault back unless the harness gets the same fix.
- **Known and not fixed**, in `sdlc/inbox/`: the CLI calls some errors not retryable that are; `wifi.ap-start` and `wifi.join` report their own failure when the run ended; a job that outlives
  its run can make `job.wait` answer too early; and three faults of an install that fails.
