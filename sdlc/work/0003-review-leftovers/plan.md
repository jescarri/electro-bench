# Plan 0003-review-leftovers: Fix the faults that reviews found and nobody fixed

Spec: ./spec.md
Tickets: ./tickets/

One ticket and one MR, as the intent asks. The work is too big for one context window, so it has eight parts, A to H. Each part ends with `make check`
passing, its boxes ticked in the ticket and a push. A fresh session continues on the same branch from the first part that is not ticked.

"Ran" below means that the fault was reproduced on 2026-12-29 with a throwaway test on this machine. The rest comes from reading the code. Line numbers are of `36b4909`.

## Files that change

All of them belong to ticket 01; the letter is the part.

**Scripts and documents**

- `deploy/pi-setup.sh`, `deploy/net-rollback.sh`: every system path behind `${JIG_ROOT:-}`; `policy-rc.d`, `rollback-armed` and the port checks  (A)
- `deploy/install.sh`: shows the steps done when the setup fails  (A)
- `test/browser/check.sh`, `test/local-mosquitto.sh`, `sdlc/bin/status`: R32 to R34  (A)
- `test/scripts/*_test.py`: new, the tests of the scripts. Not in `sdlc/bin/`: the Makefile runs `bash -n` on everything there  (A)
- `Makefile`: `check-scripts` runs them  (A)
- `docs/installed-software.md`, `docs/pi-install.md`: the missing packages, and what a failed install shows  (A)
- `docs/reference.md` (generated), `internal/reference/reference.go`, `skills/jig/SKILL.md`, `docs/bench-guide.md`: new fields, and the limits of hiding secrets  (B to F)

**Core, API and CLI**

- `internal/core/mask.go`: new, the one function that hides secrets  (C)
- `internal/core/timeline.go`, `runs.go`: use it; close the timeline file; give a run by time  (B, C)
- `internal/core/hold.go`, `store.go`: a client that is gone, `ending`, the new `end_reason`  (B)
- `internal/core/operation.go`, `core.go`, `result.go`, `jobs.go`: secrets with their field names, maps, headers, `warnings`, the timeline form of a result  (C)
- `internal/core/capability.go`: the access point gives a channel that closes when it ends  (D)
- `internal/httpapi/server.go`, `internal/cli/cli.go`: R27; help for secret flags  (B, C)
- `internal/jigtest/jigtest.go`: `Warnings` in the reply, and a `Do` that can be cancelled  (B, C)

**Drivers**

- `internal/drivers/board/recorder.go`, `port.go`, `board.go`: chunks per run, hiding across splits, stopping, the timeline form of `serial.wait`  (B, C)
- `internal/drivers/wifi/ap.go`, `wifi.go`, `http.go`, `proxy.go`, `dest.go`, `scan.go`: steps with undo, whose fault an error is, cancelling  (B for R27, D)
- `internal/drivers/mqtt/mqtt.go`, `broker.go`, `internal/listen/listen.go`, `internal/proc/proc.go`: the broker session, reconnecting, a new address, client IDs  (C for R3, E)
- `internal/drivers/ble/client.go`, `ble.go`, `fakebluez/fakebluez.go`: phase, attempts, BlueZ stopping  (F)
- `test/pi/ble_test.go`: N1 on the board  (F)

## Order of work

A is independent. B comes before C, because hiding the rest of a secret across runs needs one clear boundary between them. C comes before D and E, which use its function.
E needs D's channel for the end of the access point. F is independent.

For every fix in the Go code: a commit with the failing test, then the fix, which leaves that test unchanged (N4). Name the requirement and the entry in both messages.
`make check` may fail on a test commit, and only there. Prefactoring commits come first in their part and change no behaviour.

### A. Scripts (R28 to R34)

1. **R33.** `branch_ref` in `sdlc/bin/status:66` gives the local branch only when `origin/<name>` is missing or is an ancestor of it, otherwise `origin/<name>`. Test in a
   temporary repository with a bare origin: local behind, ahead, diverged, only local, only on origin.
2. **Prefactor.** `JIG_ROOT`, empty by default, goes in front of every system path in `pi-setup.sh` and `net-rollback.sh`: `/usr/sbin/policy-rc.d`, `/opt/jig`, `/etc/jig`,
   `/etc/modprobe.d`, `/etc/systemd/system`, `/etc/NetworkManager/conf.d`, `/run/systemd/system`, `/var/lib/jig-install`. `install.sh` does not pass it on, and `sudo` drops it.
