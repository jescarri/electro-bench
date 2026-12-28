<p align="center">
  <img src="logo.jpeg" alt="electro-bench: ESP32 hardware harness" width="420">
</p>

# electro-bench

electro-bench lets an AI agent work with a real ESP32 board, with nobody at the bench. A Raspberry Pi sits next to the board and does what a
person would do: flash it, reset it, read its serial log, press its buttons, and give it a WiFi network or an MQTT broker. The agent asks
for all of that over the network.

The service on the Pi is called the **jig**. It does what it is asked and reports what it saw. It never says if a test passed, that is
for the agent to decide.

```mermaid
flowchart LR
    agent["Your machine<br>agent or person<br>jig CLI"] -- "HTTP + token<br>(Ethernet)" --> pi["Raspberry Pi 4<br>jigd"]
    pi -- "USB serial<br>flash, reset, log" --> board["ESP32 or<br>ESP8266 board"]
    pi -- "GPIO<br>buttons, sensors" --> board
    pi -. "WiFi, MQTT,<br>Bluetooth LE" .-> board
```

## What it can do

- **Flash** builds from PlatformIO, ESP-IDF and Arduino. It refuses a build for the wrong chip before it writes anything.
- **Reset** the board into its firmware or its bootloader, and catch the boot log from the first line.
- **Serial**: read, write, follow, or wait for a pattern.
- **WiFi**: be the access point for the board, with or without internet, or join the board's own network and send it HTTP requests.
- **MQTT**: run a broker that both the board and the agent can reach.
- **Bluetooth LE**: be a device for the board, or connect to the board as a client.
- **GPIO**: press a button, play a sensor, read an output.
- **Record** every run: a timeline, the serial log, and which builds were flashed.

Every command prints JSON. One client holds the jig at a time, so two agents cannot get in each other's way.

## What you need

- A Raspberry Pi 4 on Ethernet, with 64-bit Raspberry Pi OS (tested on the Debian 13 version). The jig uses the Pi's WiFi for tests, so
  it cannot be the Pi's own connection.
- SSH access to the Pi, and `sudo` there without a password.
- Go on your machine, the version in [go.mod](go.mod) or newer.
- An ESP32 or ESP8266 board on one of the Pi's USB ports. The jig resets it through the serial adapter's RTS and DTR lines. Most dev
  boards have that circuit. For one that does not, there is an [add-on you can build](hardware/auto-reset/README.md).

## Install

1. **Put the jig on the Pi.** The same command updates it later, and it is safe to repeat:

   ```sh
   make deploy PI=user@your-pi
   ```

   The first time it prints a token. Keep it, the Pi only stores a hash.

2. **Log in from your machine.** `make deploy` also built the CLI, `bin/jig`. Put it in your `PATH`, then:

   ```sh
   echo "$TOKEN" | jig login http://your-pi:8080
   jig health
   ```

3. **Tell the jig about your board.** Add it to `/etc/jig/bench.yaml` on the Pi, with the USB IDs that `lsusb` shows:

   ```yaml
   boards:
     - id: my-board
       chip: esp32
       usb: {vendor: "10c4", product: "ea60"}
   ```

   Then restart the service on the Pi with `sudo systemctl restart jigd`, and check from your machine with `jig board status`.

The [bench guide](docs/bench-guide.md) covers tokens, the GPIO wiring and boards that share a USB ID. What the install changes on the Pi,
and how to undo it, is in [installed-software.md](docs/installed-software.md).

## Use it

Flash a PlatformIO project and wait for its boot log:

```sh
# Build it, and have PlatformIO describe the build
pio run -e esp32dev
pio run -e esp32dev -t idedata

# Take the jig, upload the build and flash it
jig hold take --label "try the blink project"
jig bundle upload . --env esp32dev           # prints the bundle's ID
jig board flash --bundle <id> --wait

# See what the board does
jig serial wait --pattern 'setup done' --timeout-ms 10000
jig serial read

# Give the jig back
jig hold release
```

For ESP-IDF and Arduino projects, see the [upload guide](docs/upload-guide.md).

Some other things to try while you hold the jig:

```sh
jig board reset --mode bootloader
jig serial write --text "help" --newline
jig gpio press --line button --ms 50         # needs the GPIO wires
jig wifi ap-start --ssid test-net            # an open network without internet
jig wifi off
```

`jig help` lists the commands, and each one has `--help`. The full list with inputs and outputs is in the [reference](docs/reference.md).
Every operation is also a plain HTTP call: `POST /v1/ops/<name>`.

### If something fails

The answer tells you who failed, the jig or your firmware:

| Exit code | Meaning |
| --- | --- |
| 0 | The jig did it. Look at `observed` to see what the board did |
| 1 | The jig could not do it, `reason` says why |
| 2 | Something in your command is wrong |
| 3 | The jig is not reachable |
| 4 | Refused: bad token, somebody else holds the jig, or the wrong chip |

### Good to know

- WiFi and Bluetooth LE share one radio on the Pi, so only one of them can be on at a time.
- A hold ends by itself after 10 minutes without any operation.
- Anyone with a token can do everything, so give each agent or person their own.

## Give it to an agent

Point the agent at [skills/jig/SKILL.md](skills/jig/SKILL.md), and give it the jig's address and a token. The skill explains how to take the jig, flash, read
the log, and tell a jig error from a firmware bug.

## Boards tested

| Board | Tested |
| --- | --- |
| D1 Mini ESP32 | Everything, 10 full runs in a row |
| D1 Mini ESP8266 | Flash, reset and serial, on an early version and not again since. The chip has no Bluetooth |
| Custom ESP32-WROOM-32E board, with the [auto-reset add-on](hardware/auto-reset/README.md) | Flash, reset and serial. Not WiFi, MQTT, Bluetooth or GPIO yet |

## Work on it

```sh
make check      # scripts, linters and tests, no hardware needed
make build      # the CLI for this machine and the service for the Pi, in bin/
make check-pi   # tests on the real Pi and board, it flashes the board
make fullrun    # every action through the CLI, it flashes the board
```

`make check` needs `golangci-lint`, `shellcheck`, `mosquitto` and `dbus-daemon`. On Ubuntu, `mosquitto` also needs an AppArmor rule, see
[installed-software.md](docs/installed-software.md).

| Folder | What is in it |
| --- | --- |
| `cmd/` | `jig`, the CLI, and `jigd`, the service |
| `internal/core` | Operations, the hold, runs and their timeline |
| `internal/drivers` | One driver for each instrument: board, WiFi, MQTT, Bluetooth LE, GPIO |
| `firmware/testfw` | The firmware the hardware tests use |
| `hardware/auto-reset` | The auto-reset add-on: schematic, parts list and simulation |
| `docs/`, `skills/` | Guides for people, and the skill for agents |
| `sdlc/` | How changes are planned and accepted |

To add an instrument, start from the example driver in `internal/drivers/sample`. The HTTP route, the CLI command and the reference come from the
operation, so there is nothing else to write for them.

Before you change something, read [AGENTS.md](AGENTS.md) for the conventions, [GLOSSARY.md](GLOSSARY.md) for the terms and
[sdlc/PROCESS.md](sdlc/PROCESS.md) for the process.
