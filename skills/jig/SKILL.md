---
name: jig
description: Flash ESP32 and ESP8266 firmware onto a real board through the electro-bench jig and read what it does, over the network with the jig CLI. Use when a task needs firmware to run on hardware - flash a build, read the boot log, reset the board, send serial commands, press a button, simulate a sensor, read a pin - or when the board's WiFi, MQTT or Bluetooth LE must be tested from the other side.
---

# The jig

The jig is a service on a Raspberry Pi with one board wired to it. It does over the network what a person at the bench would do: flash,
reset, read and write the serial line, press its buttons and read its pins, give it a WiFi network or an MQTT broker, be a Bluetooth LE
device for it. You drive it
with the `jig` command on your own machine. Every answer is JSON.

The jig reports what it did and what it observed. **You judge the firmware**: the jig never says whether a test passed.

## Set up

1. Get the CLI. In the electro-bench repo: `make build` gives `bin/jig` (Linux and macOS: `go build -o jig ./cmd/jig` anywhere Go runs).
2. Log in with the address and the token you were given. The token is read from standard input, so it stays out of your shell history:

       echo "$TOKEN" | jig login http://192.168.2.97:8080

   Or set `JIG_URL` and `JIG_TOKEN` instead; they win over a saved login, and a saved token is never sent to another `JIG_URL`.
   A wrong token gets exit code 4 and nothing else.
3. Check: `jig health` lists each part of the jig and whether it is usable. `jig board status` names the connected board and its chip.

`jig help` lists the commands; each operation has `--help`. The full reference is `jig reference` (also in `docs/reference.md`).

## Take the jig, and give it back

One client holds the jig at a time. Anything that changes something needs the hold:

    jig hold take --label "flash the blink project"     # starts a run; the CLI keeps its ID
    ...
    jig hold release                                    # ends the run and saves its record

- Taking and releasing both put the jig in its **safe state**: WiFi, broker and Bluetooth off, GPIO lines idle. The board keeps running its firmware.
- The hold expires after 10 minutes without an operation from you. Any operation renews it.
- `jig hold status` says who holds it and until when. A refusal (exit 4, code `held`) names the holder: wait for release or expiry. While a run ends, it says `ending`: try again in a moment.
  Nobody can take the jig from its holder; only the person at the bench can, by restarting the service.
- Two agents on one machine each need their own `JIG_STATE=/some/file`, or they share one run ID.

## Flash a build and read its boot log

1. **Build** on your machine, as the project expects. The jig needs the build tool's own description of its output, not just the
   `.bin`: see [the upload guide](../../docs/upload-guide.md) for PlatformIO, ESP-IDF and Arduino.
2. **Check the chip.** `jig board status` gives `chip` (`esp32`, `esp8266`, ...). A build for another chip is refused before anything
   is written (`chip_mismatch`, exit 4).
3. **Upload**, with the jig taken (`jig hold take`; `no_hold` otherwise): `jig bundle upload <project folder> [--env <platformio env>]`. It prints `bundle`, the ID: the same build gives the same ID.
4. **Flash**: `jig board flash --bundle <id> --wait`. It runs as a job: with `--wait` the CLI waits for its end and prints the job with
   its `result`, or its `error`. The result has `position`: the serial log of the boot after the flash starts there. Without `--wait`
   it prints the job at its start (`state: running`); wait for it with `jig job wait --job <job>`. Add `--erase` to erase the whole
   flash first.
5. **Read the boot log**: `jig serial read` reads from the last reset or flash. Better, wait for what you expect:

       jig serial wait --pattern 'app_main|setup done' --timeout-ms 10000

   `matched: false` means the time ran out before the text appeared: that is the firmware's behaviour, not a jig error.
6. Look at the log yourself. The boot ROM's first line is there (`rst:0x1 (POWERON_RESET)` on an ESP32, `ets Jan  8 2013` on an ESP8266),
   then the bootloader and the app.

Other board operations: `jig board reset [--mode bootloader]`, `jig serial write --text "help" --newline` (it returns `position`: wait from
there for the answer), `jig serial follow`, `jig serial baud`.

**ESP8266**: its boot ROM prints at 74880 baud, and the jig reads the log at the speed in the bench config. Text at another speed reads as
garbage until the firmware switches; that is not a fault.

## Jig error or firmware failure?

The answer says which, so you never have to guess:

| You see | It means | What to do |
| --- | --- | --- |
| `"ok": false`, exit 1 | the jig could not act: `board_not_connected`, `flash_failed`, `ble_bluez_stopped`, ... | read `reason`; retry if `retryable`, else tell the person at the bench. Do not blame the firmware |
| exit 3 | the jig is unreachable | check the address and the network |
| exit 4 | refused: no valid token, you have not taken the jig (`no_hold`), someone else holds the jig (`held`), the board is busy flashing, or a mode or chip conflict | read `reason` |
| exit 2 | your input was wrong | fix the command |
| `"ok": true` | the jig did it, and `observed` is what happened | judge it |

