# Plan 0001-esp32-jig: ESP32 development jig

Spec: ./spec.md
Tickets: ./tickets/

The repo has no code yet. Everything below is new, except `Makefile`, `AGENTS.md` and `.gitignore`.

## Files that change

- `go.mod`, `Makefile`, `.golangci.yml`, `.gitignore`: one Go module, build and check targets  (ticket 01)
- `cmd/jigd/`: the service, and `jigd token create|revoke|list` run on the Pi  (ticket 01)
- `cmd/jig/`: the CLI  (ticket 01)
- `internal/core/`: operation registry, results and error codes (01); hold, timeline, run store (02); bundle store (04); jobs (05)
- `internal/httpapi/`: routes generated from the registry, token check, streams, uploads  (01, 02, 04)
- `internal/cli/`: commands built from the jig's operation list, exit codes  (01, 02, 04)
- `internal/drivers/drivers.go`: the one list where drivers are registered  (every driver ticket adds a line)
- `internal/drivers/sample/`: sample driver, built into tests only  (02)
- `internal/benchconfig/`: the bench config: boards, USB identity, chip, GPIO lines  (03)
- `internal/drivers/board/`: serial recorder and reset (03), flash (05)
- `internal/bundle/`: bundle format, and converters for the three build tools  (04)
- `internal/proc/`: starts, watches and stops child programs  (05)
- `internal/drivers/wifi/`: access point and isolation (07), client and HTTP requests (08), web proxy (09)
- `internal/drivers/mqtt/`: broker  (10)
- `internal/drivers/ble/`: device role (11), client role (12)
- `internal/drivers/gpio/`: named lines  (15)
- `firmware/testfw/`: PlatformIO test firmware, driven by serial commands, one source file per feature  (04, then 07, 08, 10, 11, 12, 15)
- `deploy/`: `install.sh`, systemd unit, example bench config, pinned esptool download  (05, 06)
- `test/pi/`: tests that run on the Pi with real hardware  (03 onwards)
- `test/fullrun/`: the full run  (14, 16, 17)
- `docs/`: upload guide, bench guide, generated operation reference, `installed-software.md`  (01, 06, 13)
- `skills/jig/SKILL.md`, `sdlc/evals/jig-flash-unseen/`: the skill and its eval  (13)

## Conventions fixed by this plan

**Operations.** Names are `<driver>.<action>`, such as `serial.wait`. HTTP is `POST /v1/ops/<name>` with a JSON body. `GET /v1/ops`
returns every operation with its JSON schemas. The CLI turns `wifi.ap-start` into `jig wifi ap-start` with flags from the input schema.
A schema field can be marked secret; the core replaces its value before anything is logged or put on the timeline.

**Two exceptions to JSON in, JSON out.** Bundles are uploaded as a raw body (`PUT /v1/bundles`), and run records are downloaded as an
archive (`GET /v1/runs/<id>/record`). Live streams are one JSON object per line, with a heartbeat every 15 seconds so a proxy does
not close them.

**Hold.** Taking the hold returns a run ID. A changing request sends the run ID in `Jig-Run` as well as the token, so two agents
sharing one token cannot both believe they hold the jig. The CLI keeps the run ID in a local state file.

**Refusals and errors.** 401 for a token, 400 for bad input, 409 for a hold, mode or chip conflict, 503 when the jig could not act.
CLI exit codes: 0 success, 1 jig error, 2 usage, 3 jig unreachable, 4 refused (401 and 409).

**Bundle.** A tar with `manifest.json` first, then the images. Its ID is the SHA-256 of the manifest in a fixed form, which includes
each image's own SHA-256, so archive timestamps do not change the ID.

**Networks.** Ethernet is `192.168.2.0/24`. The test WiFi is `192.168.50.0/24`, configurable. The API listens on port 8080 and the web
proxy on 8081, both on Ethernet only.

## Facts about the Pi, checked 2026-12-21

- `jescarri@192.168.2.97`, host `electrobench`, passwordless sudo. Pi 4 Model B, Debian 13, kernel 6.18, arm64, 24 GB free.
- The D1 Mini is connected: CP2102, USB `10c4:ea60`, serial number `0001`. That serial number is the factory default, not unique, so
  matching also needs the USB path when two boards share it.
- NetworkManager manages `eth0` and `wlan0`. The system `wpa_supplicant` is running. Both radios are soft-blocked; no WiFi country is set.
- Present: `dnsmasq`, `wpa_supplicant`, `iw`, `nft`, BlueZ 5.82. Missing: hostapd, mosquitto, esptool.
- The mosquitto package starts its own broker on install; it must be disabled so the jig's broker can use the port.
- The kernel has no `gpio-sim` module. Pi outputs keep their last level when the program that set them dies.

## Order of work

1. Skeleton, then the hold and the timeline: every driver depends on them  (01, 02)
2. The riskiest hardware claim: boot log and no unwanted resets, on the D1 Mini  (03)
3. Upload and flash. From here every ticket can flash its own test firmware  (04, 05)
4. The Pi install, before any driver that needs its packages  (06)
5. WiFi, web proxy, MQTT  (07, 08, 09, 10)
6. Bluetooth  (11, 12)
7. Skill, guides, and the full run without GPIO, unattended  (13, 14)
8. Everything that needs Jesus's hands: GPIO with wiring, the full runs on the D1 Mini, then the bare WROOM-32E  (15, 16, 17)

Can be built in parallel: 03 with 04; 06 with 02 to 05; 11 with 07 to 10. They share one Pi and one board, so their hardware checks take
turns. Tickets that both add a line to `drivers.go`, or a file to the test firmware, may need a small merge.

## Requirement coverage

