# 17: Full runs on the bare WROOM-32E

Status: todo
Blocked by: 16
Type: feature

## What to build

**Needs Jesus first:** the auto-reset circuit on the FTDI adapter, and the GPIO wires moved to the bare module.

The same full run passes on the second board. The reset behaviour should match the D1 Mini, so only the bench config should change.

## Acceptance criteria

- [ ] Swapping the boards needs no edit once both are in the bench config (N9).
- [ ] 20 resets each show the first boot line, and opening the port 50 times causes no reset (R7, N1).
- [ ] 10 consecutive full runs pass, and their records are kept.
- [ ] The 10-minute serial test passes (N3).
- [ ] No Go code changed for this board, or `plan.md` says why under Deviations.

## Proof

The hardware suite from ticket 16 with the other board ID.
