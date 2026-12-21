# 03: Serial and reset on the D1 Mini

Status: todo
Blocked by: 02
Type: feature

## What to build

An agent resets the board and reads its serial output from the boot ROM's first line, waits for a pattern, writes to the board, and
changes the speed. The recorder runs whenever the board is plugged in, even when no one holds the jig.

This is the riskiest ticket. Prove on hardware first that opening the port does not reset the board. If it does and cannot be avoided,
stop and take N1 back to the spec.

Use `go.bug.st/serial` with `InitialStatusBits` set so DTR and RTS are both released. Closing the port must not reset the board either.

## Acceptance criteria

- [ ] The bench config lists boards by USB identity, chip and GPIO lines. Operations take a board ID that defaults to the connected board (N9).
- [ ] Two known boards connected at once is a jig error naming both. Two boards with the same USB serial number are told apart by USB path (N9).
- [ ] The board can be reset into its firmware or its bootloader (R6).
- [ ] After a reset, the log includes the first line the boot ROM prints (R7).
- [ ] Serial can be read from an earlier position, followed live, and waited on. A time limit passing is an observation (R8).
- [ ] The agent can write to the board and change the speed. Bytes that are not text survive reading and saving unchanged (R9).
- [ ] Opening the port 50 times and restarting the service 10 times causes no reset (N1).
- [ ] Unplugging gives `board_not_connected`, and plugging in again works without a restart (N8).
- [ ] Health says whether the board is usable, and why not (R27).

## Proof

Driver seam: a pseudo-terminal. Modem lines cannot be seen there, so resets are proven on the Pi. On the Pi: 20 resets, each with the first boot line, and the N1 counts above. Replug is tested by unbinding and rebinding the USB device in software.
