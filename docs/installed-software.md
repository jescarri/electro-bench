# Installed software

Everything this project installed on the development machine, on Jesus's workstation and on the Pi, and how to remove it.
Compared with what is on the development machine and the Pi on 2026-12-23 (`0001-esp32-jig`, ticket 16).

## Development machine

| Name | Version | Source | Why | What it changed | Remove |
| --- | --- | --- | --- | --- | --- |
| Python (uv-managed) | 3.12 | `uv python install 3.12` | ESP-IDF and PlatformIO run on it | `~/.local/share/uv/python/`, `~/.local/bin/python3.12` | `uv python uninstall 3.12` |
| PlatformIO Core | 6.2.0 | PyPI, `uv tool install` | Builds the test firmware; saved build output (ticket 04) | `~/.local/bin/{pio,platformio,piodebuggdb}`, `~/.platformio/` (platforms espressif32 9.0.0 and espressif8266 4.2.1 with their toolchains; 7 GB) | `uv tool uninstall platformio`, delete `~/.platformio` |
| ESP-IDF | 5.5.7 | github.com/espressif/esp-idf, tag `v5.5.7` | Saved build output (ticket 04) | `~/esp/esp-idf/`, `~/.espressif/` (compilers, cmake, ninja, Python environment) | delete both folders |
| arduino-cli | 1.6.1 | GitHub release, checksum verified | Saved build output (ticket 04) | `~/.local/bin/arduino-cli`, `~/.arduino15/`, `~/.cache/arduino/` | delete them |
| Arduino core for ESP32 | 4.0.0 | espressif.github.io board index | As above | `~/.arduino15/packages/esp32/` (7 GB) | `arduino-cli core uninstall esp32:esp32` |
| mosquitto | 2.0.22-5build1 | Ubuntu, `apt-get install --no-install-recommends`, with `policy-rc.d` so that its service never started | The MQTT driver's tests run the real broker (ticket 10) | the package, with libmosquitto1, libwebsockets19t64, libcjson1 and libdlt3 as dependencies; user `mosquitto`; `mosquitto.service` disabled and masked | `sudo systemctl unmask mosquitto`, `sudo apt-get purge mosquitto`, `sudo apt-get autoremove` |
| Playwright | 1.66.1 | npm, pinned in `test/browser/package.json` | Headless Chromium through the web proxy (ticket 09, `make check-browser`) | `test/browser/node_modules/` | delete it |
| Test firmware libraries | `links2004/WebSockets` 2.6.1, `knolleary/PubSubClient` 2.8 | PlatformIO, pinned in `firmware/testfw/platformio.ini` | WebSocket page (ticket 09) and MQTT client (ticket 10) of the test firmware | `firmware/testfw/.pio/libdeps/` | delete it |
| Chrome Headless Shell | 161.0.8219.4 (Playwright build 1260) | `npx playwright install chromium` | As above | `~/.cache/ms-playwright/` (also Playwright's full Chromium and ffmpeg, which it downloads with it) | delete it |
| Libraries for Chromium | libatk1.0-0t64 2.60.4, libatk-bridge2.0-0t64 2.60.4, libatspi2.0-0t64 2.60.4, libxdamage1 1.1.7, libasound2t64 1.2.15.3 | Ubuntu, `apt-get install --no-install-recommends` | Chrome Headless Shell needs them | the packages, with at-spi2-common, libasound2-data and libxres1 as dependencies | `sudo apt-get remove` them, `sudo apt-get autoremove` |

Ubuntu's AppArmor profile for mosquitto lets it read configuration only under `/etc/mosquitto`, so for the MQTT driver's tests, which keep their files in `/tmp/jig-mqtt-*`,
this rule was added on 2026-12-21 (without it the tests fail with a message that names it):
`echo 'owner /tmp/jig-mqtt-*/** r,' | sudo tee /etc/apparmor.d/local/mosquitto && sudo apparmor_parser -r /etc/apparmor.d/mosquitto`. To undo it, delete the
file and run the second command again. The Pi has AppArmor off.

The Bluetooth LE driver's tests run a private `dbus-daemon` with a fake BlueZ (ticket 11). Ubuntu has it already (package `dbus-daemon`,
1.16.2), so nothing was installed for them.

Go, golangci-lint, uv, shellcheck, npm and `gh` are used too, but were there before or were installed by Jesus.

Apart from those packages and `/etc/apparmor.d/local/mosquitto`, no system package was installed and no system file was changed. `jig login` saves the jig's address and token in
`~/.config/jig/config.json`.

## Jesus's workstation

Used for the hardware of `0002-auto-reset-adapter`. This table is from that work, not checked in ticket 16.

| Name | Version | Source | Why | What it changed | Remove |
| --- | --- | --- | --- | --- | --- |
| mosquitto, unpacked | 2.0.18-1build3 | Ubuntu's packages, by `make local-mosquitto` | `make check` where mosquitto is not installed | `bin/mosquitto/` in this repo, not in git; no service, no AppArmor rule | `rm -r bin/mosquitto` |
| KiCad | 10.0.9~ubuntu24.04.1 | PPA `kicad/kicad-10.0-releases`; it was already on this machine | The add-on's schematic and `hardware/auto-reset/check.sh` (`0002-auto-reset-adapter`, ticket 03) | the package, its libraries, the PPA | `sudo apt-get remove kicad` |
| benchctl | commit `5eda01c`, with local changes | <https://github.com/jescarri/benchctl>, built with `make`; run from its own folder, not installed | Drives the generator and the scope for `hardware/auto-reset/bench/` (`0002-auto-reset-adapter`, ticket 04) | `~/.config/benchctl/bench.json`, the list of instruments | delete that file and the repo's folder |
| ngspice | 42+ds-3build1 | Ubuntu, `apt install ngspice` | Simulates the auto-reset add-on, `hardware/auto-reset/sim/run.sh` (`0002-auto-reset-adapter`, ticket 02) | the package | `sudo apt-get remove ngspice` |

