# 0003-review-leftovers: Fix the faults that reviews found and nobody fixed

Source: inbox  (`sdlc/inbox/review-leftovers.md`, removed with this intent; most entries come from PRs #7, #10 and #31)
Originator: jescarri
Date: 2026-12-29

## Problem

Reviews of `0001-esp32-jig` found faults that were merged unfixed. Some break what the jig promises: a secret can reach the timeline, the
board can keep its way to the internet after a failed switch-off, the broker can outlive the access point, and the jig can be held for a client
that is gone. The others make the jig report something wrong, or nothing, so an agent looks for the fault in the wrong place.

**Evidence.** On 2026-12-29 the entries from the PRs were checked again by reading the code of `main` (`0a8861a`). They were not reproduced. Only entry 7
was measured on the board: 2.04 to 2.80 s, 5 of 5 times. Entries 27 to 29 were not checked again.

Line numbers are from that day.

### First

1. **The end of a secret can reach the timeline**, when a line is put there before it has ended (a pause of 1 s, or an operation in between).
   `internal/drivers/board/recorder.go:157`
2. **Secrets under 4 characters are not hidden** in serial lines or errors, and nothing tells the caller. `internal/core/timeline.go:55`
3. **The broker can outlive the access point**, when that ends while the broker starts. `internal/drivers/mqtt/mqtt.go:220`
4. **A failed `wifi.internet` leaves the path half switched.** On: the firewall stays open when setting `forwarding` fails. Off: DNS is cut, but when the
   firewall fails the board still reaches addresses. `internal/drivers/wifi/ap.go:349`
5. **The hold can go to a client that is gone** while it waited for the previous run to end. `internal/core/hold.go:155`
6. **The service may panic when it stops during a flash** that did not end within the safe state's time limit. `internal/drivers/board/port.go:397`,
   `recorder.go:268`

### Bluetooth LE

7. Ending the run while a link is up takes 2 to 3 s; ticket 18 of `0001-esp32-jig` has "within a second" ticked. The fake BlueZ disconnects at once, so
   no test sees it. `internal/drivers/ble/client.go:475`
8. When `ble.connect` runs out of time, its error does not always give the number of attempts, and a time-out inside BlueZ's `Connect` is reported as "the services were
   not known in time". `client.go:427`
9. Not tested: BlueZ stopping during `ble.connect`, and the run ending while BlueZ's `Connect` call blocks. `connect_test.go`

### MQTT

10. The jig's own client does not connect again and does not report that it was lost, so messages are missing from the timeline. `mqtt.go:278`
11. `mqtt.subscribe` waits for its time limit and ends as normal when the broker has died. `mqtt.go:499`
12. A client whose ID has a space is not shown as connected or disconnected. `broker.go:53`
13. A long payload is cut in the middle of a character on the timeline. `mqtt.go:340`
14. The agent's side does not follow a new address of `eth0` while the broker runs. `mqtt.go:240`

### WiFi

15. `wifi.http` reports every failed connection as `answered: false`, also when the fault is the jig's own. `internal/drivers/wifi/http.go:120`
16. `wifi.http` has no secret field for headers, so an `Authorization` header is on the timeline. `http.go:27`
17. A cancelled `wifi.scan` may sleep for up to 5 s when the radio is busy. `scan.go:56`

### Core, CLI and service

18. A run's timeline file is not closed when the run ends, so the disk space of a deleted run can stay in use. `internal/core/timeline.go:137`
19. `hold.status` says "held", with an expiry time, while the run is ending. `internal/core/hold.go:351`
20. When the token file cannot be read, every client gets 401 as if its token were wrong. `internal/httpapi/server.go:84`
21. A secret given as a CLI flag is in the machine's process list. `--input -` avoids that; the skill does not say so for every such flag.

### Install and scripts

22. `policy-rc.d` stays on the Pi when `apt` fails, and the next install leaves it, so no package can start its service. `deploy/pi-setup.sh:17`
23. When `pi-setup.sh` fails, `install.sh` does not show which steps it had done. `deploy/install.sh:19`
24. `wpasupplicant`, `nftables` and `iproute2` are installed if missing, but are not in `docs/installed-software.md`.
25. `make check-browser` reads the token only from the CLI's saved login, not from `JIG_TOKEN`. `test/browser/check.sh:31`
26. `sdlc/bin/status` prefers a local branch over the one on GitHub, so an old local branch gives an old answer. `sdlc/bin/status:66`

### Not checked again: the PRs say too little

27. Serial output from before a run lands in the new run (#7).
28. The install checks port 8080 only (#10).
29. An unnamed "smaller script fault" at `test/local-mosquitto.sh:36` (#31).

## Proposed outcome

All 29 entries are settled: fixed, or shown not to happen. The jig keeps its promises about secrets, the safe state and the hold, also when something fails
halfway, and says truthfully what went wrong and whose fault it was.

## Success criteria

- Each of the 29 entries is listed in the build MR as **fixed**, with the commit and its proof, or as **not a fault**, with the evidence. None is left open.
- Each fixed fault in the Go code has a test that fails before the fix and passes after it, in a commit before the fix. Script and document
  entries have a check where one is practical; the MR says where there is none.
- No secret of 4 characters or more is on the timeline, in whole or in part, however its line is split (entry 1).
- An operation that takes a secret under 4 characters works, and its answer says that the secret is not hidden elsewhere (entry 2).
- Ending the run stops a `ble.connect` attempt within 1 s, and the safe state is reached within 5 s with a link up, measured 5 of 5 times on the
  board (entry 7).
- On the real Pi and a board, `make check-pi`, `make check-browser` and one `make fullrun` pass on the final code, and so does `make check`.

## Affected users

- Agents and people using the jig: errors name the right cause, and secrets stay hidden or they are told otherwise.
- Whoever installs the jig: a failed install shows what it did and leaves nothing behind that blocks the next one.
- Whoever runs the SDLC here: `sdlc/bin/status` is not misled by an old local branch.

## Affected systems

- `jigd`: core (hold, timeline), HTTP API, and the board, WiFi, MQTT and Bluetooth LE drivers: changed
- `jig` CLI, `docs/reference.md` and the jig skill: changed where operations gain fields or warnings
- `deploy/` (install), `test/browser/`, `test/local-mosquitto.sh`, `sdlc/bin/status`, `docs/installed-software.md`: changed
- The Pi and the bench: the new service is deployed there, and tests reset and flash the board

## Constraints

- One build ticket and one build MR, with separate commits per fix.
- Existing CLI and HTTP calls keep working: fields are added, none removed or renamed. Answers and errors that are wrong today may change.
- The jig reports the safe state only when it is reached; for Bluetooth LE, when the link is down.
- Bench tests are run by one agent at a time.

## Out of scope

- Renewing DHCP leases: decided against in the deviations of `0001-esp32-jig`.
- `sdlc/inbox/bluetooth-dongle.md` and `sdlc/inbox/flash-no-serial-data.md`.
- New faults found on the way: they go to the inbox, unless a fix here caused them or depends on them.

## Open questions

- How does the broker follow a new `eth0` address, given that a restart drops the board's connection (entry 14)?: jescarri, at the spec gate
- When the jig's own MQTT client is lost, does it connect again, and how does the timeline show the gap (entry 10)?: jescarri, at the spec gate
- Which `wifi.http` headers are secret: a separate field, or also `Authorization` and `Cookie` by name (entry 16)?: jescarri, at the spec gate

## Decisions

- Everything in one work item, one build MR, several commits: asked for by jescarri.
- Entry 7 changes the limit and not the driver: the wait is probably BlueZ's own, and not waiting could report the safe state with the link still up.
  R24 of `0001-esp32-jig` sets no limit; only its ticket 18 did.
- Entry 2 accepts short secrets with a warning: firmware with a short password or PIN stays testable, and hiding one character everywhere would garble the
  timeline. N6 of `0001-esp32-jig` (passwords never appear in run records) therefore gets a written exception for secrets under 4 characters.
- Entries 27 to 29 are included: each is checked first, and fixed if it is real.
- An entry that cannot happen gets its evidence recorded and no code change, since almost none was reproduced.