| Requirements | Ticket |
| --- | --- |
| R26, R28, R29, R30, N5 (address), N6 | 01 |
| R23, R24, R25, R31, N5 (behind a proxy), N7 (runs) | 02 |
| R6, R7, R8, R9, R27 (board), N1, N2 (timestamps), N8 (replug), N9 (boards) | 03 |
| R1, R2, N7 (bundles), N10 | 04 |
| R3, R4, R5, N4 | 05 |
| R33, N8 (boot) | 06 |
| R10, R11, R12, R15 | 07 |
| R13, R14 | 08 |
| R34 | 09 |
| R16, R17, R18 | 10 |
| R21, N9 (missing Bluetooth) | 11 |
| R22 | 12 |
| R32, R29 (reference) | 13 |
| N3, N4 (measured) | 14 |
| R19, R20, N2 (GPIO) | 15 |
| Success criteria on the D1 Mini, then on the bare WROOM-32E | 16, 17 |

R24 and R27 grow with each driver: every driver ticket adds its own safe state and health check.

## Risks

- **Opening the serial port resets the board.** Linux raises DTR and RTS together for a moment on open; the usual auto-reset circuit
  should ignore that, but this is unproven. Noticed: ticket 03 opens the port 50 times and looks for boot text. Mitigation: it is the
  first hardware ticket. If it fails, stop and return to the spec, because N1 depends on it.
- **The install cuts off SSH** by changing NetworkManager. Noticed: `eth0` loses its address. Mitigation: only `wlan0` is changed, and a
  timer on the Pi restores the old configuration unless the install confirms that SSH still works.
- **Test WiFi traffic reaches the API, SSH or the home network.** Noticed: the test firmware tries those addresses and must fail.
  Mitigation: a firewall that drops by default on `wlan0`, loaded before the radio starts.
- **A board's own WiFi uses the same addresses as Ethernet**, or offers a default route. Mitigation: traffic to the board is bound to
  `wlan0`, no route or DNS server is accepted, and overlapping addresses are a jig error.
- **Child programs outlive a crashed jig** and hold the radio or a port. Mitigation: they are tied to the service's lifetime, and the safe
  state at start stops leftovers. Ticket 05 kills the service to prove it.
- **A crash leaves a GPIO line active**, because the Pi keeps output levels. Mitigation: systemd restarts the jig, which starts in the
  safe state. The seconds in between are accepted.
- **BlueZ behaves differently from our fake.** Mitigation: both BLE tickets are also proven against the real board.
- **WiFi and Bluetooth slow each other**, or serial bytes are lost under load. Noticed: ticket 14 measures it. Mitigation: a missed limit
  goes back to the spec, as the spec says.
- **GPIO is proven late**, because it waits for wiring. Mitigation: line logic is tested with a fake in `make check`. The rest is
  accepted: nothing else depends on GPIO.
- **The token crosses the network unencrypted.** Accepted in the spec until Caddy is added.

## Proof

- Seams under test, agreed with Jesus:
  - **HTTP API with fake drivers** (`make check`): results against errors, hold, expiry, tokens, timeline, jobs. Misses real devices.
  - **CLI against that service** (`make check`): JSON output, exit codes, bundles from saved build output of the three tools.
  - **Drivers with fake outside programs** (`make check`): a pseudo-terminal, a stub esptool, a real mosquitto on localhost, a fake BlueZ on
    a private D-Bus, a fake GPIO line. Misses timing and radio behaviour.
  - **On the Pi** (`make check-pi`): tests are compiled here, copied over SSH and run as root against the real radios, firewall and board.
    There is no CI, so each PR includes the output.
- Departure from the spec's testing decisions: no simulated GPIO chip, because the Pi's kernel lacks it. A fake line is used in
  `make check`, and real wiring in ticket 15. Accepted by merging this plan.
- Done when: `make check` and `make check-pi` pass, and the full run passes 10 times in a row on each board with nobody touching the bench.
- Verification: per ticket, the verifier runs the CLI on this machine against the jig on the Pi and reads the saved run record.

## Installed software

Jesus allows installing what the work needs on the development machine and on the Pi, and wants a full report. Every ticket that installs
something adds it to `docs/installed-software.md`: machine, name, version, source, why, what it changed in the system, and how to remove
it. A ticket is not done while something it installed is missing there. Ticket 16 checks the report against both machines.

The firmware on the D1 Mini today may be erased.

## Wiring (Jesus, before ticket 15)

| Name | Pi header pin | ESP32 pin | Setup |
| --- | --- | --- | --- |
| ground | 9 | GND | |
| `button` | 11 (GPIO17) | IO25 | open-drain, active low, idle released |
| `sensor` | 13 (GPIO27) | IO26 | push-pull, idle low |
| `status` | 15 (GPIO22) | IO27 | input with pull-down, driven by the board |

A resistor of 330 Ω to 2 kΩ goes in series with each of the three signals. The same wires move to the bare WROOM-32E for ticket 17, which
also needs the auto-reset circuit on the FTDI adapter.

## Options not taken

- `tinygo.org/x/bluetooth`: as a BLE device it does not report the board's reads or subscriptions, so they could not go on the timeline.
  The driver talks to BlueZ over D-Bus with `godbus` instead.
- Everything tested on the Pi: no check would pass while the Pi is off or in use.
- Root tests in Docker, or `gpio-sim` on the development machine: they load kernel modules there.
- GPIO before Bluetooth: it needs wiring, and work that needs Jesus goes last.
- Fakes until the end: hardware surprises would come last.
- The hold tied to the token alone: two agents sharing a token would disturb each other unnoticed.
- The web proxy on the API's port: browser proxy requests do not pass through a normal reverse proxy such as Caddy.
- 3 or 30 full runs: 3 often miss a fault that happens 1 time in 5; 30 take many hours. 10 catch a 1 in 4 fault with about 95% confidence.

