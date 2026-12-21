# Installed software

Everything this project installed on the development machine and the Pi, and how to remove it.

## Development machine

| Name | Version | Source | Why | What it changed | Remove |
| --- | --- | --- | --- | --- | --- |
| Python (uv-managed) | 3.12 | `uv python install 3.12` | ESP-IDF and PlatformIO run on it | `~/.local/share/uv/python/`, `~/.local/bin/python3.12` | `uv python uninstall 3.12` |
| PlatformIO Core | 6.2.0 | PyPI, `uv tool install` | Builds the test firmware; saved build output (ticket 04) | `~/.local/bin/{pio,platformio,piodebuggdb}`, `~/.platformio/` (platforms espressif32 and espressif8266 with their toolchains) | `uv tool uninstall platformio`, delete `~/.platformio` |
| ESP-IDF | 5.5.7 | github.com/espressif/esp-idf, tag `v5.5.7` | Saved build output (ticket 04) | `~/esp/esp-idf/`, `~/.espressif/` (compilers, cmake, ninja, Python environment) | delete both folders |
| arduino-cli | 1.6.1 | GitHub release, checksum verified | Saved build output (ticket 04) | `~/.local/bin/arduino-cli`, `~/.arduino15/` | delete both |
| Arduino core for ESP32 | 4.0.0 | espressif.github.io board index | As above | `~/.arduino15/packages/esp32/` (9 GB) | `arduino-cli core uninstall esp32:esp32` |

No system package was installed and no system file was changed. `jig login` saves the jig's address and token in `~/.config/jig/config.json`.

## Raspberry Pi (`electrobench`)

| Name | Version | Source | Why | What it changed | Remove |
| --- | --- | --- | --- | --- | --- |
| jigd | this repo | `make deploy` | The jig's service | `/opt/jig/`, `/etc/jig/bench.yaml`, `/var/lib/jig/`, `/run/systemd/system/jigd.service` (gone after a reboot) | `systemctl stop jigd`, delete the unit and the three folders |
| esptool | 5.7.0, arm64 | GitHub release, SHA-256 pinned in `deploy/fetch-esptool.sh` | Flashes the board (ticket 05) | `/opt/jig/esptool-5.7.0/`, link `/opt/jig/esptool` | delete them |

`/home/jescarri/esp8266-flash-backup/` holds the first 4 MB of the ESP8266's flash as it was before this project wrote to it (its old firmware
uses no more; reading above 4 MB fails). It may contain WiFi credentials, so only its owner can read it. To restore it:
`esptool --port /dev/ttyUSB0 write-flash 0 c8c9a33b1970-first-4MB.bin`.

`/home/jescarri/esp32-flash-backup/94b97efa5aa8-4MB.bin` is the same for the ESP32: its whole flash, read and verified before this project wrote to it.
The same warning about credentials applies. To restore it: `esptool --port /dev/ttyUSB0 write-flash 0 94b97efa5aa8-4MB.bin`.

`/etc/jig/bench.yaml.before-esp32` on the Pi is the bench config from before the ESP32 was added. It can be deleted.
