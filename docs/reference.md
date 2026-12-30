# Operation reference

Generated from the jig's operations: do not edit. `make reference` writes it again, and `make check` fails when it is out of date.
The jig serves the same text to token holders: `jig reference`, or `GET /v1/reference`.

Every operation is `POST /v1/ops/<name>` with a JSON body, and a CLI command: `board.reset` is `jig board reset`, with a flag for each
input field (`_` becomes `-`), or the whole input as `--input '<json>'`. A flag for an object or a list takes JSON, or `@file`.

Every answer is an observation or a jig error, never both:

    {"ok": true,  "observed": {...}, "at": "<time>", "run": "<id>"}
    {"ok": false, "error": {"code": "...", "reason": "...", "retryable": false}}

Either may also have `warnings`, a list of texts about the request, such as a secret that is too short to be hidden everywhere.

A jig error says why the jig could not act. It never describes the firmware: what the board did is always an observation.
HTTP statuses and CLI exit codes:

| Answer | HTTP | Exit |
| --- | --- | --- |
| observation | 200 | 0 |
| jig error | 503 (500 for a bug in the jig) | 1 |
| bad input, unknown thing, upload too large | 400, 404, 413 | 2 |
| jig unreachable | | 3 |
| no valid token; refused: the hold, a mode, the chip | 401, 409 | 4 |

**Needs the hold**: only the client holding the jig may use the operation (`jig hold take`; the CLI sends the run ID for you).
**Job**: the operation returns a job at once; `jig job wait` gives its result. **Stream**: one JSON object per line until it ends.

**Secrets**: the value of a field marked `secret` is replaced by `[secret]` in the service log and on the run's timeline, also where it turns
up later in that run. So are the headers Authorization, Proxy-Authorization, Cookie and Set-Cookie of `wifi.http`, in requests and responses.
Give secrets with `--input -`, as JSON on standard input: other users of your machine can see the flags of a command. These are **not hidden**:

- a secret of fewer than 4 bytes, outside its own field: the answer has a warning;
- a secret of an earlier run that the board prints again, such as a password it has stored: the jig keeps no secrets after a run;
- a secret in another form, such as hex or base64, whether the board prints it or you give it;
- a secret in the address or the body of a `wifi.http` request, unless it was also given as a secret in the run;
- anything in the raw serial log of the run's record, which has what the board printed, unchanged.

Two routes are not operations: `PUT /v1/bundles` uploads a bundle (`jig bundle upload`), and `GET /v1/runs/<id>/record`
downloads a run's record (`jig run record`).

## Contents

