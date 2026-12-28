# Quick test of the add-on, 2026-12-27

The generator played DTR (CH1) and RTS (CH2) at 0 to 3.3 V. Scope: C1 EN, C2 IO0, C3 DTR, C4 RTS. EN and IO0 each had 2 kΩ to 3.3 V,
as reported by Jesus. The compute board was not connected.

All 14 checks pass. Jesus accepted these measurements on 2026-12-27.

| Check | Measured | Limit |
| --- | --- | --- |
| RTS low alone | EN 0.00 V, IO0 3.31 V | Only EN low (R1) |
| DTR low alone | EN 3.32 V, IO0 0.00 V | Only IO0 low (R1) |
| Both or neither low | EN 3.32 V, IO0 3.33 V | Neither low (R1) |
| EN during a reset | 0.02 V | Below 0.6 V (N1) |
| EN's hold after RTS is released: firmware, bootloader | 10.5 ms, 9.3 ms | 1 to 25 ms (R2) |
| IO0 while EN rises, bootloader | 0.02 V | Below 0.8 V (N2) |

## What this does not show

- **U3's push of about 15 mA on EN.** The 270 Ω to 4.2 V was not fitted, so N1 is shown only for a board with the U3 rework.
- **The current from the adapter's pins (N3).** The unpowered FTDI adapter was still plugged into P1. With one line low, the high line fell to
  about 3.0 V and the low one rose to about 0.27 V: about 5.5 mA between them through the generator's 50 Ω. The adapter's
  unpowered chip is the likely path. This was not confirmed by a run without it.
- The 1 µF on EN was not fitted, and the adapter's idle levels were not measured to 0.01 V.

## Files

`benchctl apply static.yaml`, `firmware.yaml` and `bootloader.yaml` run the test and switch the generator off at the end. The last two write the
CSV files. The screenshots were taken after each run with `benchctl screenshot scope`.
`static.py` checks `static.txt` (one line per state, from `static.json`), and `check.py` checks the CSV files. Both exit non-zero on a failure.