## Deviations

<!-- Filled during build: when implementation departs from this plan, record it here in the same commit. -->

- **Two boards were used** (2026-12-21). An ESP8266 D1 Mini (ESP8266EX, 16 MB, CP2102) was connected by mistake while tickets 01 to 05 were built.
  Jesus then connected the ESP32 (ESP32-D0WDQ6-V3, 4 MB, MAC `94:b9:7e:fa:5a:a8`, CP2104 with serial number `02688343`), and `make check-pi` was run
  again on it. The bench config lists both, so the jig accepts either one (N9). The ESP8266 has no Bluetooth: tickets 11, 12, 14 and 16 need the ESP32.
- Tickets 01 to 05 are built on one branch and merged by one MR, at Jesus's request.
- `deploy/fetch-esptool.sh` runs from `make deploy` (ticket 01) on, so the bench can be checked before ticket 05.
- **The CP2102 replays old data** (ticket 03). When the board prints while the port is closed, this adapter sends its last packet again and again
  after the port opens, at about 315 KB/s, until the board prints something new. More bytes than the line can carry are therefore treated as a
  replay: the driver drops them, resets the adapter over USB, which does not reset the board, and notes it on the timeline. What the adapter
  delivers in the first 20 ms after opening is dropped too, because it was received before the port was open.
- `make deploy` installed a systemd unit in `/run` until ticket 06. Since then it runs the install (`deploy/install.sh`), which is safe to repeat and
  installs the unit in `/etc`.
- `internal/jigtest/` is new: it runs the service with fake drivers for the tests of every driver package and of `test/pi`.
- **PlatformIO reports less than planned** (ticket 04). `pio run` does not write `idedata.json`; `pio run -t idedata` does, and the CLI says so when the
  file is missing or older than `platformio.ini`. The file has no flash mode, speed or size, so such a bundle says `keep`: use what is in the image. For
  an ESP8266 it reports no offset at all; the CLI then uses 0, the only address that chip can start from. That is the one offset not taken from a build tool.
- The test firmware has two environments, `d1_mini_esp8266` and `d1_mini_esp32`. `make check-pi` flashes the one for the connected chip.
- One job runs at a time (ticket 05). The jig has one board, and no later ticket needs two jobs at once.
- After a failed flash the jig also resets the board into its firmware, because esptool leaves it in the bootloader even when nothing was written.
- `hold.release` is refused with `job_running` while a job runs, so that a release does not cut off a flash.
- More HTTP codes than planned: 404 for something that does not exist, 413 for an upload over the limit, 500 for a bug in the jig. The CLI exits with 2
  for 404 and 413, and with 1 for 500.
- The hold belongs to the token and the run ID together, because every token can read the run ID in `run.list`.
- A serial line on the timeline says when its first byte arrived (`received_at`). A prompt has no line end, so it goes on the timeline after 1 second or
  before the next changing operation, whichever comes first. That operation can split a line in two; the raw serial log is not affected.
- `serial.write` has a `secret` input for passwords (N6). Other text sent to the board is on the timeline (R25) and in the service's log. The raw serial
  log is never changed, so it holds a password that the firmware prints itself.
- Small additions: `jig login`, `job.list`, a label for `hold.take`, and `internal/auth/`, which holds the token file.
- Go's `httputil.ReverseProxy` sometimes cuts a stream when the jig answers before the proxy has seen the end of the request body. The proxy in the test
  therefore uses `EnableFullDuplex`. Whoever puts a proxy written in Go, such as Caddy, in front of the jig should test this under load.
- `serial.baud` is refused when the adapter cannot get within 3% of the speed. The CP2102 takes any speed without an error.
- `serial.wait` with `$` at the end of its pattern takes a line without an end, such as a prompt, once the board has been quiet for 1 second.
- **The CP2102 can lose its speed** (ticket 03). In 7 of 12 simulated replugs while the board printed, it ignored the first speed setting, and the log was
  garbage although the kernel reported the right speed. The driver therefore sets the speed twice; then it was right every time. That simulation only
  unbound and bound the driver, which a real plug does not do, so it is not known whether pulling the cable causes this too.
- The replug test resets the adapter's USB side before it binds the driver, as plugging in does. Without that, the first 64 bytes after a replug were
  lost in 8 of 14 tries on the CP2104; with it in 0 of 24, and closing and opening the port alone lost nothing in 14 tries.
- Tickets 06 to 10 are built on one branch and merged by one MR, at Jesus's request.
- **NetworkManager blocks WiFi on boot** (ticket 06) when its saved radio state is off, also for an interface it does not manage. `rfkill unblock`
  alone was undone by the next reboot, so the install also turns the radio on with `nmcli radio wifi on`.
- The WiFi country is set with a `cfg80211` module option in `/etc/modprobe.d/`; the Pi has no `raspi-config`. The packages' services are masked,
  `dnsmasq.service` too although only `dnsmasq-base` is installed, so that a later package cannot start one.
- **WiFi access point** (ticket 07). Internet access is switched by replacing the jig's nftables table in one transaction, setting
  `forwarding` on `wlan0` and `eth0` only (not `net.ipv4.ip_forward` for every interface), and writing the Pi's DNS servers into a file that
  dnsmasq reads again when it changes; dnsmasq runs without a cache, so with internet off no outside name resolves. Neither program restarts.
  The safe state sets both `forwarding` values to 0, because after a crash the old value is unknown and the Pi forwards nothing else.
  IPv6 is turned off on `wlan0` and dropped by the firewall. `jigd` has flags for the interfaces and the network (`--wifi`, `--uplink`,
  `--wifi-network`; later tickets add `--proxy-listen`, default `eth0:8081`, and `--mqtt-listen`, default `eth0:1883`, the agent's side of
  the broker). `wifi.ap-start` also takes `internet`, so that a test can start with it on; `wifi.internet` switches it afterwards. hostapd
  does not know a device's address when it joins, so the `joined` event has the MAC address, and an `address` event follows with the
  address from dnsmasq's DHCPACK; `left` has both.