3. **The install test**: copies `deploy/` to a temporary folder with a fake `bin/arm64/jigd` that answers `token list` and `token create`, and runs
   `install.sh`. Fakes on `PATH`: `ssh` (runs its command here), `scp`, `sudo`, `apt-get`, `dpkg-query`, `systemctl`, `systemd-run`, `nmcli`, `iw`, `rfkill`, `ss`, `ps`, `journalctl`,
   `hostname`, `sleep`. A ready `opt/jig/esptool-5.7.0/esptool` avoids the download. The test fails if a fake was not used, or if a path outside its folder would be written.
4. **R28.** Before the packages step, and also when none is missing, remove `policy-rc.d` if its content is exactly `#!/bin/sh\nexit 101\n`. Set a trap that removes our own
   file before writing it. Leave any other file alone.
5. **R29.** `install.sh:19` loses the output when `ssh` fails, because of `set -e`: keep the status, print the lines, then decide. `pi-setup.sh` prints `rollback-armed` right after
   `arm`, not at the end of the step. On failure with that marker: do not confirm, and say that the Pi undoes its network change within 90 seconds. When the SSH connection itself broke
   (status 255): say that it may. The exit status stays non-zero.
6. **R30.** Read holders with `ss -ltnpH`. Whose a program is follows from its unit, `ps -o unit= -p <pid>`, not its name: the jig's own mosquitto belongs to `jigd.service`.
   After step 2, before the network change, fail when anything outside `jigd.service` listens on 8080, 8081, 1883 or 18830, at any address, and name the program and the port. At the
   end, wait for `jigd` itself on 8080 and 8081. `jigd` does not try 8081 again after a failure (`wifi/proxy.go:65`), so when only that one is missing, restart it once
   before failing.
7. **R31.** Rows for `wpasupplicant`, `nftables`, `iproute2`, `iw`, `rfkill` and `dnsmasq-base` where missing. Read the versions on the Pi. A test compares the package list in
   `pi-setup.sh` with the document.
8. **R32.** As in `test/fullrun/fullrun.sh:222`: `JIG_TOKEN`, else the saved login, as its own assignment so that a failure stops the script.
9. **R34.** `test/local-mosquitto.sh:36` takes the folder of `libwebsockets` for all libraries, and finds none when that one is installed already. Build the path from every folder in
   the unpacked tree that holds a `lib*.so*`, possibly none, and write the wrapper to match. Test with fake `apt-get`, `apt-cache`, `dpkg-query`, `dpkg-deb` and `ldd` in a copied tree.

### B. Runs, hold and service (R22 to R27)

1. **R24.** `Driver.Stop` closes the recorder's queue (`board.go:94`), and a flash that ends later calls `takeBack`, then `look`, which opens the port and sends on the closed
   queue. Fix: `stopped` under `connection.mu`, checked in `look` and `takeBack`, and a `quit` channel in the recorder instead of closing the queue, in every `select` that
   sends. Test: `SafeTimeout` 50 ms and a flash stub that runs `setsid sleep 6 &` with stdout open; the number of port openings must not grow. The board must not print in
   that test, or the panic ends the test binary before the fix.
2. **Prefactor.** One handle for the run at a given time, with `Record`, `Event` and `Secrets`, instead of three separate look-ups of the current run.
3. **R26** (ran). Each chunk goes to the run that was active at its arrival time, `chunk.at`. A pending line is split at the start of a run; its earlier part goes nowhere. The serial log
   has no deterministic test, because the queue does not lag between runs: say so in the MR.
4. **R25** (ran). `timeline.close` only syncs. Count the readers, and close the file when the run has ended and the count is 0. A reader that comes just then fails to get the
   open file and reads the saved one by run ID; `end` clears `c.run` before it closes the timeline, so that works. Close it in `newRun`'s error path too. Test with
   `Options.OpenFile`: `Stat` gives `os.ErrClosed` after a release, and only after an open `run.follow` has ended.
5. **R22** (ran). `take` ignores its context. Check it after an expired run was ended, just before `newRun`, and again after `safeState("run_start")`; then
   `leave` and `end(r, "client_gone", 0)`, with `c.life` still held. When the service itself is stopping, that reason wins. A token revoked meanwhile counts as gone too.
