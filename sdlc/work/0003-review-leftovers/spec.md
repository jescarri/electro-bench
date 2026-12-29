# Spec 0003-review-leftovers: Fix the faults that reviews found and nobody fixed

Intent: ./intent.md
Risk: high  (changes token checks, how secrets are hidden, and the install on the Pi)

## Problem

An agent relies on the jig to keep secrets out of the run's record, to reach the safe state, to give the hold only to a client that is there,
and to say whose fault a failure was. Reviews found 29 places where it may not. All were read again in the code for this spec, and all are real;
entry 9 is mostly missing tests. Only entry 7 was measured.

## Solution

Each entry is fixed where it occurs. Where several share a cause, such as hiding secrets, they get one fix. When something fails halfway, the jig undoes it or says what
is still open. Existing calls keep working; answers gain fields.

"Entry N" below is entry N of the intent.

## User stories

1. As an agent, I want my secrets kept out of the timeline and the service log, or to be told that they are not, so that I can share a run's record.
2. As an agent, I want the safe state and WiFi switches to do what they report, so that a test without internet really has none.
3. As an agent, I want the hold to be free when its client is gone, and its status to be true, so that I do not wait for nobody.
4. As an agent, I want errors to name the right cause, so that I do not look for a jig fault in my firmware.
5. As an agent, I want the MQTT record complete, or its gaps marked, so that a missing message means the board did not send it.
6. As jescarri, I want a failed install to show what it did and to leave nothing that blocks the next one, so that I can just run it again.
7. As someone running the SDLC here, I want its status and the checks to use current facts, so that I take the right next step.

## Requirements

### Functional

**Secrets** (story 1)

- R1: No secret of 4 bytes or more given in a run is on that run's timeline, in whole or in part, as plain text. This holds when its serial line is split by a pause,
  the start or end of a run, a board change or the line length limit; when it overlaps itself or another secret; when it contains a line end; and when only part of it is matched by
  `serial.wait`. (entry 1)
- R2: When a run ends while the board is printing one of its secrets, the rest is not on the next run's timeline either. (entry 1)
- R3: Secrets are hidden in an MQTT payload before it is cut or encoded as base64 for the timeline. A text payload is cut between characters. (entry 13)
- R4: An operation given a secret of 1 to 3 bytes works, and its answer has a warning that names the field and says that the secret is not
  hidden elsewhere. An empty secret gives no warning. (entry 2)
- R5: `wifi.http` takes `secret_headers`, sent like `headers`. A name given in both, in any case, is refused as invalid input. Their values are treated as secrets.
  (entry 16)
- R6: The values of `Authorization`, `Proxy-Authorization`, `Cookie` and `Set-Cookie`, in any case, are hidden on the timeline and in the service
  log, in `wifi.http` requests and responses. For `Authorization` and `Proxy-Authorization`, the credential after the scheme is a secret by itself too. The caller still gets the full response. (entry 16)
- R7: The CLI's help marks every flag that takes a secret and names `--input -` as the way to keep it out of the process list. The skill says
  the same, and its examples with secrets use it. (entry 21)

**WiFi** (stories 2, 4)

- R8: When switching internet access on fails at any step, the steps already done are undone. When switching it off fails at a step, the remaining steps still
  run. A client that leaves does not interrupt either. (entry 4)
- R9: After such a failure the error says whether the board can still reach the internet, or that the jig cannot tell. WiFi status never says off
  while any part of the path may be open. (entry 4)
- R10: `wifi.http` answers `answered: false` only for what the device or the link to it did: refused, reset or closed connection, no route to the host, no answer in time, or a TLS
  failure. A fault of the jig, such as a missing interface, WiFi going off or the Pi's own name lookup failing, is a jig error. An invalid header is invalid
  input. Too many redirects is reported as an answer from the device. The web proxy separates the same cases. (entry 15)
- R11: A cancelled `wifi.scan` ends within 1 s, also when the radio is busy, and reports that the run ended, not a failed scan. (entry 17)

**MQTT** (stories 2, 4, 5)

- R12: When the access point ends at any moment while the broker starts, also if a new one starts at once, `mqtt.start` fails and no broker is left running. (entry 3)
- R13: When the jig's own client loses its connection while the broker runs, the timeline gets an event at the loss and one when it is back, with the
  time between and a note that messages may be missing. The client reconnects by itself, at most 5 s between tries, and subscribes again. A
  deliberate stop gives neither event. (entry 10)
- R14: While that client is not connected, `mqtt.status` and health say so, and `mqtt.publish` fails with a jig error. (entry 10)
- R15: A running `mqtt.subscribe` first delivers what it has, then ends with a jig error, when the broker dies or the access point ends. It stays open when the broker is stopped by
  `mqtt.stop` or restarted by the jig, and receives again after the next start. (entry 11)
