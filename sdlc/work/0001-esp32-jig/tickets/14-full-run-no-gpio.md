# 14: Unattended full run without GPIO

Status: done
Blocked by: 13
Type: feature

## What to build

One command runs every action except GPIO on the D1 Mini, from this machine, with nobody at the bench, and saves the record. It also measures the
spec's speed limits. This finds dependability problems before Jesus has to wire anything.

The run is a script that uses only the CLI. It stops at the first failure and keeps the record. It takes the board ID as an argument, so tickets 16
and 17 reuse it.

## Acceptance criteria

- [x] `make fullrun` covers upload, flash, reset, boot log, access point with and without internet, client mode, HTTP requests, web proxy, MQTT with a broker restart, and both BLE roles.
- [x] The saved record shows every step.
- [x] It passes 3 times in a row on the D1 Mini.
- [x] An ESP-IDF and an Arduino sample project are uploaded and flashed, and boot.
- [x] At 921,600 baud for 10 minutes, at a quarter of what the line carries, no serial byte is lost: once with WiFi and MQTT active, once with
  Bluetooth LE active (N3 as revised). The test firmware sends numbered, checksummed lines.
- [x] WiFi and Bluetooth LE are exclusive (R35): either one starting while the other uses the radio is refused with `radio_in_use`, naming
  what holds it and how to free it; the full run checks it on the bench.
- [x] The flash time for a 1 MB image is measured and within 60 seconds (N4).
- [x] The PR reports the measurements. A missed limit goes back to the spec, not into a relaxed test.

## Proof

The hardware suite, run from this machine against the Pi. The run must also fail when it should: unbind the board's USB device during a run and see a jig error, not a pass.
