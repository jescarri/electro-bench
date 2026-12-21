# 02: Hold, runs, timeline and safe state

Status: done
Blocked by: 01
Type: feature

## What to build

An agent takes the jig, works, and releases it. Everything it did is on one timeline, saved, and can be downloaded afterwards. A second
agent is told who holds the jig and until when. The sample driver proves that a new instrument needs no core change.

## Acceptance criteria

- [x] One client holds the jig. A changing operation without the current run ID is refused and names the holder and the expiry time (R23).
- [x] Any operation by the holder renews the hold, including one still running. It expires after the configured idle time, default 10 minutes (R23).
- [x] Two clients with the same token cannot both change things (R23).
- [x] Every driver reaches its safe state when a run starts, ends or expires, and when the service starts or stops. One driver failing does not stop the others, and is reported (R24).
- [x] Operations, results and observations are on one timeline with 1 ms timestamps that never go backwards when the system clock changes (R25, N2).
- [x] The run record can be downloaded after the run ends and after a service restart. It holds no tokens or passwords (R25, N6).
- [x] Runs are deleted oldest first above the disk limit, never the current one. A full disk is a jig error (N7).
- [x] The timeline can be followed live, also through an HTTPS reverse proxy (N5).
- [x] The sample driver's operations appear in HTTP and the CLI, and its change touches no file in `internal/core`, `internal/httpapi` or `internal/cli` (R31).

## Proof

HTTP API seam with fake drivers and a fake clock for expiry; CLI seam for the exit code of a refused hold; a Go reverse proxy with a test certificate for streams. First red test: a second client is refused and told the holder.