- R16: Clients are shown as connected and disconnected whatever characters their ID has. A client's ID cannot make another client appear to
  disconnect. (entry 12)
- R17: When `eth0` gets a different address while the broker runs, the jig restarts the broker within 10 s, with the same users and passwords. The
  timeline gives the reason and the new address, and says that retained messages are lost. If the restart fails, that is on the timeline and in status and health. (entry 14)
- R18: When `eth0` loses its address and has no new one, the broker keeps running for the board, and status and health say that the agent's side is unreachable. (entry 14)

**Bluetooth LE** (stories 2, 4)

- R19: When a `ble.connect` runs out of time, its error gives the number of attempts, including the last, and names the phase it was in: scanning, connecting, or
  reading the services. Later jig errors give the number of attempts too. (entry 8)
- R20: When BlueZ stops during any phase of `ble.connect`, the error is that BlueZ stopped, not that the board could not be reached. (entry 9)
- R21: The run ending while BlueZ is connecting ends the attempt, as in N1. (entries 7, 9)

**Hold, runs and service** (stories 3, 4)

- R22: `hold.take` from a client that has gone starts no run. If the client goes while the new run reaches its safe state, that run is ended, and its
  record says why. (entry 5)
- R23: While a run ends, for whatever reason, `hold.status` says that it is ending and gives no expiry time. (entry 19)
- R24: Stopping the service while a flash outlasts the safe state's limit does not panic, and the serial port is not opened again. (entry 6)
- R25: A run's timeline file is closed once the run has ended and its last reader has finished. Readers still get the end of the run. (entry 18)
- R26: Serial output received before a run started is on neither its timeline nor its serial log. (entry 27)
- R27: When a request carries a token and the token file cannot be read, the API and the web proxy answer with a jig error, status 503, that does not
  name the file. Without a token the refusal stays as it is. (entry 20)

**Install and scripts** (stories 6, 7)

- R28: A failed install leaves no `policy-rc.d` of its own. The next install removes one left by an earlier failure, recognised by its exact content, and
  leaves anyone else's alone. (entry 22)
- R29: A failed install shows every step it had done, and says so when the Pi will undo its network change. (entry 23)
- R30: The install ends as successful only when `jigd` itself listens on 8080 and 8081. It fails, naming the program, when another one holds either port, or
  one of the broker's ports, 1883 and 18830. (entry 28)
- R31: `docs/installed-software.md` lists every package the install adds, including `wpasupplicant`, `nftables`, `iproute2`, `iw` and `rfkill`. (entry 24)
- R32: `make check-browser` uses `JIG_TOKEN` when it is set, and the saved login otherwise. (entry 25)
- R33: `sdlc/bin/status` reads a local branch only when it contains everything on GitHub's branch of that name, or when GitHub has none. (entry 26)
- R34: `make local-mosquitto` works when any of the libraries it needs are already installed. (entry 29)

### Non-functional

- N1: When the run ends during a `ble.connect`, the jig makes no new attempt and has asked BlueZ to disconnect within 1 s. With a link up, the safe state is
  reached within 5 s, 5 of 5 times on the board. It is reported only when the link is down. (entry 7)
- N2: Existing CLI and HTTP calls keep working: no field is removed or renamed.
- N3: `make check`, `make check-pi`, `make check-browser` and one `make fullrun` pass on the final code.
- N4: Each Go fix has a test that failed before it, in an earlier commit.

## Design

### Parts changed

- **Core, secrets**: one function hides secrets for both the timeline and the serial recorder: whole secrets first, longest first, then parts at a split.
  Secret input fields may be maps; each value counts as a secret. An operation can also mark a header value as secret by its name.
- **Core, runs**: every serial chunk keeps its arrival time, and only chunks from after the run's start go to that run. The recorder remembers across a split, and across runs,
  how much of a secret has passed.
- **Core, hold**: `hold.take` checks that its client is still there once the previous run has ended, and again after the new run's safe state.
- **Board driver**: once stopped, it does not take the port back, and late serial data is dropped.
- **WiFi driver**: internet access is a list of steps, each with its undo. The rule for what counts as the device's own behaviour is shared by `wifi.http`
  and the web proxy.
- **MQTT driver**: it watches for the end of the access point before it checks for one. It watches `eth0`'s address. Subscriptions belong to the driver, not to one broker process, as today.
- **Bluetooth LE driver**: `ble.connect` keeps its phase and its number of attempts, and every way it ends uses them. The order in which it disconnects does not change.

### API changes, all additions

- Any answer: optional `warnings`, a list of texts.
- `wifi.http` input: `secret_headers`, a map like `headers`.
- `hold.status`: `ending`, true while the run ends. `expires_at` is then absent.
- `mqtt.status`: whether the jig's own client is connected, and whether the agent's side is reachable.
- `ble.connect` errors: `attempts` in the details.
- A run's `end_reason`: a new value for a client that was gone when its run started.
- Timeline: events for the jig's MQTT client lost and restored, and for a broker restart with its reason.

