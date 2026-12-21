# 11: Bluetooth LE as a device

Status: todo
Blocked by: 05, 06
Type: feature

## What to build

The agent uploads a profile, and the jig becomes that Bluetooth LE device. The board connects, reads, writes and receives notifications, and all of
it is on the timeline.

Talk to BlueZ over D-Bus with `github.com/godbus/dbus/v5`: `GattManager1` and `LEAdvertisingManager1`. Handle `ReadValue`, `WriteValue`,
`StartNotify` and `StopNotify` ourselves, so nothing the board does is hidden. The profile is a JSON file; describe its schema in the operation. The
test firmware gains BLE client commands.

## Acceptance criteria

- [ ] The jig advertises the profile's name, services and characteristics (R21).
- [ ] The board's connection, disconnection, reads, writes and subscriptions are each on the timeline (R21, R25).
- [ ] Reads return the profile's value, which the agent can change (R21).
- [ ] Notifications are sent on request and on a timed script. Sending with no subscriber is reported as such (R21).
- [ ] An invalid profile is refused with the field that is wrong, before advertising starts (R26).
- [ ] No pairing is asked for or accepted.
- [ ] A blocked radio, a stopped BlueZ and a missing adapter are different jig errors (R26, R27).
- [ ] Asking a board whose chip has no Bluetooth is reported from the bench config (N9).
- [ ] The safe state stops advertising, disconnects and removes the services (R24).

## Proof

Driver seam: a fake BlueZ on a private `dbus-daemon`. On the Pi: the board finds the jig, connects, reads, writes and gets notifications from a script. First red test: a board read appears on the timeline.