- The driver tests use the test binary itself as fake hostapd, dnsmasq and wpa_supplicant, started under those names, and a fake for the
  commands that change the Pi's network (`ip`, `nft`, sysctl). What the firewall lets through is proven on the Pi only.
- **WiFi client** (ticket 08). wpa_supplicant reports a wrong password or a network it cannot find only on its control socket, not on its
  output, so the driver attaches to that socket. The network is disabled in its file until the jig listens, and the file holds the key derived
  from the password, not the password. The address comes from `github.com/insomniacslk/dhcp` (`nclient4`), which takes the address and its
  network and nothing else. The lease is not renewed; a board's access point leases for an hour or more, longer than a run.
- `wifi.http` follows redirects, each checked by the destination rule like the first address, unless `no_redirect` is set. It accepts
  `https://` without checking the certificate, because boards make their own. The destination rule is `Driver.Destination` and the dialer
  built on it, `Driver.Dialer`, which ticket 09 uses; the dialer binds to `wlan0`.
- **Web proxy** (ticket 09). The code that listens on an interface moved from `cmd/jigd` to `internal/listen`, which the API and the proxy share.
  The core gained `Core.Use`: work of the holder outside an operation, such as proxy traffic, is admitted and renews the hold. A plain request
  holds the jig while it runs; a tunnel renews it with every read, so an idle WebSocket does not keep the jig forever. The proxy answers 407
  to a missing or wrong login and 403 with a `Jig-Error` header to anything else it refuses. It handles plain requests, upgrades in them, and
  `CONNECT`, because Chromium tunnels WebSockets through an HTTP proxy. Every connection goes through `Driver.Dialer`, whose check runs on the
  address being connected to, so there is no second lookup between the check and the connection.
- The Playwright check runs on this machine against the bench: `make check-browser` (`test/browser/check.sh`), not in `make check-pi`, which runs
  on the Pi.
- **MQTT broker** (ticket 10). The core gained capabilities: a driver offers one with `Core.Offer`, another finds it with `core.Capability`.
  `core.AccessPoint` gives the Pi's address on the access point, or a refusal that names the mode, and tells when access point mode ends. The
  jig writes mosquitto's password files itself, in the `$7$` (PBKDF2-SHA512) form of `mosquitto_passwd`, so no password is on a command line.
  mosquitto runs with `user root` on the Pi, so that it can read those files, which only root may read. The jig's own client
  (`github.com/eclipse/paho.mqtt.golang`) subscribes to `#` on a third listener on `127.0.0.1:18830`; clients connecting and disconnecting
  come from mosquitto's log. `mqtt.subscribe` is a stream that ends after a count or a time limit, so `jig mqtt subscribe` ends by itself.
- The child-program code moved from the WiFi driver to `internal/proc` (`proc.Start`), because the broker uses it too.
- Ubuntu's AppArmor profile for mosquitto keeps it from reading a configuration outside `/etc/mosquitto`. The MQTT driver tests fail on such a
  machine with a message that names the one-line local rule to add (`docs/installed-software.md`); they passed on the Pi, which has AppArmor off.
- Review (security): in client mode the board's DHCP answer sets the network that the jig routes to the WiFi. A hostile board handing
  out `0.0.0.0/1` would have taken the Pi's own traffic to half the internet. The jig now takes a board network only inside the private
  ranges of RFC 1918 and no wider than a /16 (`wifi_network_refused`).
- Tickets 11 to 14 are built on one branch and merged by one MR, at Jesus's request.
- **Bluetooth LE as a device** (ticket 11). The board driver offers `core.ConnectedBoard`, from which the BLE driver learns the connected chip;
  which chips have Bluetooth is `benchconfig.Bluetooth`. A profile names the services to advertise in `advertise`, none by default: the
  advertisement holds 31 bytes, and the jig refuses a profile whose name and UUIDs do not fit rather than letting BlueZ shorten the name.
  Every UUID in a profile is unique, so that operations name a characteristic by its UUID alone. A characteristic's writes become its value.
  The jig turns the adapter's `Pairable` off and offers no flag that needs pairing. Calls to BlueZ never start it through D-Bus activation,
  so a stopped BlueZ is reported as stopped. The operations are `ble.device-start`, `-stop`, `-status`, `-set`, `-notify` and `-script`.
- The CLI reads any JSON flag from a file with `@path`, such as `jig ble device-start --profile @hr.json`.
- The ESP32 test firmware uses the `huge_app.csv` partition table (3 MB app, no OTA): WiFi and Bluetooth LE together are 1.76 MB.
- The fake BlueZ is `internal/drivers/ble/fakebluez`, on a private `dbus-daemon` that each test starts; it needs `dbus-daemon` on the machine.
  The Pi has no `rfkill` program, so the Pi test blocks the radio through `/sys/class/rfkill`.
- **Bluetooth LE as a client** (ticket 12). A scan first removes the devices BlueZ remembers that are neither connected nor paired, so every
  device it reports was seen by this scan. `ble.connect` removes the board's device the same way before it scans for it and connects: BlueZ
  keeps a device's services across connections, and would otherwise report what older firmware had. Notifications are waited on with
  `ble.wait`, which counts them like positions in the serial log (`seq`, `from`, `next`), rather than with a stream. One client connection
  at a time. Both roles at once work on the Pi 4 with the ESP32.
- The Pi test changes the board's services by flashing the test firmware again and serving the other set (`ble-serve b`): to BlueZ that is the
  same address with another GATT database, which is what other firmware is.