Firmware failures are observations, with `ok: true`: a `serial.wait` that did not match, a log with `Guru Meditation Error`,
`rst:0xc (SW_CPU_RESET)` again and again (a boot loop), `abort()`, a board that never joins the WiFi, a BLE `notify` with `sent: false`
because the board never subscribed. Decode crash addresses on your machine with the ELF file of your build; the jig does not.

## The rest of the bench

Each feature has its operations in `jig reference`. In short:

- **WiFi** (`jig wifi ...`): be an access point for the board (`ap-start`, with internet on or off: `internet`), or join the board's own
  network (`join`) and send it HTTP requests (`http`). A browser on your machine reaches the board's pages through the jig's web proxy on
  port 8081, with the token as the proxy password. Devices on the test WiFi reach nothing but DHCP, DNS and the broker.
- **MQTT** (`jig mqtt ...`): a broker on the access point, with separate credentials for the board and for you. `publish`, `subscribe`,
  and `stop`/`start` to test reconnection.
  When the Pi gets another Ethernet address, the jig restarts the broker: every client has to connect again and retained messages are gone. The
  timeline has `restarted` with the reason, so do not look for a fault in the firmware. After `jig_client_back`, messages from the gap may be missing there,
  and retained ones appear a second time, marked `retained`: the board did not send them again.
- **Bluetooth LE** (`jig ble ...`): be a device for the board from a JSON profile (`device-start --profile @profile.json`), or connect to
  the board as a client (`scan`, `connect`, `read`, `write`, `subscribe`, `wait`). `connect` tries
  again by itself when a link drops, until its time limit; `attempts` says how many it took, also in an error, whose
  `phase` says how far the last one got: `scanning`, `connecting` or `reading the services`. Not on an ESP8266: it has no Bluetooth.
- **GPIO** (`jig gpio ...`): press a button, simulate a digital sensor, read an output. `jig gpio status` lists the lines wired to this
  board by name; no other pin can be used, and an `input` is only read. States are `active` and `inactive`: which level that is stands in
  the status, so a button that is active low is still pressed with `active`.

      jig gpio press --line button --ms 50                # actual_ms is the measured time
      jig gpio set --line sensor --state active           # until you change it or the run ends
      jig gpio sequence --steps '[{"line":"sensor","state":"active","ms":100},{"line":"sensor","state":"inactive","ms":0}]'
      jig gpio wait --line status --edge active --from <next>

  `set`, `press`, `sequence` and `read` return `next`: wait from there, and an edge that came before your wait is not missed. For a cause
  that is not a GPIO operation, such as a serial command, take `next` from `jig gpio read` first. `seen: false` is the firmware's
  behaviour, not a jig error. The errors `edges_lost` and `board_changed` mean that
  the jig could not watch the whole time: they say nothing about the firmware. Times under 20 ms are not reliable. A press stops, and its line goes idle, when you end the command.
- **WiFi or Bluetooth LE, one at a time.** The Pi's WiFi and Bluetooth share one radio, so while the jig's WiFi is on (either mode, or a
  scan) every Bluetooth LE start is refused with `radio_in_use`, and the other way round. The refusal names what holds the radio
  (`details.holder`, `details.use`) and the operation that frees it (`details.free`, such as `wifi.off`, `ble.device-stop` or
  `ble.disconnect`). Finish one, free the radio, then start the other. Test the board's WiFi and its Bluetooth in separate steps; firmware
  that needs both at once cannot be tested on this jig yet.

## Passwords and other secrets

Fields marked `secret` in the reference are replaced by `[secret]` on the timeline and in the service log, also where the board prints them
later in the run. Flags are visible to other users of your machine in the process list, so give a secret as JSON on standard input, with
`--input -`; other flags can stay. In a script, let a shell builtin such as `printf` or a here-document write it:

    printf '{"ssid":"bench","password":"%s"}' "$WIFI_PASSWORD" | jig wifi ap-start --input -
    printf '{"secret":"%s"}' "$WIFI_PASSWORD" | jig serial write --newline --input -
    printf '{"secret_headers":{"X-Api-Key":"%s"}}' "$KEY" | jig wifi http --url http://192.168.4.1/api --input -

(`printf` needs a value without `"` and `\`; otherwise build the JSON with `jq -n --arg`, from the environment and not from an argument.)

Not hidden: secrets of fewer than 4 bytes (the answer has a `warnings` entry), secrets from an earlier run that the board prints again, secrets
as hex or base64, from the board or from you, secrets in the address or body of `wifi http`, and everything in the raw serial log of the record.

## What happened, afterwards

Every operation and observation of your run is on its timeline: `jig run timeline`, or live with `jig run follow`. After `hold release`,
`jig run record <run> -o run.tar.gz` downloads the timeline, the serial log and the bundle IDs: the person at the bench can check what you
did from it.