6. **R23** (ran). `ending` is `r.ending || c.expired(r)`: today an expired run is even shown as not held while it ends. Then `held` and `ending` are true and `expires_at` is absent. While the
   service stops, `hold.status` answers `service_stopping`, as every operation does.
7. **R27** (ran). `core.TokensUnreadable`, class jig, so 503, for `httpapi/server.go:84` and `wifi/proxy.go:110`. The path goes to the service log only. A missing token file still
   means "no tokens", so 401.

### C. Secrets (R1 to R7)

1. **Prefactor.** `check` in `operation.go` returns a struct with the shown input and the secrets with their field names. The 4-byte limit is in one place, also for the service log
   (`core.go:329`) and job errors (`jobs.go:226`).
2. **R1, R2** (ran: pause, overlap, line end, next run). `mask(context, text, secrets)`, a pure function:
   - Look for secrets in the context followed by the text. Mark every occurrence, overlapping ones too, and the longest end of the text that is a proper beginning of a secret.
   - Join marks that touch or overlap, and write one `[secret]` for each in the text. The order of the secrets does not matter then. This replaces "longest first" in the
     spec's design, with the same result or better.
   - A secret with `\n` in it is also looked for with `\r\n`.
   The recorder keeps the last (longest secret − 1) raw bytes as context, line ends included, across every forced split, board change and run. A line that has ended is
   masked with its line end, so a secret that goes on in the next line is seen.
   For R2 the old run's secrets stay in use only while an occurrence that began before the boundary can still go on. Lines are put on the timeline at the same moments as today.
3. **R1, `serial.wait`** (ran). An operation's output may have a second form for the timeline, used before `brief` in `core.go:337`; the caller's answer does not change. `serial.wait` hides
   the parts of `match` and `groups` that belong to a secret, by reading the serial log around the match. The `pattern` in the input is hidden when it shares 4 or
   more bytes in a row with a secret.
4. **R4.** `warnings` on `core.Result`, set in `Do`, also when the operation fails. It names fields as in the input, `secret_headers.X-Key`. An empty secret gives none.
5. **R5.** `redact` walks maps of secrets: names shown, values hidden and registered. `httpIn.check` refuses a name given twice in any case, in one map or in both. `Host` in
   `secret_headers` sets `req.Host`, as in `headers`.
6. **R6.** A tag `jig:"headers"` on the request and response headers. The four names are hidden in the service log and on the timeline. The request's values are registered as secrets, for
   `Authorization` and `Proxy-Authorization` also the part after the scheme; short ones warn as in R4. Response values are hidden by name only and are not registered.
7. **R3.** `received` in `mqtt.go:329` hides secrets in the raw payload first, then chooses text or base64, then cuts, at a character boundary for text. `truncated` stays the original
   length. Subscribers get the message as it was.
8. **R7.** `flagsFor` in `cli.go:186` marks secret flags and names `--input -`. No backquotes in the text: pflag takes them for the value's name. `--input '<json>'` is in the process list
   too, so the help and the skill name only `-`. The skill has no example with a secret today: add them.
9. **Documents**: `warnings`, and the limits: secrets that the board prints from an earlier run, encoded secrets, URLs and bodies, and the raw serial log.

### D. WiFi (R8 to R11)

1. **Prefactor.** `AccessPoint()` also returns a channel that closes when that access point ends, in `off`'s first locked section (`wifi.go:206`). It replaces `OnAccessPointEnd`, whose only user is
   the MQTT driver; its fake is in `mqtt_test.go:65`.
2. **R8, R9.** Internet access is a list of steps with `do` and `undo`: firewall, forwarding of `wlan0` and `eth0`, `resolv.conf`. They run with `context.WithoutCancel` and a 5 s limit.
   - On: a failure undoes the done steps in reverse, back to the old values, so a repeated "on" that fails does not cut access that worked.
   - Off: every step runs, and their errors are joined.
   - The error says that the board can still reach the internet, cannot, or that the jig cannot tell. "Cannot" needs a confirmed closed firewall and an emptied `resolv.conf`,
     since DNS alone is a way out. An `nft` that was killed at its limit is "cannot tell".
   - `wifi.status` keeps `internet: true` while any part may be open, and gets `internet_unknown: true` when the jig cannot tell.
   - `apStart` with internet reports a failure of its own switch-off as well (`ap.go:130`). `wifi.off` is not interrupted by a client that leaves either.
   Fakes: a failure per command and per setting, a command that blocks, and respect for the context. A folder named `resolv.conf` makes the DNS step fail.