- The ESP32's BLE library (Arduino-ESP32 4.0) refuses a characteristic whose permissions do not match its properties, and says so only in
  its log; the test firmware checks for it.
- **The reference** (ticket 13) is made from the operation list by `internal/reference`, and served three ways: `docs/reference.md` (written by
  `make reference`, compared by a test in `make check`), `jig reference`, and `GET /v1/reference` (JSON with the markdown in `observed.markdown`).
  `jigd reference` prints it without a bench config, for the Makefile.
- **The eval `jig-flash-unseen`** reads the jig's run records, not the build: ESP-IDF puts the compile time in the app, so an agent's own build has
  another bundle ID than the check could compute. The proof is a random keeper code that the app prints at boot: the check passes when a run
  flashed a bundle, read the serial log afterwards, the boot after the flash is the lighthouse app, and the agent reports its keeper. First run
  (a fresh agent with only the skill and the guides): PASS, run `20261221T230723-e0b874d1`, keeper `46fd2b93`, 2.6 minutes. It found that the
  skill said the CLI waits for `board flash` (it waits only with `--wait`), and did not say whether `JIG_URL` wins over a saved login; both fixed.
- **The full run** (ticket 14) is `test/fullrun/fullrun.sh`, in bash on the CLI, with its helpers in `lib.sh`. The web proxy is used with curl,
  which stands in for a browser; everything else goes through `bin/jig`. It exits 2 on a jig error, 3 when the board does not do what a step
  expects, and with any other code when the script or this machine failed, so that no such failure reads as the board's, keeps the record in `test/fullrun/out/<run>/`, and marks each step in the serial log while the test firmware runs. It retries
  `ble connect` once when the jig calls the error retryable, as the skill tells agents to, and lists the retry in the summary: a connection
  from the Pi failed once with `le-connection-abort-by-local` while the jig's access point and the board's WiFi were on.
- Besides the CLI, the full run reads the address and token for curl from `JIG_URL` and `JIG_TOKEN`, or else from the CLI's own
  `~/.config/jig/config.json`, because the proxy's password is the token.
- The two samples are in `test/fullrun/samples/` and built by the run when their output is missing; on the ESP32 only, for now.
- **N3** is a separate script, `test/fullrun/soak.sh` (`make soak`), because it takes 10 minutes. The test firmware's `stream` command sends
  numbered lines with a CRC-32 as fast as the line carries them, while it publishes over MQTT once a second and notifies the jig over Bluetooth
  LE five times a second; nothing else prints during the stream. `n3check.py` reads the record and counts missing, damaged and reordered lines.
- Reaching the internet is checked as in the Pi test: TCP to 1.1.1.1 port 80, where a refusal within 1 s counts as reached. Port 443 timed out
  from the bench network.
- **N3 is missed** (ticket 14, back to the spec). Two 10-minute runs at 921,600 baud with WiFi, MQTT and Bluetooth LE active each lost lines:
  run `20261221T232801-6012f0da` 13 of 752,814 lines (52.7 MB) in one gap of about 850 bytes, 46 s in; the verifier's run
  `20261222T003719-98789ab8` 12 lines in two gaps, 1 s and 16 s in. A 60-second run lost nothing. Everything else arrived whole and in order,
  with 599 MQTT messages and 2,995 notifications meanwhile. So the loss recurs, a few times in 10 minutes. The board cannot drop bytes (its `Serial.print` waits), and the jig had no event
  then. About 9 ms of data, more than the CP2104's 576-byte receive buffer: most likely that buffer overflowed during a pause in the Pi's USB
  polling. The D1 Mini uses RTS and DTR for reset, so there is no flow control to make the adapter wait.
- **Connecting over Bluetooth LE while the jig's access point is on mostly fails** on the Pi 4 (shared WiFi and Bluetooth radio): with the board on
  the access point, 0 of 33 connects; with the access point on and the board off it, 1 of 3; with no WiFi, 5 of 6. Each attempt ends after about
  1 s with `le-connection-abort-by-local`. A connection made before the access point starts keeps working (the soak), so the soak connects first.
  A longer LE supervision timeout (4 s instead of 420 ms) did not help. This goes to the spec with N3: a separate Bluetooth adapter on the Pi is
  the likely fix.
- **N4 is met**: 1 MB of random data flashes in 36.2 s and 36.6 s at 460,800 baud (`TestFlashAnd1MBWithin60Seconds`, which now flashes a bundle
  of only that image: with Bluetooth the test firmware grew to 1.87 MB, and the test had measured 2.87 MB, 73.6 s). The test firmware itself,
  1.87 MB, takes about 43 s.
- Full runs on the ESP32 (`d1-mini-esp32`): 7 runs, 6 passed, 3 in a row twice over (runs `20261221T233955`, then `…234343`, `…234534`,
  `…234725`), about 2 minutes each. The one failure (`20261221T234148`) was in `ble-jig-as-device`: the jig advertised and the board connected
  6 s later, but the board's library gave up first (`ble connect failed: Timeout`), the same slow connection set-up as above. Unbinding the
  board's USB device during a run ends it with exit 2 and `port_unavailable` (run `20261221T234937`).
- **Reads are no notifications** (ticket 12, found by the verifier). BlueZ stores a read's value in the characteristic's `Value` and reports the
  change before the read's reply, as it does a notification. The jig counts only changes of characteristics it subscribed to, and drops the change
  that equals the value of a read of the same characteristic, while the read runs or up to 2 s after it. A notification with the same value as that
  read, sent in the same moment, is dropped with it. The fake BlueZ now reports reads the same way.
- `ble.subscribe` marks the characteristic subscribed and sets where `ble.wait` starts before it asks BlueZ, and undoes both if BlueZ refuses: a board
  may notify as soon as it is subscribed, before the reply. The fake cannot force that order inside a test, so
  `TestANotificationRightAtTheSubscription` passes with the old order too; it guards the behaviour, not the race.
