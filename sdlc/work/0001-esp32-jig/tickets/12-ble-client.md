# 12: Bluetooth LE as a client

Status: todo
Blocked by: 11
Type: feature

## What to build

The jig scans for the board, connects, lists its services, reads, writes and subscribes. It uses the D-Bus code from ticket 11. The test firmware
gains a BLE server.

## Acceptance criteria

- [ ] A scan reports name, address, signal strength and advertised services. An empty result means the scan ran (R22, R26).
- [ ] The jig connects and lists services and characteristics with what each allows (R22).
- [ ] It reads, writes with and without response, and subscribes. Notifications are on the timeline and can be waited on (R22).
- [ ] The board disconnecting is an observation on the timeline. A later read is an error that says it is not connected (R22, R26).
- [ ] After the board is flashed with different services, the jig sees the new ones, not a cached list (R22).
- [ ] Using both roles at once works, or is refused with a clear reason (R22, R26).
- [ ] The safe state stops scanning and disconnects (R24).

## Proof

Driver seam: the fake BlueZ from ticket 11. On the Pi: connect to the test firmware, read, write and receive notifications; flash other services and list again. First red test: a scan that BlueZ refuses is a jig error, not an empty list.