3. **R10.** One function, used by `wifi.http` and the web proxy, says whose fault an error is. Only a listed cause is the device's; anything else is a jig error.
   - Device, `answered: false`: refused, reset, closed (EOF, EPIPE), `EHOSTUNREACH`, no answer in time, a TLS failure, a malformed answer.
   - Jig: `ENODEV`, `ENETUNREACH`, `ENETDOWN`, `EADDRNOTAVAIL`, `EMFILE`, `EPERM`, a failed or slow name lookup, WiFi switched off during the request.
   - Invalid input: a bad header name or value, a bad `Host`, a port above 65535.
   - Answered: more than 10 redirects, with the last status and a reason. A redirect to an address that cannot be followed is treated the same.
   The lookup becomes its own step in `dialChecked` with its own error type; `Options.Lookup` replaces it in tests. For WiFi going off, compare the `d.ap` or `d.station` pointer from
   before the request: a mode check misses off and on again. A station that lost its link is the device's side. The proxy answers 503 with `Jig-Error` for jig errors and
   keeps 502 `board_no_answer`.
4. **R11.** `scan.go:56` waits on the context instead of sleeping, and returns the context's error when the run has ended, so that the core reports `run_ended`.

### E. MQTT (R12 to R18)

1. **Prefactor.** A session holds the start input, a context, the access point's channel, the broker and the client. It lives in memory from `mqtt.start` to the stop. `Safe` and
   `mqtt.stop` cancel its context before they take `change`, and every wait in it follows that context. Without this, a restart could hold `change` for longer than
   the safe state's 10 s.
2. **R12.** The session takes the channel together with the address, before the broker starts, and ends when it closes, also while starting. Test: `Options.Mosquitto` is a script that waits
   for a file and then runs the real one.
3. **R13, R14** (ran). Do not use paho's `AutoReconnect`: it reports success for messages that it drops, and sends others after the caller got an error. One goroutine per session
   notes the loss, makes a new client, connects and subscribes, at most 5 s between tries, and only then reports it back.
   - Events `jig_client_lost`, and `jig_client_back` with `gap_ms` and a note that messages may be missing. `mqtt.status` gets `jig_client_connected`.
   - When mosquitto itself died, only that is reported: wait briefly for `child.Done()`.
   - The client gets a random ID per broker and is recognised by its user, not its ID. Today a board with the ID `jig-internal` throws it out unseen (ran), and with reconnecting the two would
     go on doing so. This is also a failing test without a relay. The relay test needs an option for the address that the client dials.
   - Subscribing again repeats retained messages on the timeline, marked `retained`. Document it.
4. **R15.** `subscribe` (`mqtt.go:499`) also waits for the access point's end and for the broker's failure, and empties its channel before it returns the error. A stop by `mqtt.stop` or a
   restart does not end it; that works today and gets a test.
5. **R16** (ran). In `broker.go:53`: everything up to a fixed list of endings at the end of the line is the ID, and only an ID in `b.clients` can disconnect. "not authorised" is ignored: a
   refused client is not the connected one with the same ID. `already connected, closing old connection` is part of a new connection. `proc.go:50` stops reading at a line of
   64 KB, and an ID can be that long: allow 1 MB. The Pi has mosquitto 2.0.21, and these lines were read from 2.0.22: compare them on the bench.
6. **R17, R18.** Export from `internal/listen` the address look-up and its rule to keep an address that is still there. Poll every 2 s through `Options.Addresses`; a literal IP is not
   watched. On a new address, restart in the same session: event `restarted` with the reason, the new address and that retained messages are lost. A failure gives
   `restart_failed`, a reason in status and health, and ends subscribers as in R15. Without an address, change nothing and set `agent_reachable: false`. Status and health take only `mu`,
   so that they answer during a restart. `mqtt.start` without an address on `eth0` still fails, as today.

### F. Bluetooth LE (R19 to R21, N1)