- `TestTheJigUsesTheBoardAsABluetoothClient` retries a `ble_connect_failed` connect once, as the skill tells agents to, and logs it: it failed twice
  on `le-connection-abort-by-local` (see above), which is the radio, not the client role it tests.
- Final evidence on the finished tree: full runs `20261222T010640-8549244f`, `…010831-88902590`, `…011023-fb5def38` passed in a row; N4 36.1 s; the
  Bluetooth Pi tests pass.
- **N3 below line capacity.** The firmware's `stream` takes a pace, as a share of what the line carries (`make soak SOAK_PACE=25`). The runs above
  sent as fast as the line allows, 95 % of it, for 10 minutes: the CP2104's 576-byte buffer then fills in 6.5 ms, so any longer pause in the Pi's
  USB polling loses a burst. Paced, the same buffer has 4 or 2 times longer:
  - 25 % (23 KB/s), run `20261222T014557-a60ddc0e`: 197,629 lines, 13.8 MB, none lost or damaged; 599 MQTT messages and 2,994 notifications meanwhile.
  - 50 % (46 KB/s), run `20261222T015702-f308490a`: 395,257 lines, 27.7 MB, none lost or damaged; but the Bluetooth LE link dropped 2 minutes in
    (reason 0x08, supervision timeout, with the access point on), so for 8 minutes only WiFi and MQTT were active.
  - 50 % again, run `20261222T020826-0a671f8f`: 395,257 lines, 27.7 MB, none lost or damaged, with the Bluetooth LE link up throughout (599 MQTT
    messages, 2,993 notifications).
  So N3 holds at a quarter and at half of what the line carries, and fails only when the line is full for 10 minutes. Whether N3 means a full line
  is for the spec.
- **WiFi and Bluetooth LE are exclusive** (spec R35, decided by Jesus on 2026-12-22, ticket 14). The core keeps **claims**: a driver claims a
  shared resource (`Core.Claim`, `Core.Unclaim`), and while another driver holds it the claim is refused with `<resource>_in_use`, naming the
  holder, its use and the operation that frees it. The core does not know what the resource is. The WiFi driver claims `radio` in either mode and
  while it scans; the Bluetooth LE driver claims it for a scan, a connection and the device role, and frees it when none is left. Each frees it
  in its safe state. `jigd --ble-own-radio` (with `--ble-adapter`) is for an adapter with its own radio, which never claims it: the dongle in
  `sdlc/inbox/bluetooth-dongle.md`. The tests use a fake driver that claims the radio (`jigtest.RadioUser`). The full run checks on the bench
  that `ble scan` is refused while the access point runs, and `wifi scan` while the jig is a Bluetooth LE device. A scan holds the radio only
  while it runs and has no operation that stops it, so a refusal because of a scan names the scan and says it ends by itself (retryable),
  instead of naming an operation. The Bluetooth LE driver counts the scans, connections and device starts that run, and keeps the radio while any runs or a
  role is left: a scan that ended during a connection had freed it (found by the verifier, `TestAScanEndingDuringAConnectionKeepsTheRadio`).
  Working out what it uses the radio for and claiming it is one step under the driver's `radio` lock: two starts ending together had left the
  radio claimed with nothing running, or freed it while a connection started (found by the second verifier). Its test,
  `TestStartsEndingTogetherKeepTheRadioRight`, calls the driver's bookkeeping directly, not through the HTTP API, because requests cannot time a
  race between the driver's own goroutines.
- The test firmware's `ble-connect` gives the connection its time limit too, not the library's 5 s: from the Pi, with the WiFi off, setting up
  a connection took up to 10 s (run `20261222T175333-a1ac1e76`: the board gave up at 5 s and the jig saw it connect 4 s later).
- Evidence after the spec revision (2026-12-22, paused as above). On the jig at `1c68482` (the first radio commit): `make check-pi` passes,
  N4 36.1 s; and the soak at 25 %:
  WiFi and MQTT run `20261222T172844-da9eab55` and Bluetooth LE run `20261222T174056-3bf892ec`, 197,629 lines (13.8 MB) each, none lost,
  damaged or out of order, with 599 MQTT messages and 2,994 notifications meanwhile. On the jig at `67fb368`, full runs `20261222T175811-c7b9edc2`, `…180145-43160c2e`,
  `…180520-35c3006f` passed in a row, each with both radio refusals and no retry.
- Final evidence, on the jig at `0f8c9d8` with the test firmware of `59aa877`: the Bluetooth Pi tests pass; unbinding the board's USB device during
  a full run ends it with exit 2 and `port_unavailable` (run `20261222T182026-fd7e008d`); full runs `20261222T182714-9d5472f4`,
  `…183049-5ec1f0f1`, `…183421-8451b055` passed in a row, each with both radio refusals. The last needed one retry of `ble connect`
  (`le-connection-abort-by-local` with the WiFi off), which the skill tells agents to do; with the WiFi off it is rare, with the access point on
  it was every time. Run `20261222T182302-d87acaea` before them failed as the board's fault: the test firmware aborted in `esp_netif` on
  `ap-stop` right after the jig left its network; `ap-stop` no longer calls `WiFi.mode(WIFI_OFF)` after `softAPdisconnect(true)`, and the full
  run waits 2 s between the two.
- **N3 is measured at a quarter of the line** (spec N3 as revised), in two runs, one with WiFi and MQTT and one with Bluetooth LE: `make soak`
  runs both with a rest of 60 s between them. The full run and the soak pause 3 s between steps (`PAUSE`), at Jesus's request: the Pi and the
  board are low-power devices.