- **ble**: [ble.client-status](#bleclient-status), [ble.connect](#bleconnect), [ble.device-notify](#bledevice-notify), [ble.device-script](#bledevice-script), [ble.device-set](#bledevice-set), [ble.device-start](#bledevice-start), [ble.device-status](#bledevice-status), [ble.device-stop](#bledevice-stop), [ble.disconnect](#bledisconnect), [ble.read](#bleread), [ble.scan](#blescan), [ble.services](#bleservices), [ble.subscribe](#blesubscribe), [ble.unsubscribe](#bleunsubscribe), [ble.wait](#blewait), [ble.write](#blewrite)
- **board**: [board.flash](#boardflash), [board.reset](#boardreset), [board.status](#boardstatus)
- **bundle**: [bundle.list](#bundlelist)
- **gpio**: [gpio.press](#gpiopress), [gpio.read](#gpioread), [gpio.sequence](#gpiosequence), [gpio.set](#gpioset), [gpio.status](#gpiostatus), [gpio.wait](#gpiowait)
- **health**: [health](#health)
- **hold**: [hold.release](#holdrelease), [hold.status](#holdstatus), [hold.take](#holdtake)
- **job**: [job.list](#joblist), [job.status](#jobstatus), [job.wait](#jobwait)
- **mqtt**: [mqtt.publish](#mqttpublish), [mqtt.start](#mqttstart), [mqtt.status](#mqttstatus), [mqtt.stop](#mqttstop), [mqtt.subscribe](#mqttsubscribe)
- **run**: [run.follow](#runfollow), [run.list](#runlist), [run.timeline](#runtimeline)
- **serial**: [serial.baud](#serialbaud), [serial.follow](#serialfollow), [serial.read](#serialread), [serial.wait](#serialwait), [serial.write](#serialwrite)
- **wifi**: [wifi.ap-start](#wifiap-start), [wifi.http](#wifihttp), [wifi.internet](#wifiinternet), [wifi.join](#wifijoin), [wifi.off](#wifioff), [wifi.scan](#wifiscan), [wifi.status](#wifistatus)

## ble

### ble.client-status

Report the client role's connection, subscriptions and number of notifications.

`jig ble client-status` · `POST /v1/ops/ble.client-status`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `address` | string |  |  |
| `connected` | boolean |  |  |
| `lost_at` | time |  | when the board disconnected, if it did |
| `notifications` | integer |  | received in this connection |
| `subscribed` | list of string |  |  |

### ble.connect

Connect to the board as a client and list its services. What BlueZ remembers of the board is dropped first, so the services are the ones the firmware has now.

`jig ble connect` · `POST /v1/ops/ble.connect` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `address` | string | required | the board's Bluetooth address, as ble.scan reports it |
| `timeout_ms` | integer |  | to find the board and connect, up to 60000; default 15000. A link that drops meanwhile is tried again |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `address` | string |  |  |
| `attempts` | integer |  | links it took; each that dropped before is on the timeline as link_dropped. An error has it in its details, with the phase that the last attempt was in |
| `services` | list |  |  |
| `services[].characteristics` | list |  |  |
| `services[].characteristics[].flags` | list of string |  | what the board allows, such as read, write, write-without-response, notify, indicate |
| `services[].characteristics[].uuid` | string |  |  |
| `services[].uuid` | string |  |  |

### ble.device-notify

Send a characteristic's value to the board as a notification or indication. Reports sent false when the board has not subscribed.

`jig ble device-notify` · `POST /v1/ops/ble.device-notify` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string | required | UUID of a characteristic with notify or indicate |
| `value` | string |  | value to set and send, as text; default the current value |
| `value_hex` | string |  | value to set and send, as hex bytes, instead of value |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string |  |  |
| `reason` | string |  | One of no_subscriber |
| `sent` | boolean |  | false when the board had not subscribed, so nothing was sent |
| `value_hex` | string |  |  |

### ble.device-script

Send notifications on a timed script, in the background.

`jig ble device-script` · `POST /v1/ops/ble.device-script` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `steps` | list | required | 1 to 1000 steps, run in the background. Each sent notification is on the timeline. A new script replaces a running one |
| `steps[].at_ms` | integer | required | when to send, in milliseconds from the start of the script, not before the step before |
| `steps[].characteristic` | string | required | UUID of a characteristic with notify or indicate |
| `steps[].value` | string |  | value to set and send, as text; default the current value |
| `steps[].value_hex` | string |  | instead of value, as hex bytes |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `ends_in_ms` | integer |  |  |
| `steps` | integer |  |  |

### ble.device-set

Change the value that a characteristic returns when the board reads it.

`jig ble device-set` · `POST /v1/ops/ble.device-set` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string | required | UUID of a characteristic of the profile |
| `value` | string |  | new value, as text |
| `value_hex` | string |  | new value, as hex bytes, instead of value |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string |  |  |
| `value_hex` | string |  |  |

### ble.device-start

Become the Bluetooth LE device that a profile describes, and advertise it. The board may connect, read, write and subscribe; each of those is on the timeline. No pairing is asked for or accepted.

`jig ble device-start` · `POST /v1/ops/ble.device-start` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `profile` | object | required | the device to become. With the CLI, keep it in a JSON file: --profile @profile.json |
| `profile.advertise` | list of string |  | UUIDs of services to name in the advertisement. It holds 31 bytes: 3 for flags, 2 plus the name, and 2 plus 2 for each 16-bit or 16 for each 128-bit UUID. Default none |
| `profile.name` | string | required | the name the jig advertises: 1 to 26 bytes, less what advertise takes |
| `profile.services` | list | required | 1 to 16 services |
| `profile.services[].characteristics` | list | required | 1 to 32 characteristics |
| `profile.services[].characteristics[].flags` | list of string | required | what the board may do: read, write, write-without-response, notify, indicate. Nothing that needs pairing |
| `profile.services[].characteristics[].uuid` | string | required | 16-bit or 128-bit UUID, unique in the profile |
| `profile.services[].characteristics[].value` | string |  | first value, as text |
| `profile.services[].characteristics[].value_hex` | string |  | first value, as hex bytes, instead of value |
| `profile.services[].uuid` | string | required | 16-bit, such as 180d, or 128-bit UUID |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `address` | string |  | the jig's Bluetooth address |
| `advertise` | list of string |  |  |
| `name` | string |  |  |
| `services` | list of string |  |  |

### ble.device-status

Report the device's profile, the current values, subscriptions and connections.

`jig ble device-status` · `POST /v1/ops/ble.device-status`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `advertise` | list of string |  |  |
| `connected` | list of string |  | addresses connected to the jig's adapter, in either role |
| `name` | string |  |  |
| `running` | boolean |  | whether the jig is a device and advertises |
| `script` | boolean |  | whether a script runs |
| `services` | list |  |  |
| `services[].characteristics` | list |  |  |
| `services[].characteristics[].flags` | list of string |  |  |
| `services[].characteristics[].subscribed` | boolean |  |  |
| `services[].characteristics[].uuid` | string |  |  |
| `services[].characteristics[].value_hex` | string |  |  |
| `services[].uuid` | string |  |  |

### ble.device-stop

Stop being a device: stop advertising, remove the services and disconnect the board.

`jig ble device-stop` · `POST /v1/ops/ble.device-stop` · Needs the hold.

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `stopped` | boolean |  | false when it did not run |

### ble.disconnect

Disconnect the client role from the board.

`jig ble disconnect` · `POST /v1/ops/ble.disconnect` · Needs the hold.

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `disconnected` | boolean |  | false when the jig was not connected |

### ble.read

Read a characteristic of the connected board.

`jig ble read` · `POST /v1/ops/ble.read` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string | required | UUID of a characteristic of the connected board |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string |  |  |
| `value_hex` | string |  |  |

### ble.scan

Scan for Bluetooth LE devices: name, address, signal strength and advertised services.

`jig ble scan` · `POST /v1/ops/ble.scan` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `name` | string |  | stop as soon as a device with this name is seen |
| `timeout_ms` | integer |  | how long to scan, up to 60000; default 5000 |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `devices` | list |  | every device seen; empty when the scan ran and saw none |
| `devices[].address` | string |  |  |
| `devices[].name` | string |  |  |
| `devices[].rssi` | integer |  | signal strength in dBm |
| `devices[].services` | list of string |  | the service UUIDs the device advertises |
| `scanned_ms` | integer |  |  |

### ble.services

List the connected board's services and characteristics, with what each allows.

`jig ble services` · `POST /v1/ops/ble.services`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `address` | string |  |  |
| `services` | list |  |  |
| `services[].characteristics` | list |  |  |
| `services[].characteristics[].flags` | list of string |  | what the board allows, such as read, write, write-without-response, notify, indicate |
| `services[].characteristics[].uuid` | string |  |  |
| `services[].uuid` | string |  |  |

### ble.subscribe

Subscribe to a characteristic's notifications or indications. Each one is on the timeline; wait for them with ble.wait.

`jig ble subscribe` · `POST /v1/ops/ble.subscribe` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string | required | UUID of a characteristic of the connected board |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string |  |  |
| `next` | integer |  | seq of the next notification: ble.wait starts here |

### ble.unsubscribe

Stop a subscription.

`jig ble unsubscribe` · `POST /v1/ops/ble.unsubscribe` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string | required | UUID of a characteristic of the connected board |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string |  |  |
| `next` | integer |  | seq of the next notification: ble.wait starts here |

### ble.wait

Wait for a notification from the connected board. A time limit passing is an observation, not a jig error.

`jig ble wait` · `POST /v1/ops/ble.wait`

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string |  | only notifications of this characteristic; default any |
| `from` | integer |  | seq to start at; default where the last ble.subscribe or ble.wait left off |
| `timeout_ms` | integer |  | give up after this time, up to 600000; default 10000 |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `next` | integer |  | seq to wait from for the one after |
| `notification` | object |  |  |
| `notification.at` | time |  |  |
| `notification.characteristic` | string |  |  |
| `notification.seq` | integer |  | number of the notification in this connection, from 0 |
| `notification.value_hex` | string |  |  |
| `received` | boolean |  | false when the time limit passed first |

### ble.write

Write a characteristic of the connected board, with or without response.

`jig ble write` · `POST /v1/ops/ble.write` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `characteristic` | string | required | UUID of a characteristic of the connected board |
| `value` | string |  | as text |
| `value_hex` | string |  | as hex bytes, instead of value |
| `without_response` | boolean |  | write without response; default with |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `bytes` | integer |  |  |
| `characteristic` | string |  |  |
| `without_response` | boolean |  |  |

## board

### board.flash

Write a bundle to the board's flash, verify it, and reset the board. Runs as a job.

`jig board flash` · `POST /v1/ops/board.flash` · Needs the hold. Job.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `board` | string |  | board ID; default the connected board |
| `bundle` | string | required | bundle ID that the upload returned |
| `erase` | boolean |  | erase the whole flash first |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `ended` | time |  |  |
| `error` | object |  | why it failed |
| `error.code` | string |  |  |
| `error.details` | object |  |  |
| `error.reason` | string |  |  |
| `error.retryable` | boolean |  |  |
| `job` | string |  |  |
| `operation` | string |  |  |
| `percent` | number |  | progress of the step |
| `result` | object |  |  |
| `result.board` | string |  |  |
| `result.bundle` | string |  |  |
| `result.bytes` | integer |  |  |
| `result.chip` | string |  | the connected chip |
| `result.erased` | boolean |  | whether the whole flash was erased first |
| `result.flash_size` | string |  | size of the board's flash |
| `result.position` | integer |  | where the log of the boot after the flash starts: read or wait from here |
| `result.seconds` | number |  |  |
| `run` | string |  |  |
| `started` | time |  |  |
| `state` | string |  | One of running, succeeded, failed |
| `step` | string |  | what the job is doing, or did last |

### board.reset

Reset the board into its firmware or its bootloader.

`jig board reset` · `POST /v1/ops/board.reset` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `board` | string |  | board ID; default the connected board |
| `mode` | string |  | what the board starts; default firmware. One of firmware, bootloader |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `board` | string |  |  |
| `mode` | string |  |  |
| `position` | integer |  | where the log of this boot starts: read or wait from here |

### board.status

Report the connected board.

`jig board status` · `POST /v1/ops/board.status`

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `board` | string |  | board ID; default the connected board |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `baud` | integer |  | current speed of the serial log |
| `board` | string |  | ID of the connected board |
| `chip` | string |  |  |
| `known` | list of string |  | every board in the bench config |
| `position` | integer |  | end of the serial log |

## bundle

### bundle.list

List the stored bundles, oldest first. Upload one with jig bundle upload, or PUT /v1/bundles.

`jig bundle list` · `POST /v1/ops/bundle.list`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `bundles` | list |  |  |
| `bundles[].bundle` | string |  | ID derived from the content |
| `bundles[].bytes` | integer |  |  |
| `bundles[].chip` | string |  |  |
| `bundles[].flash` | object |  |  |
| `bundles[].flash.freq` | string |  |  |
| `bundles[].flash.mode` | string |  |  |
| `bundles[].flash.size` | string |  |  |
| `bundles[].images` | list |  |  |
| `bundles[].images[].length` | integer |  |  |
| `bundles[].images[].offset` | integer |  |  |
| `bundles[].images[].sha256` | string |  |  |
| `bundles[].last_used` | time |  |  |

## gpio

### gpio.press

Make an output line active for a time, then inactive, like a finger on a button.

`jig gpio press` · `POST /v1/ops/gpio.press` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `line` | string | required | name of the line in the bench config; gpio.status lists them |
| `ms` | integer | required | how long the line is active, 1 to 600000; from 20 on the actual time is within 10 ms |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `actual_ms` | number |  | measured by the jig |
| `line` | string |  |  |
| `next` | integer |  | seq of the next edge just before the press: gpio.wait from here for the board's answer |
| `requested_ms` | integer |  |  |
| `set_at` | time |  | when the line became active |

### gpio.read

Read a line.

`jig gpio read` · `POST /v1/ops/gpio.read`

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `line` | string | required | name of the line in the bench config; gpio.status lists them |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `active` | string |  | the level that counts as active. One of high, low |
| `direction` | string |  | as the jig sees it: the board drives an input. One of input, output |
| `drive` | string |  | open-drain or push-pull; an open-drain line is pulled low or released, never driven high |
| `idle` | string |  | the state of an output in the jig's safe state |
| `level` | string |  | the level on the wire now. One of high, low |
| `line` | string |  |  |
| `next` | integer |  | seq of the next edge: gpio.wait from here misses nothing after this read, and may return an edge from just before it |
| `pin` | integer |  | the Pi's BCM pin number |
| `pull` | string |  |  |
| `set` | string |  | what the jig last set an output to |
| `state` | string |  | what is on the wire now. One of active, inactive |

### gpio.sequence

Play timed steps on one or more output lines, to simulate a sensor or a pattern of presses.

`jig gpio sequence` · `POST /v1/ops/gpio.sequence` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `steps` | list | required | up to 1000 steps, 600000 ms together. Lines keep their last state at the end |
| `steps[].line` | string | required |  |
| `steps[].ms` | integer | required | time until the next step, or the end; 0 for a step together with the next one |
| `steps[].state` | string | required | One of active, inactive |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `next` | integer |  | seq of the next edge just before the sequence: gpio.wait from here for the board's answer |
| `steps` | list |  |  |
| `steps[].actual_ms` | number |  |  |
| `steps[].line` | string |  |  |
| `steps[].requested_ms` | integer |  |  |
| `steps[].set_at` | time |  |  |
| `steps[].state` | string |  |  |

### gpio.set

Set an output line active or inactive, until it is changed or the run ends.

`jig gpio set` · `POST /v1/ops/gpio.set` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `line` | string | required | name of the line in the bench config; gpio.status lists them |
| `state` | string | required | One of active, inactive |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `line` | string |  |  |
| `next` | integer |  | seq of the next edge just before the line was set: gpio.wait from here for the board's answer |
| `set_at` | time |  |  |
| `state` | string |  |  |

### gpio.status

List the lines wired to the connected board, with their setup and current level.

`jig gpio status` · `POST /v1/ops/gpio.status`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `board` | string |  |  |
| `lines` | list |  |  |
| `lines[].active` | string |  | the level that counts as active. One of high, low |
| `lines[].direction` | string |  | as the jig sees it: the board drives an input. One of input, output |
| `lines[].drive` | string |  | open-drain or push-pull; an open-drain line is pulled low or released, never driven high |
| `lines[].idle` | string |  | the state of an output in the jig's safe state |
| `lines[].level` | string |  | the level on the wire now. One of high, low |
| `lines[].line` | string |  |  |
| `lines[].pin` | integer |  | the Pi's BCM pin number |
| `lines[].pull` | string |  |  |
| `lines[].set` | string |  | what the jig last set an output to |
| `lines[].state` | string |  | what is on the wire now. One of active, inactive |

### gpio.wait

Wait until an input line changes, or a time limit passes.

`jig gpio wait` · `POST /v1/ops/gpio.wait`

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `edge` | string |  | what the line must change to; default any. One of active, inactive, any |
| `from` | integer |  | seq to start at, such as next from another gpio operation; default where your last wait on this line left off, or else the start of the run |
| `line` | string | required | name of an input line in the bench config |
| `timeout_ms` | integer |  | give up after this time, up to 600000; default 10000 |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `edge` | object |  |  |
| `edge.at` | time |  | when the pin changed |
| `edge.line` | string |  |  |
| `edge.seq` | integer |  |  |
| `edge.state` | string |  | what the line changed to. One of active, inactive |
| `next` | integer |  | seq to wait from for the one after |
| `seen` | boolean |  | false when the time limit passed first |
| `state` | string |  | what is on the line now, which may be after later edges. One of active, inactive |

## health

### health

Report whether each part of the jig is usable, and why not.

`jig health` · `POST /v1/ops/health`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `parts` | list |  |  |
| `parts[].detail` | object |  |  |
| `parts[].name` | string |  |  |
| `parts[].reason` | string |  | why the part, or something in it, is not usable |
| `parts[].usable` | boolean |  |  |
| `version` | string |  |  |

## hold

### hold.release

End your run, bring the jig to its safe state and save the run's record.

`jig hold release` · `POST /v1/ops/hold.release` · Needs the hold.

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `run` | string |  |  |
| `safe_state` | list |  |  |
| `safe_state[].driver` | string |  |  |
| `safe_state[].error` | string |  |  |
| `safe_state[].safe` | boolean |  |  |

### hold.status

Report who holds the jig and until when.

`jig hold status` · `POST /v1/ops/hold.status`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `ending` | boolean |  | the run is ending: nobody can use the jig until that is done |
| `expires_at` | time |  | when the hold ends without another operation; absent while the run ends |
| `held` | boolean |  |  |
| `holder` | string |  |  |
| `since` | time |  |  |
| `yours` | boolean |  | whether the token and run ID sent with this request hold the jig |

### hold.take

Take the jig for yourself and start a run. Brings the jig to its safe state first.

`jig hold take` · `POST /v1/ops/hold.take`

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `label` | string |  | who or what this run is for, shown to others with the token's name |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `expires_at` | time |  |  |
| `holder` | string |  |  |
| `idle_seconds` | integer |  | the hold expires after this long without an operation |
| `run` | string |  | send this with every changing operation |
| `safe_state` | list |  |  |
| `safe_state[].driver` | string |  |  |
| `safe_state[].error` | string |  |  |
| `safe_state[].safe` | boolean |  |  |

## job

### job.list

List the last jobs, oldest first.

`jig job list` · `POST /v1/ops/job.list`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `jobs` | list |  |  |
| `jobs[].ended` | time |  |  |
| `jobs[].error` | object |  | why it failed |
| `jobs[].error.code` | string |  |  |
| `jobs[].error.details` | object |  |  |
| `jobs[].error.reason` | string |  |  |
| `jobs[].error.retryable` | boolean |  |  |
| `jobs[].job` | string |  |  |
| `jobs[].operation` | string |  |  |
| `jobs[].percent` | number |  | progress of the step |
| `jobs[].result` | any |  | what the operation observed, when it succeeded |
| `jobs[].run` | string |  |  |
| `jobs[].started` | time |  |  |
| `jobs[].state` | string |  | One of running, succeeded, failed |
| `jobs[].step` | string |  | what the job is doing, or did last |

### job.status

Report the state of a job.

`jig job status` · `POST /v1/ops/job.status`

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `job` | string | required | job ID |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `ended` | time |  |  |
| `error` | object |  | why it failed |
| `error.code` | string |  |  |
| `error.details` | object |  |  |
| `error.reason` | string |  |  |
| `error.retryable` | boolean |  |  |
| `job` | string |  |  |
| `operation` | string |  |  |
| `percent` | number |  | progress of the step |
| `result` | any |  | what the operation observed, when it succeeded |
| `run` | string |  |  |
| `started` | time |  |  |
| `state` | string |  | One of running, succeeded, failed |
| `step` | string |  | what the job is doing, or did last |

### job.wait

Wait until a job ends, and return its result or its error.

`jig job wait` · `POST /v1/ops/job.wait`

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `job` | string | required | job ID |
| `timeout_ms` | integer |  | return the state so far after this time, up to 600000; default 600000 |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `ended` | time |  |  |
| `error` | object |  | why it failed |
| `error.code` | string |  |  |
| `error.details` | object |  |  |
| `error.reason` | string |  |  |
| `error.retryable` | boolean |  |  |
| `job` | string |  |  |
| `operation` | string |  |  |
| `percent` | number |  | progress of the step |
| `result` | any |  | what the operation observed, when it succeeded |
| `run` | string |  |  |
| `started` | time |  |  |
| `state` | string |  | One of running, succeeded, failed |
| `step` | string |  | what the job is doing, or did last |

## mqtt

### mqtt.publish

Publish a message on the broker.

`jig mqtt publish` · `POST /v1/ops/mqtt.publish` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `payload` | string |  | text to send |
| `payload_base64` | string |  | bytes to send, instead of payload |
| `qos` | integer |  | 0, 1 or 2; default 0 |
| `retain` | boolean |  |  |
| `topic` | string | required |  |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `bytes` | integer |  |  |

### mqtt.start

Start the broker for the board and the agent. Needs the jig's access point.

`jig mqtt start` · `POST /v1/ops/mqtt.start` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `agent_password` | string | secret |  |
| `agent_user` | string | required | user name for an MQTT client of the agent, on the Ethernet side |
| `board_password` | string | secret |  |
| `board_user` | string | required | user name for the board, on the access point side |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `agent` | string |  | address and port for an MQTT client of the agent, on Ethernet |
| `agent_user` | string |  |  |
| `board` | string |  | address and port for the board, on the access point |
| `board_user` | string |  |  |

### mqtt.status

Report whether the broker runs, its addresses and the clients connected.

`jig mqtt status` · `POST /v1/ops/mqtt.status`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `agent` | string |  |  |
| `agent_reachable` | boolean |  | false while the Ethernet side has no address |
| `agent_user` | string |  |  |
| `board` | string |  |  |
| `board_user` | string |  |  |
| `clients` | list |  |  |
| `clients[].address` | string |  |  |
| `clients[].id` | string |  |  |
| `clients[].since` | time |  |  |
| `clients[].user` | string |  |  |
| `jig_client_connected` | boolean |  | false while the jig's own client has lost the broker, so that the timeline misses messages; it connects again by itself |
| `last_error` | object |  | why the broker ended by itself, if it did |
| `last_error.code` | string |  |  |
| `last_error.details` | object |  |  |
| `last_error.reason` | string |  |  |
| `last_error.retryable` | boolean |  |  |
| `running` | boolean |  |  |
| `starting` | boolean |  | true while the broker starts, such as again for a new Ethernet address; every client then has to connect again |

### mqtt.stop

Stop the broker, such as to test that the board reconnects.

`jig mqtt stop` · `POST /v1/ops/mqtt.stop` · Needs the hold.

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `stopped` | boolean |  | false when it did not run |

### mqtt.subscribe

Receive the messages on a topic filter as they arrive, until a count or a time limit. It goes on through mqtt.stop and a restart, and ends with an error when the broker fails or the access point ends.

`jig mqtt subscribe` · `POST /v1/ops/mqtt.subscribe` · Stream.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `count` | integer |  | stop after this many messages; default no limit |
| `timeout_ms` | integer |  | stop after this time, up to 3600000; default 60000 |
| `topic` | string |  | topic filter, with + and # wildcards; default # |

Observed, on each line:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `at` | time |  |  |
| `payload` | string |  | the payload, when it is text |
| `payload_base64` | string |  | the payload, when it is not text |
| `qos` | integer |  |  |
| `retained` | boolean |  |  |
| `topic` | string |  |  |

## run

### run.follow

Follow a run's timeline live, until the run ends.

`jig run follow` · `POST /v1/ops/run.follow` · Stream.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `after` | integer |  | only events with a higher seq |
| `run` | string |  | run ID; default the current run |

Observed, on each line:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `at` | time |  |  |
| `data` | object |  |  |
| `seq` | integer |  |  |
| `source` | string |  | the driver, or core |
| `type` | string |  |  |

### run.list

List the saved runs, oldest first.

`jig run list` · `POST /v1/ops/run.list`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `runs` | list |  |  |
| `runs[].bundles` | list of string |  | IDs of the bundles uploaded or flashed |
| `runs[].end_reason` | string |  | released, expired, client_gone (the client left while its run started), service_stopped or service_crashed |
| `runs[].ended` | time |  |  |
| `runs[].holder` | string |  |  |
| `runs[].jig_version` | string |  |  |
| `runs[].run` | string |  |  |
| `runs[].started` | time |  |  |

### run.timeline

Read events of a run's timeline.

`jig run timeline` · `POST /v1/ops/run.timeline`

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `after` | integer |  | only events with a higher seq |
| `limit` | integer |  | at most this many events, up to 1000; default 200 |
| `run` | string |  | run ID; default the current run |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `ended` | boolean |  | the run is over, so no events will be added |
| `events` | list |  |  |
| `events[].at` | time |  |  |
| `events[].data` | object |  |  |
| `events[].seq` | integer |  |  |
| `events[].source` | string |  | the driver, or core |
| `events[].type` | string |  |  |
| `next` | integer |  | use as after to read on |
| `run` | string |  |  |

## serial

### serial.baud

Change the serial speed, until the run ends.

`jig serial baud` · `POST /v1/ops/serial.baud` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `baud` | integer | required | speed in baud; 0 for the board's own |
| `board` | string |  | board ID; default the connected board |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `baud` | integer |  |  |
| `position` | integer |  | where the serial log was at the change |

### serial.follow

Follow the board's serial log live.

`jig serial follow` · `POST /v1/ops/serial.follow` · Stream.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `from` | integer |  | position to start at; default the last reset or flash or else the start of the run |

Observed, on each line:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `base64` | string |  | the exact bytes, given when they are not all valid UTF-8 text |
| `next` | integer |  | position after the last byte: read on from here |
| `position` | integer |  | position of the first byte |
| `text` | string |  |  |

### serial.read

Read the board's serial log from any earlier position.

`jig serial read` · `POST /v1/ops/serial.read`

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `from` | integer |  | position to start at; default the last reset or flash or else the start of the run |
| `max_bytes` | integer |  | at most this many bytes, up to 1048576; default 65536 |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `base64` | string |  | the exact bytes, given when they are not all valid UTF-8 text |
| `next` | integer |  | position after the last byte: read on from here |
| `position` | integer |  | position of the first byte |
| `text` | string |  |  |

### serial.wait

Wait until a pattern appears in the serial log, or a time limit passes.

`jig serial wait` · `POST /v1/ops/serial.wait`

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `from` | integer |  | position to start at, such as the one board.reset or serial.write returned; default the last reset or flash or else the start of the run |
| `pattern` | string | required | regular expression (Go syntax); ^ and $ match at line ends. End it with $ to get a whole line: without it, a match can end where the output so far ends |
| `timeout_ms` | integer |  | give up after this time, up to 600000; default 10000 |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `groups` | list of string |  | the text of each group in the pattern |
| `match` | string |  | the text that matched |
| `matched` | boolean |  | false when the time limit passed first |
| `next` | integer |  | position after the match: read or wait on from here |
| `position` | integer |  | where the match starts, or how far was searched |
| `waited_ms` | integer |  |  |

### serial.write

Write to the board's serial input.

`jig serial write` · `POST /v1/ops/serial.write` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `base64` | string |  | bytes to send, instead of text |
| `board` | string |  | board ID; default the connected board |
| `newline` | boolean |  | send a line feed after it |
| `secret` | string | secret | text to send, instead of text, that is kept out of the log and the timeline, also when the board echoes it. Send only the password itself; if the board prints it, the raw serial log still has it |
| `text` | string |  | text to send as it is; no line end is added unless newline is set |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `bytes` | integer |  |  |
| `position` | integer |  | where the serial log was before writing: read or wait for the answer from here |

## wifi

### wifi.ap-start

Start an access point for the board. Internet access is off unless asked for.

`jig wifi ap-start` · `POST /v1/ops/wifi.ap-start` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `channel` | integer |  | 1 to 11; default 6 |
| `internet` | boolean |  | give devices internet access from the start |
| `password` | string | secret | 8 to 63 printable ASCII characters; without one the network is open |
| `ssid` | string | required | the network's name, 1 to 32 bytes |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `address` | string |  | the Pi's address on the access point |
| `channel` | integer |  |  |
| `devices` | list |  |  |
| `devices[].hostname` | string |  |  |
| `devices[].ip` | string |  | the address it was given, once it asked for one |
| `devices[].mac` | string |  |  |
| `devices[].since` | time |  |  |
| `internet` | boolean |  |  |
| `internet_unknown` | boolean |  | true when a failure left the jig unsure whether the board reaches the internet; internet is true while any part of the way there may be open |
| `network` | string |  |  |
| `ssid` | string |  |  |

### wifi.http

Send an HTTP request to a device on the test WiFi, in either mode, and return its answer.

`jig wifi http` · `POST /v1/ops/wifi.http` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `body` | string |  | text to send |
| `body_base64` | string |  | bytes to send, instead of body |
| `headers` | object |  | headers to send. A login or a key belongs in secret_headers |
| `method` | string |  | default GET |
| `no_redirect` | boolean |  | return a redirect instead of following it; followed redirects are checked like the first address |
| `secret_headers` | object | secret | more headers, whose values are treated as secrets. A redirect to another device does not take them along |
| `timeout_ms` | integer |  | up to 60000; default 10000 |
| `url` | string | required | http:// or https:// address of a device on the test WiFi, such as http://192.168.4.1/ |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `answered` | boolean |  | false when the device did not answer; reason says how it failed |
| `body` | string |  | the body, when it is text |
| `body_base64` | string |  | the body, when it is not text |
| `elapsed_ms` | integer |  |  |
| `headers` | object |  |  |
| `reason` | string |  |  |
| `status` | integer |  |  |
| `truncated` | boolean |  | the body was longer than 1 MB |
| `url` | string |  | the last address, after redirects |

### wifi.internet

Switch internet access for the access point on or off. The devices stay connected.

`jig wifi internet` · `POST /v1/ops/wifi.internet` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `on` | boolean | required | whether devices on the access point reach the internet |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `internet` | boolean |  |  |

### wifi.join

Join the board's own WiFi network as a client, and take an address there.

`jig wifi join` · `POST /v1/ops/wifi.join` · Needs the hold.

Input:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `password` | string | secret | 8 to 63 printable ASCII characters; none for an open network |
| `ssid` | string | required | the board's network, 1 to 32 bytes |
| `timeout_ms` | integer |  | give up joining after this time, up to 120000; default 30000 |

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `address` | string |  | the Pi's address on the board's network |
| `connected` | boolean |  |  |
| `network` | string |  | the board's network: the jig sends requests only here |
| `ssid` | string |  |  |

### wifi.off

Turn the WiFi off, whatever its mode.

`jig wifi off` · `POST /v1/ops/wifi.off` · Needs the hold.

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `mode` | string |  | the mode before |

### wifi.scan

List the WiFi networks the Pi sees. Not in access point mode.

`jig wifi scan` · `POST /v1/ops/wifi.scan` · Needs the hold.

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `networks` | list |  | strongest first; empty only when the scan ran and found nothing |
| `networks[].bssid` | string |  |  |
| `networks[].channel` | integer |  |  |
| `networks[].secured` | boolean |  | whether it needs a password |
| `networks[].signal_dbm` | number |  |  |
| `networks[].ssid` | string |  | empty for a hidden network |

### wifi.status

Report the WiFi's mode, its network and the devices on it.

`jig wifi status` · `POST /v1/ops/wifi.status`

No input.

Observed:

| Field | Type | | Description |
| --- | --- | --- | --- |
| `access_point` | object |  |  |
| `access_point.address` | string |  | the Pi's address on the access point |
| `access_point.channel` | integer |  |  |
| `access_point.devices` | list |  |  |
| `access_point.devices[].hostname` | string |  |  |
| `access_point.devices[].ip` | string |  | the address it was given, once it asked for one |
| `access_point.devices[].mac` | string |  |  |
| `access_point.devices[].since` | time |  |  |
| `access_point.internet` | boolean |  |  |
| `access_point.internet_unknown` | boolean |  | true when a failure left the jig unsure whether the board reaches the internet; internet is true while any part of the way there may be open |
| `access_point.network` | string |  |  |
| `access_point.ssid` | string |  |  |
| `client` | object |  |  |
| `client.address` | string |  | the Pi's address on the board's network |
| `client.connected` | boolean |  |  |
| `client.network` | string |  | the board's network: the jig sends requests only here |
| `client.ssid` | string |  |  |
| `last_error` | object |  | why the WiFi went off by itself, if it did |
| `last_error.code` | string |  |  |
| `last_error.details` | object |  |  |
| `last_error.reason` | string |  |  |
| `last_error.retryable` | boolean |  |  |
| `mode` | string |  | One of off, access_point, client |