1. **R19** (ran). Keep the phase (scanning, connecting, reading the services) and count each start of `link`. Build every final error of `connect` in one place, with
   `attempts` in its details. When time runs out during the rest after a dropped link, the phase is that link's and no further attempt is counted. The code `ble_not_found` stays.
2. **R20** (ran). Count the times that BlueZ left the bus, in `received` (`ble.go:351`) under `d.mu`, and compare before and after. That wins over a timeout and a dropped link; the run's
   end wins over it. It also covers a quick restart. Do not call D-Bus or take `d.change` in `received`. A pending call gets `NoReply`, which `bluezError` takes for a
   timeout today; map it too if the signal can come after the reply.
3. **R21, N1** (ran). They hold already: with `Connect` blocked, `Disconnect` was asked after 3 ms, and the safe state came when it answered. These tests cannot fail first. Prove each
   by breaking the driver on purpose, and record that in the MR. One small fix: check the context at the top of the retry loop, where a `select` can choose another
   attempt although the run has ended.
4. The fake BlueZ gets a `Connect` that blocks until `Disconnect` or `Stop`, a slow `Disconnect` during which `Connected` stays true, and the time of each call. `TestEndingTheRunStopsAConnect` then
   checks `Disconnect` within 1 s, the release within 5 s, and no link.
5. `test/pi/ble_test.go`: 5 releases with a link up, each under 5 s with `safe: true`, and `bluetoothctl devices Connected` shows none. One release during a connect. "Bluetooth" is in
   the test's name, so that `-test.run Bluetooth` finds it.

### G. Bench

`make check-pi` after E and again after F, so that a fault is found near its cause. On the final code: `make check-pi`, `make check-browser`, one `make fullrun`, N1's times, and the eval
`jig-flash-unseen`, because the skill and the reference change (`sdlc/evals/README.md`). One agent at a time.

`make deploy` runs the changed install script on the Pi: once as an update, and once more, which must say "nothing changed".

### H. Reviews and MR

The verifier, then the three review axes. Findings left unfixed go to `sdlc/inbox/`. The MR lists all 29 entries as **fixed**, with commit and proof, or **not a fault**, with the evidence,
and says where there is no check.

## Risks

- **Hiding too much, or garbling lines** (C): agents read the timeline to find faults. We would notice missing text in `make fullrun`'s record. Mitigation: `mask` is tested through the API with
  secrets split at every position, overlapping and nested, and with text that has no secret and must stay byte for byte the same. Accepted: a pause just after a secret's first byte hides that byte,
  as today.
- **A broker restart blocks the safe state** (E). We would notice `safe: false` for mqtt. Mitigation: the session's context is cancelled before `change` is taken, with a test that ends
  the run during a restart with a slow mosquitto.
- **The install breaks the Pi, or cuts off SSH** (A). We would notice in `make deploy`. Mitigation: tests in a temporary folder, `JIG_ROOT` empty by default, and the 90 s rollback as it is.
- **Serial data lost at the start of a run** (B): the split by time could drop the board's first lines. We would notice in `make check-pi`'s serial tests and `make fullrun`. Mitigation: both
  sides of the boundary are tested.
- **Deadlocks** between `life`, `mu`, `change` and the timeline's lock. We would notice tests that hang; `make test` uses `-race`. Mitigation: `life` before `mu`; no file work and no `end`
  under `mu`; `change` before the driver's `mu`; status and health take only `mu`.
- **The wrong side is blamed** when the Pi's kernel gives another error than expected (D). Mitigation: on the Pi, look at the error with `wlan0` down, before the MR.
- **The Pi's BlueZ differs from the fake** when it stops during `Connect` (F). Mitigation: extend `TestBluetoothFaultsOnThePi`.
- **The MR is large.** Mitigation: a commit per fix with its requirement in the message, in the order of the parts, and a table that links each entry to its commits.
- **A new `eth0` address is never tried on the real Pi**: accepted in the spec.

## Proof

- Seams under test:
  - The HTTP API and the CLI with fake drivers and edges: pseudo-terminal, fake WiFi system, real mosquitto, fake BlueZ. They catch all Go requirements. They miss the real radio, kernel and BlueZ.
  - The scripts as a whole, run by `python3` tests with fake programs on `PATH`, in a temporary folder or repository, in `make check`. They miss what the real `apt`, `ss` and `nmcli` do.
  - The Pi and a board: N1, N3, the install, and the points named in Risks.