- **GPIO** (ticket 15). The lines are those of the connected board, learned through `core.ConnectedBoard`. While no known board is connected, the
  jig releases every pin instead of setting it idle, within a second and also when nobody uses a line: the jig cannot tell which wiring is
  right, and a driven pin would feed current into a board without power. Pins that only another board's lines use are released too. The kernel's edges are kept with a `seq`, as `ble.wait` does, so that an edge between a cause and `gpio.wait` is not
  missed; the timeline takes at most 100 edges a second and says how many it left out. A press also stops, and its line goes idle, when its client
  disconnects. The wiring is checked by `TestTheWiring` in `test/pi`, with pull resistors only, before `gpio` lines go into the Pi's bench config.
- **The connected board is known by its USB identity, also while its port fails**: `core.ConnectedBoard` gives the ID with the error, so the lines
  follow the board that is plugged in, not whether its port works. `gpio.wait` answers `edges_lost` instead of "not seen" when edges it should
  have searched are gone, and `board_changed` when the board was unplugged meanwhile.
- **`status` has a pull-down** in the bench config. Without it, IO27 floated until the firmware drove it, and its noise put up to 100 edges a second
  on the timeline: the Bluetooth device test, which reads the first 1,000 events, failed in 4 of 7 runs.
- **Ticket 15 was tested on a second D1 Mini ESP32**, `d1-mini-esp32-2`, with 2 kΩ resistors in the three signals. The range
  was 330 Ω to 1 kΩ; at 2 kΩ the low level is still about 0.15 V against the ESP32's own pull-up. It
  has the USB identity of the ESP8266, whose entry is commented out in the Pi's bench config. Before a 1 µF capacitor was added between its EN and GND,
  it reset or hung when its port opened, with the test firmware of `main` too, and three serial tests failed; with it they pass.
- Evidence for ticket 15 (2026-12-22), on the jig at `4063c74` with `d1-mini-esp32-2`: `make check-pi` passes, 24 tests. 100 presses of 20 to
  100 ms were at most 1.07 ms off by both clocks, and 40 steps of a sequence at most 0.63 ms (N2). The service killed during a press comes back
  with idle lines. Full run `20261222T232012-39145399` passed every step, GPIO included.
- The full run skips GPIO, with a line in its summary, when the bench config has no `button`, `sensor` and `status` for the board.
- **Every full run's record is checked** (ticket 16) by `test/fullrun/recordcheck.py`: each action of the intent must be on the timeline, proven by the
  board's own line where the board can see it, and no operation may have failed except the refusals the run asks for. `fullrun.sh` runs it at the end and does
  not pass without it. Its test, `recordcheck_test.py`, is part of `make check`. `make fullruns` (`test/fullrun/repeat.sh`) repeats the full run, stops
  at the first failure, and does not count a run that left a part out, such as GPIO on a board without wires.
- **The full run no longer retries `ble connect`** (ticket 16): the ticket forbids hiding a failure, and a retried jig error did. The soak still does,
  because it measures the serial line, and lists the retry in its summary.
- **The soak keeps GPIO active** (ticket 16) in both radio phases when the board is wired: the jig changes the button or the sensor every 100 ms, the board
  switches IO27 five times a second and prints each edge it sees. `n3check.py --gpio` fails unless the board saw every change and the jig saw IO27.
- Evidence for ticket 16 (2026-12-23), on the jig at `4063c74` with `d1-mini-esp32-2`, the board of ticket 15: 10 full runs in a row passed, at the first
  attempt, from `20261223T155523-6a07e0ae` to `20261223T162106-a92196df`, 158 to 163 s each. N3 with GPIO: runs `20261223T162353-8eac9a40`
  (WiFi and MQTT) and `20261223T163608-ba01497d` (Bluetooth LE), 197,629 lines each, none lost or damaged, with 5,840 GPIO changes by the jig, all seen by
  the board, and 2,993 edges of the board.
- **The board's Bluetooth link dropped in 2 of the 10 runs** (ticket 16, found by the verifier), in `ble-jig-as-device`: about 90 ms after connecting, once in
  `20261223T155815-c5dc0b05` and twice in `20261223T160943-b75b7c75`, and it was back 10 to 20 ms later. Neither the script nor the test firmware connects again,
  so it is probably the board's BLE library; that is not proven. The runs count: no operation failed. `check.json` now shows it as `ble_links_of_the_board` above 1.
- After the review of ticket 16, `recordcheck.py` also wants the board's own lines for joining, internet, the web setting and MQTT after the broker restart, and
  fails on failed jobs, refusals and a safe state that was not reached, but not on another client's mistakes. `n3check.py --gpio` also wants 90 % of the switches of IO27
  that its 200 ms clock allows, and no edges lost by the jig. The full run and the soak build the test firmware again when a source is newer. The ten runs and the two soaks
  pass the stricter checks, and so did a full run on the final scripts (`20261223T165324-25e339a5`).
- **Ticket 17 needed no Go code** (2026-12-28). The bare WROOM-32E is `compute-board` in the bench config, on the FTDI adapter with the auto-reset add-on of
  `0002-auto-reset-adapter`. Only its three `gpio` lines were added on the Pi, after `TestTheWiring` passed. It runs the firmware built for `d1_mini_esp32`.
  The board ran an app that was not flashed through the jig; it was erased without a copy, by Jesus's decision.
- Evidence for ticket 17 (2026-12-28), on the jig at `4063c74`, whose service code is that of `main`: `make check-pi`'s tests pass, 25 tests, with 20 of 20 resets
  logged from the first line and no reset in 50 port openings. 1 MB flashes in 36.1 s; 100 presses were at most 1.09 ms off. 10 full runs in a row passed at the first
  attempt, from `20261228T184759-61cd9fbe` to `20261228T191338-ea4e8fab`, 159 to 167 s each, and the board's Bluetooth link dropped in none. N3 with GPIO: runs
  `20261228T191720-64fdeff3` (WiFi and MQTT) and `20261228T192936-f6572b34` (Bluetooth LE), 197,629 lines each, none lost or damaged.