Answers that change because they were wrong: `answered: false` becomes a jig error in the cases of R10, and 401 or 407 becomes 503 in the case of R27.

### Broker restart for a new address

The board and all MQTT clients are disconnected and must connect again. Retained messages and sessions are lost, because the broker saves nothing to disk. The agent's saved login
address is stale too after such a change; that is the CLI's matter and not changed here.

## Testing decisions

- **Seams**: the HTTP API and the CLI with fake drivers, as today. A driver's outside world is faked at its edge: the pseudo-terminal for serial, the fake
  WiFi system, a real mosquitto, the fake BlueZ.
- **New abilities the fakes need**: a driver whose safe state blocks (R22, R23); a forwarding step that fails (R8); a mosquitto that starts slowly (R12); a relay that cuts the jig's client
  (R13); an address source that changes (R17, R18); a BlueZ link that blocks while connecting and one that takes 2 to 3 s to disconnect (R20, R21, N1).
- **Prior art**: the tests for echoed secrets, passwords in logs and records, access point end, released runs, and a service that moves to a new address.
- **Scripts**: `sdlc/bin/status` in a temporary repository, and the install and mosquitto scripts with fake `ssh` and `apt` programs, all in `make check`.
  R28 needs its system path to be changeable for the test.
- **On the bench**: N1's times and N3. Where the check is not practical, the build MR says so.
- **Not tested**: a real `eth0` address change on the Pi, because it cuts the connection the test runs over; and a flash that really hangs, which is only faked.

## Out of scope

- From the intent: renewing DHCP leases, `bluetooth-dongle.md`, `flash-no-serial-data.md`, and new faults, which go to the inbox.
- Secrets from an earlier run that the board prints again, and secrets the board encodes, for example as hex or base64. The docs state both limits.
- Secrets inside URLs and bodies of `wifi.http`, unless they are also given as a secret in the run.
- The raw serial log, which keeps what the board printed, as documented.
- A job that outlives its run and disturbs the next run's `job.wait`: now in `sdlc/inbox/job-outlives-its-run.md`.

## Flagged concerns

- Short secrets are an exception to N6 of `0001-esp32-jig` (passwords never appear in run records): jescarri. Resolved: accepted in the intent, with the
  warning of R4.
- A board that stored a password in an earlier run and prints it at boot puts it on the new run's timeline: jescarri. Resolved: accepted and documented; the jig keeps no
  passwords after a run.
- A new `eth0` address interrupts a running MQTT test: jescarri. Resolved: accepted; the timeline gives the reason, so an agent does not blame the board.
- The web proxy's versions of entries 15 and 20 are not in the intent: jescarri. Resolved: fixed here, because the causes are the same.
- The install refuses when another program holds a broker port, which it ignored before: jescarri. Assumed: right. Because: `mqtt.start` would fail later
  with a less clear cause. Confirm: jescarri, on this MR.
- The 5 s limit in N1 rests on 5 measurements of 2.04 to 2.80 s, all on one Pi: jescarri. Assumed: enough margin. Because: the wait is probably
  BlueZ's own fixed timer. Confirm: jescarri, from the bench results.
- `sdlc/bin/status` was copied from the ai-sdlc harness, so its fix is only in this repo: jescarri. Assumed: the harness gets the same fix separately. Because: a
  later upgrade could bring the fault back. Confirm: jescarri.

## Decisions

- The broker restarts for a new address (jescarri). Not taken: a relay in the jig, which would keep the board connected, or only reporting it.
- The jig's MQTT client reconnects and the gap is marked (jescarri). Not taken: queueing messages in the broker, whose times would be wrong, or stopping the broker.
- Secret headers have their own field, and four known names are always hidden (jescarri). Not taken: either one alone.
- `mqtt.subscribe` survives a deliberate stop (jescarri), so that an agent can watch the board reconnect. Not taken: ending it whenever the broker is not running.
- The 1 s limit measures the jig's own part (jescarri): the answer comes when the link is down. Not taken: answering first, which could miss a link still being set up.
- Only the current run's secrets are hidden (jescarri). Not taken: remembering them until the service stops.
- When local and GitHub branches have diverged, GitHub's counts: it is what the gate sees. Not taken: always GitHub's, which would hide commits not yet pushed.
- Corrections to the intent, from reading the code: entry 1 is not caused by an ordinary operation in between, only by taking or releasing the hold. In entry 3 the safe state does stop the
  broker, so the fault lasts at most until the run ends. In entry 4 the board can also reach the internet while status says off, when the DNS step fails. In entry 17 the delay is about 1 s, not 5 s.
  In entry 24 `iw` and `rfkill` are missing too.
