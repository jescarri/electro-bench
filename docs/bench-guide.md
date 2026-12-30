# Bench guide

For the person who looks after the bench: install the jig, give out tokens, describe the boards, and get the jig back when an agent
holds it. Agents read [the skill](../skills/jig/SKILL.md) instead.

## Install and update

From this repo, with SSH to the Pi and passwordless `sudo` there:

    make deploy                  # PI=user@host to use another Pi; default jescarri@192.168.2.97

The same step installs, updates and repairs; it is safe to repeat. It prints one `changed:` line for each thing it changed, and a first
token when the Pi has none. Details, the SSH safety net and how to undo each part: [pi-install.md](pi-install.md) and
[installed-software.md](installed-software.md).

Check from your machine: `jig health` lists each part (storage, board, wifi, mqtt, ble, gpio) and why one is not usable.

## Tokens

Every request needs a token, and every token has the same rights. Manage them on the Pi:

    sudo /opt/jig/jigd token create <name>     # prints the token once; give it to one agent or person
    sudo /opt/jig/jigd token list              # names only: the Pi keeps tokens hashed
    sudo /opt/jig/jigd token revoke <name>     # takes effect at once

Name a token after who uses it: the name is in every run's record and in refusals (`<name> holds the jig until ...`). On a client machine:
`echo <token> | jig login http://192.168.2.97:8080`.

## The bench config

`/etc/jig/bench.yaml` on the Pi lists the boards the jig knows: the example with every field is
[deploy/bench.example.yaml](../deploy/bench.example.yaml). It is edited on the Pi only, because it describes wiring, and a wrong
direction can damage a board. After a change:

    sudo systemctl restart jigd
    jig health

- `id`: the name agents see. `chip`: as esptool names it (`esp32`, `esp8266`, `esp32s3`, ...); the jig refuses bundles for another
  chip and Bluetooth on a chip without it.
- `usb`: vendor, product and serial number as `lsusb -v` shows them. Many CP2102 adapters share the serial number `0001`: then add
  `path`, the USB port, as `jig health` shows it.
- `baud`: speed of the serial log after a reset (an ESP8266's boot ROM: 74880). `flash_baud`: default 460800.
- `gpio`: named lines wired to the board, see below.

Swapping one known board for another needs no edit: the jig finds whichever is plugged in. Two known boards plugged in at once is a jig
error that names both.

**Two boards with the same USB identity look the same to the jig**, such as two with serial number `0001`. Give each a `path`, and always
plug it into that USB port. Without paths only one of them can be in the file, and the jig takes the other for it: `jig board status`
names the wrong board, and the wrong GPIO lines are driven. So before you plug in the other one, edit the file and restart `jigd`.

## A board that resets when the port opens

Linux raises DTR and RTS for about 1 ms each time a serial port opens, and the jig releases both at once. Some ESP32 boards reset or
hang on that, so that every restart of `jigd` disturbs them. Check a new board, with the test firmware on it:

    deploy/check-pi.sh <user@pi> -test.run "'TestOpeningThePort|TestRestartingTheService|TestOutputWhile|TestEveryReset'"

If one of the first three fails, solder a 1 µF capacitor between EN and GND: it cured the second D1 Mini ESP32. Espressif allows up to
10 µF, but the jig holds IO0 low for only 50 ms after a reset, and a larger capacitor can make EN rise later than that: the board then no
longer enters its bootloader. `TestEveryReset` shows that. Run all four again afterwards.

## Wire the GPIO lines

The jig presses the board's button, simulates a sensor and reads an output through three wires and a ground. With the Pi and the board
off:

| Name | Pi header pin | ESP32 pin | Setup |
| --- | --- | --- | --- |
| ground | 9 | GND | |
| `button` | 11 (GPIO17) | IO25 | open-drain, active low, idle released |
| `sensor` | 13 (GPIO27) | IO26 | push-pull, idle low |
| `status` | 15 (GPIO22) | IO27 | input with pull-down, driven by the board |

Put a resistor of 330 Ω to 2 kΩ in series with each of the three signals. Connect no 3.3 V or 5 V pin. Then check the wires before
the jig drives one. This test uses only weak pull resistors, and names what it finds:

    make deploy && deploy/check-pi.sh <user@pi> -test.run TestTheWiring

When it passes, add the `gpio` lines to `/etc/jig/bench.yaml` (they are in the example), restart `jigd`, and look at `jig gpio status`.
A pin used twice or an unknown setting keeps `jigd` from starting: `journalctl -u jigd` has the reason.

The lines belong to the board they are listed under. When the board is unplugged or swapped, the jig releases
its pins within a second; a board that is plugged in again starts with idle lines.

## Free the jig

A client holds the jig until it releases it, or until 10 minutes pass without an operation from it. Nobody can take it over, not even
with another token. To free it now:

    sudo systemctl restart jigd

The run ends as `service_stopped`, the jig goes to its safe state (WiFi, broker and Bluetooth off, GPIO lines idle), and the board is **not** reset: it
keeps running. The run's record is kept: `jig run list`, then `jig run record <run>`.

## What an agent did

Every run is saved with its timeline, the serial log and the bundles it flashed: `jig run list`, `jig run record <run> -o run.tar.gz`.
Old runs and bundles are deleted, oldest first, above 5 GB. Tokens are never in a record or in the service's log
(`journalctl -u jigd`). Passwords and other secrets that an agent gave the jig are hidden in the log and on the timeline, with some limits, such as
very short ones and those a board prints again in a later run: see "Secrets" in [reference.md](reference.md). The serial log in a record is what the
board printed, unchanged: look through it before you share a record.

## Hardware tests

`make check-pi` runs the tests on the real Pi and board; `make check-browser` drives the board's pages with headless Chromium through
the web proxy. They reset and flash the board: one person or agent at a time.

`make fullrun` (`BOARD=<id>`, default `d1-mini-esp32`; `jig board status` names the connected one, and the same goes for the commands
below) runs every action through the CLI alone: upload, flash, reset and boot
log, the GPIO lines when the bench config has them, the access point with and without internet, MQTT with a broker restart, the jig on the board's WiFi with HTTP and the web proxy,
Bluetooth LE in both roles, and an ESP-IDF and an Arduino sample. It stops at the first failure and says whether the jig or the board
failed (exit 2 or 3; any other code means the script or this machine failed, or the saved record does not show every action: see
`check.json`). It retries nothing. `make fullruns` (`COUNT=10`) repeats it and stops at the first run that fails or leaves a part out;
`test/fullrun/out/repeat-<time>.txt` lists the runs. `make soak` streams numbered lines at 921,600 baud, at a quarter of what the line
carries, for 10 minutes with WiFi and MQTT active and then 10 minutes with Bluetooth LE active (the two cannot run at once, R35), and
counts every lost or damaged line. When the board is wired, GPIO is active in both: the jig presses and plays the lines, the board
switches its output, and every change must be seen on the other side. Both scripts pause between steps and between phases, so that the Pi and the board are not driven
flat out: `PAUSE=<seconds>` changes that. Both keep the run's record and a `summary.txt` in `test/fullrun/out/<run>/`.

The jig's Bluetooth adapter shares the Pi 4's radio with the WiFi, so the jig refuses Bluetooth LE while WiFi is on and the other way
round. With a USB Bluetooth adapter that has its own radio, start `jigd` with `--ble-adapter hci1 --ble-own-radio` and both may run at
once.
