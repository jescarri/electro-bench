# 10: MQTT broker

Status: done
Blocked by: 07
Type: feature

## What to build

An agent starts a broker that both it and the board can use, publishes and subscribes with the CLI alone, and stops and starts the broker to test
reconnection.

mosquitto runs as a child program with one listener per side, each with its own users. The driver asks for access point mode through a capability
in the core, and does not import the WiFi driver. The jig subscribes to everything with a third, internal user to fill the timeline. The test
firmware gains MQTT commands. Install mosquitto on the development machine without its service, and add it to the report.

## Acceptance criteria

- [x] Starting the broker outside access point mode is refused and names the current mode (R16).
- [x] Board and agent use different credentials, and each works only on its own side. Anonymous clients are refused on both (R16).
- [x] The CLI publishes and subscribes with no other MQTT client. Binary payloads survive (R17).
- [x] Every message, and every client connecting and disconnecting, is on the timeline (R17).
- [x] The broker stops and starts within a run, and the board reconnects with the same credentials (R18).
- [x] Leaving access point mode stops the broker, and the timeline says so (R16).
- [x] The safe state stops the broker (R24).
- [x] Passwords do not appear in process arguments, logs or run records, and their file is readable by root only (N6).

## Proof

Driver seam: a real mosquitto on localhost with a fake access point capability. `make check` fails with a clear message if mosquitto is missing; it does not skip. On the Pi: the board and this machine exchange messages, before and after a broker restart. First red test: starting without an access point is refused.