## Raspberry Pi (`electrobench`)

`make deploy` runs `deploy/install.sh`, which makes every change below and nothing else. It is safe to repeat. To undo all of it, do the
Remove column from the bottom row up.

| Name | Version | Source | Why | What it changed | Remove |
| --- | --- | --- | --- | --- | --- |
| hostapd | 2:2.10-24+rpt3+deb13u2 | Debian | The jig runs it as the access point (ticket 07) | the package; `hostapd.service` masked | `apt-get purge hostapd`, `systemctl unmask hostapd` |
| mosquitto | 2.0.21-1 | Debian | The jig runs it as the MQTT broker (ticket 10) | the package, with libmosquitto1, libwebsockets19t64, libcjson1 and libdlt2 as dependencies; user `mosquitto`; `mosquitto.service` masked, so it never ran | `apt-get purge mosquitto`, `apt-get autoremove`, `systemctl unmask mosquitto` |
| wpasupplicant | 2:2.10-24+rpt3+deb13u2 | Raspberry Pi OS; installed only when missing | The jig joins the board's access point with it | nothing on this Pi: it was there already | keep it: the OS uses it |
| nftables | 1.1.3-1 | as wpasupplicant | The access point's internet access and its firewall | as wpasupplicant | keep it |
| iproute2 | 6.15.0-1 | as wpasupplicant | `ip` for `wlan0`'s address, and `ss`, with which the install checks the ports | as wpasupplicant | keep it |
| iw | 6.9-1+b1 | as wpasupplicant | WiFi scans and the WiFi country | as wpasupplicant | keep it |
| rfkill | 2.41.5-0+deb13u1 | as wpasupplicant | Unblocks the radios | as wpasupplicant | keep it |
| dnsmasq-base | 2.91-1+deb13u2 | as wpasupplicant | DHCP and DNS for the access point | as wpasupplicant | keep it: NetworkManager uses it |
| dnsmasq | | | Only blocked: the jig runs `dnsmasq-base` itself | `dnsmasq.service` masked (`/etc/systemd/system/dnsmasq.service` links to `/dev/null`), so a later `dnsmasq` package cannot start its own | `systemctl unmask dnsmasq` |
| Radios | | | WiFi and Bluetooth for the drivers | both unblocked with `rfkill`; NetworkManager's saved WiFi state set to on (`nmcli radio wifi on`), because it blocks WiFi at boot otherwise | `nmcli radio wifi off`, `rfkill block bluetooth` |
| WiFi country | CA | | Channels and power allowed in Canada | `/etc/modprobe.d/jig-wifi-country.conf` (`options cfg80211 ieee80211_regdom=CA`), and `iw reg set CA` until the next boot | delete the file and reboot |
| NetworkManager | | | The jig runs WiFi on `wlan0` itself; `eth0` stays with NetworkManager | `/etc/NetworkManager/conf.d/90-jig.conf` (`unmanaged-devices=interface-name:wlan0`) | delete it, `nmcli general reload conf`, `nmcli device set wlan0 managed yes` |
| Network rollback | | this repo | Undoes the NetworkManager change if SSH stops working during the install | `/opt/jig/net-rollback.sh`; `/var/lib/jig-install/` (empty except while an install runs); while an install runs, the transient unit `jig-net-rollback.timer` | delete them |
| jigd | this repo | `make deploy` | The jig's service, started on boot, restarted after a crash | `/opt/jig/jigd`, `/etc/systemd/system/jigd.service` (enabled), `/etc/jig/bench.yaml` (only when missing), `/var/lib/jig/` (tokens, bundles, jobs, runs) | `systemctl disable --now jigd`, delete the unit and the three folders |
| esptool | 5.7.0, arm64 | GitHub release, SHA-256 pinned in `deploy/fetch-esptool.sh` | Flashes the board (ticket 05) | `/opt/jig/esptool-5.7.0/`, link `/opt/jig/esptool`, `/opt/jig/fetch-esptool.sh` | delete them |

Before ticket 06, `make deploy` put the unit in `/run/systemd/system/`; the install removes it.

`/home/jescarri/esp8266-flash-backup/` holds the first 4 MB of the ESP8266's flash as it was before this project wrote to it (its old firmware
uses no more; reading above 4 MB fails). It may contain WiFi credentials, so only its owner can read it. To restore it:
`esptool --port /dev/ttyUSB0 write-flash 0 c8c9a33b1970-first-4MB.bin`.

`/home/jescarri/esp32-flash-backup/94b97efa5aa8-4MB.bin` is the same for the ESP32: its whole flash, read and verified before this project wrote to it.
The same warning about credentials applies. To restore it: `esptool --port /dev/ttyUSB0 write-flash 0 94b97efa5aa8-4MB.bin`.

`/home/jescarri/esp32-flash-backup/246f287a159c-4MB.bin` is the same for the second ESP32 (`d1-mini-esp32-2`), with the same warning.

`/etc/jig/bench.yaml.before-esp32` on the Pi is the bench config from before the ESP32 was added. It can be deleted.
`/etc/jig/bench.yaml.before-gpio` is the one from before the second ESP32 and the GPIO lines. It can be deleted too.
`/etc/jig/bench.yaml.before-compute-board` is the one from before the compute board. Keep it: the rollback in
`sdlc/work/0002-auto-reset-adapter/release.md` uses it.
`/etc/jig/bench.yaml.before-compute-board-gpio` is the one from before the compute board's GPIO lines. It can be deleted.