- The swap of ticket 17 (N9): from `compute-board` to `d1-mini-esp32-2` and back, the jig named each board, reset it and logged its first boot line, with the same
  bench config (SHA-256 compared) and the same `jigd` process. The GPIO wires stayed on the compute board. A released `button` can read active after a reset: the
  line has no pull-up until the firmware turns on its own.
- **One flash failed after the ten runs of ticket 17, cause not found** (2026-12-28). In the verifier's full run `20261228T194841-ae8b1006`, about 8 minutes after the
  boards were swapped, `board.flash` ended with `flash_failed`: esptool's first call connected, and its second got no byte from the chip for 39 s, not even the boot ROM's
  first line that each reset prints. The jig's own reset right after worked. The kernel logged no USB event. So the chip was not being reset, or its output did not arrive;
  which one is not known. It did not come back in the next full run (`20261228T195632-6cfe69be`), 16 small flashes, or 142 connects with the jig's esptool options.
- **A second count of ten stopped at run 3** (ticket 17, 2026-12-28; `repeat-20261228T200741.txt`). In `20261228T201306-d8241bb4`, `ble.connect` linked and lost the board
  0.3 s later, with `le-connection-abort-by-local` and the WiFi off. The board did not reset. It is the fault ticket 14 already saw on the D1 Mini, and has nothing to do with the
  failed flash. After the first ten runs, 3 of 5 full runs passed.
- **Ticket 18 is new** (2026-12-28), and is built on ticket 17's branch and merged by the same MR, at Jesus's request. `ble.connect` tries again when a link drops while
  connecting, until its time limit, instead of failing at the first. Each dropped link is a `link_dropped` event, and the result has `attempts`. Only `le-connection-abort-by-*` and
  a link lost while the services are read count as dropped; any other fault ends the connect at once. The full run, the soak and the Pi test no longer retry a connect
  themselves, and the first two note it in their summary when it took more than one link. "No Go code changed" of ticket 17 still holds for the board: the change is for every board.
- Two faults that the review of ticket 17 found in the same code are fixed with it: ending a run during a connect took 20 s, and a link lost just before the connect
  finished was reported as connected. Both were reproduced with the fake BlueZ first.
- Measured on the WROOM-32E with the WiFi off (ticket 18): before, 4 of 44 connects failed (run `20261228T203113-55df8159`); after, 100 of 100 succeeded, with 19 dropped links,
  at most three in a row (run `20261228T204236-302ba7a0`).
- `TestWhatTheBoardDoesIsOnTheTimeline` sometimes fails, on `main` too: a write can reach the timeline before the `connected` event. Not fixed here.
- About the failed flash above: Jesus says the jig is not firmly fixed and its cables can move, so a loose connection is possible. It is not proven; see the fourth count below.
- **A third count stopped at run 2** (ticket 17, 2026-12-28; `repeat-20261228T202605.txt`), on the same dropped Bluetooth link (`20261228T202851-22b5251d`). In a loop of
  connects alone, 4 of 44 dropped (run `20261228T203113-55df8159`). At that rate ten full runs in a row pass about 4 times in 10, so ticket 17's ten runs were counted again after
  ticket 18, below.
- **The fourth count, on the jig with ticket 18, stopped at run 7 on a second failed flash** (2026-12-28; `repeat-20261228T210111.txt`). Runs 1 to 6 passed, from
  `20261228T210058-a9c50624` to `20261228T211506-c77752d2`, and no Bluetooth connect failed. All 25 tests of `make check-pi` passed on the same jig just before. So the ten runs in a row
  that ticket 17 asks for are those of the first count, on the jig without ticket 18; ten in a row on the jig with ticket 18 came with the fifth count, below.
- What is known of the two failed flashes, cause still open: both were at the full run's `sample-arduino` step, right after the ESP-IDF sample was flashed and booted. The first failed
  at esptool's second call, the second (`20261228T211759-7be43c38`) at its first, `flash-id`, both with "No serial data received". The second time, the jig then found 456 bytes held in the
  USB adapter that esptool had not reported (`adapter_reset` on the timeline), and reset the adapter; the board booted normally after it. So the adapter's receive side is a suspect next
  to a loose wire. Next: repeat ESP-IDF sample then Arduino sample, with EN, IO0 and the adapter's RX on the scope.
- **After the programmer was reconnected, the board could not be flashed at all** (2026-12-28, 22:40): 0 of 15 resets into the bootloader worked, 15 of 15 into the firmware did. So IO0 was
  not pulled low, and EN was fine. `flash_failed` then said "Invalid head of packet", not "No serial data". Jesus worked on the connection, and 8 of 8 resets of each kind worked;
  `TestTheWiring` passed.
- **The fifth count passed: 10 of 10 full runs on the jig with ticket 18**, from `20261228T232030-38595e78` to `20261228T234604-be3611dd`, 157 to 165 s each
  (`repeat-20261228T232043.txt`), with no link dropped while connecting. Just before, the ESP-IDF sample and the Arduino sample were flashed in turn 50 times, 100 flashes, none failed
  (run `20261228T225721-9356afd2`). At the earlier 2 in 22, that many good Arduino flashes would be under a 1 % chance, so the reconnecting probably cured the failed flashes. Which contact
  it was is not known.
- The 100 connects of ticket 18 ran on the first version of the fix. The final one differs in its error paths and messages, and in forgetting an earlier lost link when it connects; it
  has the driver tests, the 25 Pi tests and the full runs of the fourth and fifth counts, but not the 100 connects again.
