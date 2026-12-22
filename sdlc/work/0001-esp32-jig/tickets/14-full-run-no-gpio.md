# 14: Unattended full run without GPIO

Status: blocked: N3 fails with the line full (it holds at 25 % and 50 %), and Bluetooth LE connections fail while the access point is on; both go to the spec (plan, Deviations)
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
- [ ] At 921,600 baud for 10 minutes, with WiFi, MQTT and BLE active, no serial byte is lost. The test firmware sends numbered, checksummed lines (N3).
- [x] The flash time for a 1 MB image is measured and within 60 seconds (N4).
- [x] The PR reports the measurements. A missed limit goes back to the spec, not into a relaxed test.

## Proof

The hardware suite, run from this machine against the Pi. The run must also fail when it should: unbind the board's USB device during a run and see a jig error, not a pass.
