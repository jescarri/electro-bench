# 16: Full runs on the D1 Mini

Status: done
Blocked by: 15
Type: feature

## What to build

The complete full run, GPIO included, passes 10 times in a row on the D1 Mini with nobody touching the bench. This is the dependability target from the
intent.

A failure is fixed at its cause and the count starts again. Retrying inside the run to hide a failure is not a fix.

## Acceptance criteria

- [x] 10 consecutive full runs pass, and their records are kept.
- [x] Each record shows every action in the intent's proposed outcome.
- [x] The 10-minute serial test passes with GPIO also active (N3).
- [x] Any failure on the way is listed in the PR with its cause and its fix.
- [x] `docs/installed-software.md` matches what is installed on the development machine and on the Pi.

## Proof

The hardware suite, repeated 10 times by one command. The verifier reads the saved records, not only the exit code.
