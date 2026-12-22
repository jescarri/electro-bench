# 01: Check the adapter and parts

Status: todo
Blocked by: None
Type: feature

## What to build

**Needs Jesus:** all measurements. The agent gives the steps one at a time and writes down the results.

The spec assumes several things about the hardware in hand. This ticket confirms them before anything is drawn or soldered, in
`hardware/auto-reset/checks.md`: what was checked, how, the reading, and whether it matches the spec. The compute board is not connected to the
adapter for the voltage checks.

## Acceptance criteria

- [x] The pin order of the adapter's side row is written down as read from the adapter itself, and compared with the spec's: DCD, RSD, GND, RI,
      RXD, VCC, RTS, DTR, TXD (R9).
- [x] With the jumper on 3.3 V and the port idle, TXD, RTS and DTR each read about 3.3 V, not 5 V (R9).
- [x] The adapter's USB vendor, product and serial number are written down (R11).
- [x] The A1SHB is confirmed as a P-channel MOSFET with gate, source and drain on pins 1, 2 and 3, from the datasheet. Changed by Jesus on
      2026-12-22: no diode test, and the schematic names the pins G, S and D, so the breakout boards' labels are not needed (`plan.md`, Deviations).
- [x] The maker and tolerance of the 100 nF capacitors in hand are written down, for ticket 02.
- [ ] With RESET pressed by hand and a serial terminal open at 115200 baud, the compute board prints the ROM's first boot line, including the boot
      mode. Its V_BAT is supplied at 3.5 V (R4).
- [x] The adapter's photo is in `hardware/auto-reset/`.
- [x] Any mismatch is reported to Jesus before ticket 03 starts, and its effect on the circuit is in `plan.md` under Deviations.

## Proof

No automated test: these are readings of real parts. The verifier checks that `checks.md` has a reading for each item, not only "ok".
