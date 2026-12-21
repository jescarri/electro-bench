# 05: Flash job

Status: done
Blocked by: 03, 04
Type: feature

## What to build

An agent flashes a bundle by ID and reads the boot log of its own firmware. The flash continues if the agent disconnects, and the
result can be fetched later. Follow the spec's flash sequence.

This adds the job engine to the core and `internal/proc`, which starts, watches and stops child programs. esptool 5.7.0 is the standalone
arm64 build, downloaded by `deploy/fetch-esptool.sh` with its checksum pinned. Ticket 06 uses the same script; whichever is built first
creates it. Version 5 names its options `write-flash`, `erase-flash` and `--after no-reset`.

## Acceptance criteria

- [x] Flashing writes and verifies the images, then resets the board. It can erase the whole flash first (R3).
- [x] The log after a flash includes the first boot line (R7).
- [x] A bundle for another chip, with overlapping images, or too big for the flash is refused before anything is written (R4).
- [x] A flash is a job with progress. It finishes when the client disconnects or the hold would expire, and its result can be read later (R5, R23).
- [x] A service restart during a flash leaves the job reported as failed, never as running or successful (R5, R26).
- [x] After any failure the recorder has the port again (R7).
- [x] A missing esptool and an unplugged board give different jig errors (R26).
- [x] Child programs get arguments as a list, never through a shell, and are gone after the service is killed (N10).
- [x] A 1 MB image at 460,800 baud finishes within 60 seconds (N4).

## Proof

Driver seam: a stub esptool that can succeed, fail or hang; HTTP API seam for jobs. On the Pi: upload the test firmware, flash it, see its banner; kill the service during a flash, then flash again successfully.
