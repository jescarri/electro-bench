# Faults that reviews found and nobody fixed

Most stood only in the descriptions of PRs #7, #10 and #31. On 2026-12-29 each of those was checked again by reading the code of `main` (`0a8861a`).
None was reproduced. Line numbers are from that day.

**An intent takes some of these entries. Remove only those from this file, and keep the rest.**

## First

- **The end of a secret can reach the timeline.** When a line is put on the timeline before it has ended (a pause of 1 second, or an operation in between), its
  end is hidden if a secret starts there, but the rest of that secret, in the next piece, is not. `internal/drivers/board/recorder.go:157`
- **Secrets under 4 characters are not hidden in serial lines or errors**, only in their own fields. That was a choice (`minSecret`); nothing tells the caller.
  `internal/core/timeline.go:55`
- **The broker can outlive the access point.** `mqtt.start` asks to be told of the access point's end only after the broker has started. If it ends in between, the
  broker keeps running. `internal/drivers/mqtt/mqtt.go:220`
- **A failed `wifi.internet` leaves the path half switched.** On: the firewall is open, and stays open when setting `forwarding` fails. Off: DNS is cut first, so when
  the firewall fails, the board still reaches addresses. `internal/drivers/wifi/ap.go:349`
- **The hold can go to a client that is gone.** `hold.take` waits for the previous run to end and does not look whether its caller is still there. The jig is then
  taken until the hold expires. `internal/core/hold.go:155`
- **The service may panic when it stops during a flash.** The flash gives the port back, which can start reading again after the log's queue is closed. Only when the
  flash did not end within the safe state's time limit. `internal/drivers/board/port.go:397`, `recorder.go:268`

## Then

Bluetooth LE, from the reviews of the retro of `0001-esp32-jig` on 2026-12-29:

- **Ending the run while a link is up takes 2 to 3 s, not under 1 s** as ticket 18 of `0001-esp32-jig` asks and has ticked (R24). Measured on the board, 5 of 5 times: 2.04
  to 2.80 s (such as run `20261229T212617-b1cf1270`). The safe state was reached each time. An ordinary `ble.disconnect` takes 2 s too, so the wait is probably BlueZ's own.
  The fake BlueZ disconnects at once, so `TestEndingTheRunStopsAConnect` cannot see it. Either the driver stops waiting, or the limit changes. `client.go:475`
- When `ble.connect` runs out of time, its error does not always say how many attempts it made, and a time-out inside BlueZ's `Connect` is reported as "the services
  were not known in time". `internal/drivers/ble/client.go:427`
- Not tested: BlueZ stopping during `ble.connect`, and the run ending while BlueZ's `Connect` call blocks. `internal/drivers/ble/connect_test.go`

MQTT:

- The jig's own client does not connect again and does not report that it was lost: messages are then missing from the timeline. `mqtt.go:278`
- `mqtt.subscribe` waits for its time limit and ends as normal when the broker has died. `mqtt.go:499`
- A client whose ID has a space is not shown as connected or disconnected. `broker.go:53`
- A long payload is cut in the middle of a character on the timeline. `mqtt.go:340`
- The agent's side does not follow a new address of `eth0` while the broker runs. `mqtt.go:240`

WiFi:

- `wifi.http` reports every failed connection as `answered: false`, also when the fault is the jig's own. `http.go:120`
- `wifi.http` has no secret field for headers, so an `Authorization` header is on the timeline. `http.go:27`
- A cancelled `wifi.scan` may sleep for up to 5 seconds when the radio is busy. `scan.go:56`

Core, CLI and service:

- The file of a run's timeline is synced but not closed when the run ends. Go closes it when it cleans up memory; until then the disk space of a deleted run stays
  in use. `internal/core/timeline.go:137`
- `hold.status` says "held", with an expiry time, while the run is ending. `hold.go:351`
- When the token file cannot be read, every client gets 401 as if its token were wrong; only the service's log has the reason. `internal/httpapi/server.go:84`
- A secret given as a CLI flag is in this machine's process list. `--input -` avoids that; the skill does not say so for every such flag.

Install and scripts:

- `policy-rc.d` stays on the Pi when `apt` fails, and the next install then takes it for someone else's and leaves it. No package can start its service after that.
  `deploy/pi-setup.sh:17`
- When `pi-setup.sh` fails, `install.sh` does not show which steps it had done. `deploy/install.sh:19`
- `wpasupplicant`, `nftables` and `iproute2` are installed if missing, but are not in `docs/installed-software.md`.
- `make check-browser` reads the token only from the CLI's saved login, not from `JIG_TOKEN`. `test/browser/check.sh:31`
- `sdlc/bin/status` prefers a local branch over the one on GitHub, so an old local branch gives an old answer. `sdlc/bin/status:66`

## Left out

- DHCP leases are not renewed: a decision, in the deviations of `0001-esp32-jig`.
- Fixed in the retro of `0001-esp32-jig`: the wrong log position in the check of `jig-flash-unseen`, and a write on the timeline before its connection.
- Not checked again, because the PRs do not say enough: serial output from before a run landing in the new run (#7), the port check of the install (#10), and
  `test/local-mosquitto.sh:36` (#31).
