# 01: Settle the 29 review leftovers

Status: done
Blocked by: None
Type: bug

## What to build

Every fault in the intent is fixed, or shown not to happen. Afterwards the jig keeps secrets out of its records or says that it does not, reaches the state it reports, gives the hold
only to a client that is there, and names the right cause of a failure. The install and the scripts say what they did and leave nothing in the way.

How, in which order, and what to look out for: `../plan.md`, "Order of work". The parts below are the same. Tick a part's boxes, run `make check` and push before
starting the next one. After a `/clear`, continue on the same branch with the first part that has an open box.

## Acceptance criteria

**A. Scripts**

- [x] After an install that failed in `apt`, no `policy-rc.d` of the jig's is left. One left by an earlier failure is removed, and anyone else's stays (R28).
- [x] A failed install shows every step it had done, and that the Pi will undo its network change when that was started (R29).
- [x] The install fails and names the program when another one holds 8080, 8081, 1883 or 18830. It succeeds only when `jigd` itself listens on 8080 and 8081. The jig's own
      broker does not make it fail (R30).
- [x] `docs/installed-software.md` lists every package that the install adds, and a check compares the two (R31).
- [x] `make check-browser` uses `JIG_TOKEN` when it is set, and the saved login otherwise (R32).
- [x] `sdlc/bin/status` is right for a local branch that is behind, ahead, diverged, only local or only on GitHub (R33).
- [x] `make local-mosquitto` works when some or all of its libraries are installed (R34).

**B. Runs, hold and service**

- [x] Stopping the service during a flash that outlasts the safe state's limit does not panic or open the port again (R24).
- [x] Serial output from before a run is on neither its timeline nor its serial log, also when the line had not ended (R26).
- [x] A run's timeline file is closed after the run and its last reader, and that reader still gets the end of the run (R25).
- [x] `hold.take` from a client that is gone starts no run. When it goes during the safe state, the run ends with the reason `client_gone` (R22).
- [x] While a released or expired run ends, `hold.status` says `ending` and gives no `expires_at` (R23).
- [x] With an unreadable token file, a request with a token gets 503 from the API and the web proxy, without the file's name. Without a token, nothing changes (R27).

**C. Secrets**

- [x] No part of a secret of 4 bytes or more is on the timeline when its line is split at any position by a pause, a run's start or end, a board change or the length limit; when secrets overlap
      or contain each other; and when a secret contains a line end. Text without a secret is unchanged (R1).
- [x] The rest of a secret that was being printed when a run ended is not on the next run's timeline (R2).
- [x] A `serial.wait` that matches part of a secret shows that part as `[secret]` on the timeline, and in full in its answer (R1).
- [x] An MQTT payload has its secrets hidden before it is cut or encoded, and text is cut between characters (R3).
- [x] A secret of 1 to 3 bytes works, and `warnings` names its field. An empty one gives no warning (R4).
- [x] `wifi.http` sends `secret_headers` and hides their values. A name given twice, in any case, is invalid input (R5).
- [x] The four known headers are hidden on the timeline and in the service log, in requests and responses, and the credential also without its scheme. The caller gets the full response (R6).
- [x] The CLI's help marks every secret flag and names `--input -`. The skill says the same and uses it in its examples (R7).
- [x] The documents state which secrets are not hidden.

**D. WiFi**

- [x] A failure at any step of switching internet on undoes the earlier steps. A failure while switching off does not stop the other steps. A client that leaves interrupts neither (R8).
- [x] The error says whether the board can still reach the internet or that the jig cannot tell, and `wifi.status` never says off while any part may be open (R9).
- [x] `wifi.http` and the web proxy report each case in the plan's D3 as the device's, the jig's, invalid input or an answer (R10).
- [x] A cancelled `wifi.scan` ends within 1 s with a busy radio, and reports that the run ended (R11).

**E. MQTT**

- [x] When the access point ends while the broker starts, also when a new one starts at once, `mqtt.start` fails and no broker runs (R12).
- [x] The jig's client reconnects and subscribes again; the timeline has the loss, the return and the time between. A deliberate stop and a dead broker give neither event (R13).
- [x] While it is not connected, status and health say so and `mqtt.publish` fails with a jig error (R14).
- [x] `mqtt.subscribe` delivers what it has and ends with a jig error when the broker dies or the access point ends. It survives `mqtt.stop` and a restart (R15).
- [x] Clients with spaces or log text in their ID are shown correctly, and no client can make another one, or the jig's own, appear to disconnect (R16).
- [x] A new `eth0` address restarts the broker within 10 s with the same users, and the timeline has the reason, the address and the loss of retained messages. A failed restart is on the
      timeline and in status and health (R17).
- [x] Without an `eth0` address the broker keeps running, and status and health say that the agent's side is unreachable (R18).
- [x] The safe state is reached in time when the run ends during a broker restart (plan, Risks).

**F. Bluetooth LE**

- [x] A `ble.connect` that runs out of time names its phase and its number of attempts, and later jig errors give the attempts too (R19).
- [x] When BlueZ stops or restarts in any phase, the error is that BlueZ stopped (R20).
- [x] The run ending during a connect starts no new attempt, asks BlueZ to disconnect within 1 s, and reports the safe state only when the link is down (R21, N1).

**G. Bench, on the final code**

- [x] `make check-pi` has also passed after part E.
- [x] With a link up, the safe state is reached within 5 s, 5 of 5 times; the times are in the MR (N1).
- [x] `make check`, `make check-pi`, `make check-browser` and one `make fullrun` pass (N3), and so does the eval `jig-flash-unseen`.
- [x] A second `make deploy` in a row changes nothing.
- [x] Mosquitto's log lines on the Pi match those in the tests, and the error with `wlan0` down is reported as the jig's.

**H. MR**

- [x] All 29 entries are listed as fixed, with commit and proof, or as not a fault, with the evidence. Where there is no check, it says so.
- [x] Each Go fix has its failing test in an earlier commit; the exceptions of R21 and N1 were proved by breaking the code (N4).
- [x] No field of an existing call was removed or renamed (N2): the diff of `docs/reference.md` only adds,
      apart from four descriptions that were reworded.
- [x] The verifier and all three review axes have run, and unfixed findings are in `sdlc/inbox/`.

## Proof

Seams, as agreed: the HTTP API and the CLI with fakes at the edges of the drivers; the scripts as a whole with fake programs, in `make check`; the Pi and a board.

First red tests of each part:

- A: `sdlc/bin/status` with a local branch behind origin.
- B: a service stop during a flash that hangs opens the port again.
- C: `abcd`, a pause, `efgh` puts `efgh` on the timeline.
- D: a failing forwarding step leaves the firewall open.
- E: the access point ends while a slow mosquitto starts, and the broker stays.
- F: time runs out inside `Connect`, and the error blames the services.