- Done when: `make check` passes, G has passed on the final code, and each of the 29 entries is settled in the MR.
- Verification: from the ticket and the branch, the verifier runs `make check`; for a sample from each part, checks out the test commit and sees the test fail; and tries on the bench a secret split by a
  pause, a short secret's warning, `mqtt.subscribe` when `wifi.off` ends the access point, and a release with a Bluetooth link up.

## Options not taken

- One ticket per part: easier to review, but the intent asks for one ticket and one MR.
- Only the `policy-rc.d` path changeable: a smaller change to the install, but R29 and R30 would have no test.
- Leaving `match` and `groups` out of the timeline: simpler, but a reader would need the serial log to see what matched.
- paho's own reconnecting: see E3.
- Registering for the access point's end earlier, with a callback: still wrong when a new access point starts at once.
- Refusing only programs that listen on the jig's own addresses: the spec says "holds either port", and the simple rule is easier to explain.
- Always switching everything off when "on" fails: a repeated "on" would cut access that worked.

## Decisions

Agreed with jescarri on 2026-12-29:

- The scripts are tested through a prefix for all system paths.
- The timeline shows a match of `serial.wait` with the secret part hidden.
- `wifi.status` gets `internet_unknown`, which is not in the spec's list of API changes.
- A run that ends during a `ble.connect` is recorded as "not a fault" (entry 7, and part of entry 9), with tests proved by breaking the code.
- Fixed with the entries, because they depend on it: the jig's client ID, and a refused client that made another look disconnected.
- Not fixed here: `sdlc/inbox/failed-apt-leaves-mosquitto-enabled.md` and `sdlc/inbox/run-ended-hidden-by-driver-errors.md`.

## Deviations

<!-- Filled during build: when implementation departs from this plan, record it here in the same commit. -->

- A3: `test/scripts/run.py` is added: it runs the script tests four at a time, because the install test alone takes 20 s.
- A5: an install that is repeated within 90 seconds of a failed one confirms the network change that is still counting down. Without that, the Pi would undo it after a
  successful install.
- B2, B3: a chunk of serial output takes its run along when it arrives, instead of a look-up by time later. The result is the same, and it does not depend on the clock.
- C2: the recorder keeps at least the last 4 KB as context, not only the longest secret − 1, so that a secret given while the board already prints it is seen too. It also remembers
  where it hid the rest of an ended run's secret, because a `serial.wait` can match there after that run's secrets are forgotten.
- C2: `test/browser/check.sh` gives its password on standard input too, as the skill now says.
- D2: a failed undo is on the timeline too: the `internet` event has `unknown` when the jig cannot tell what is open.
- D3: `ETIMEDOUT` from the kernel counts as "no answer in time". Two hooks are added for the tests, `Options.Lookup` and `Options.Connect`, because no test can make the kernel give most of the
  jig's errors.
- E2, E4: `mqtt.subscribe` waits for the end of the access point on which the broker ran when it began, also after an `mqtt.stop`. While the broker restarts, `mqtt.publish` and a new
  `mqtt.subscribe` get the jig error `mqtt_restarting`.
- E5: mosquitto cuts each line of its log at 999 bytes, so a line of 64 KB cannot come, and the limit in `proc.go` stays. A client whose ID is longer than about 950 bytes is shown with the start of
  its ID and without its user; two such clients with the same start cannot be told apart. The broker's lines are read with their spaces (`proc.StartExact`), because a padded ID could
  otherwise imitate the end of a line.
- F: `received` closes a channel when BlueZ leaves the bus, instead of counting. It also ends the attempt at once, where a count would only show after the time limit.
- F: the check for the end of the run is after the rest of a dropped link, not at the top of the loop, so that the attempt is not counted.
- E, from the reviews: a new address that goes again during the restart no longer ends the session: the broker comes back for the board only (R18). `mqtt.status` has `starting`.
- A, from the reviews: `net-rollback.sh` has `extend`, and `confirm` fails when the change was undone already.
- D, from the reviews: a redirect to another device does not carry `secret_headers`.
- `internal/jigtest/jigtest.go` did not have to change: the tests have their own helpers.
- C, from the verifier: `serial.wait` works off the recorder's queue without ending the line that is being printed.
- The "reference only adds" check of N2 holds for fields. Four descriptions were reworded.
