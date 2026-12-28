# The add-on on the compute board, 2026-12-27

The board is on the jig through the FTDI adapter `A5069RR4` and the add-on. **U3 is removed**, not reworked with a diode, as Jesus reported: nothing
resets the ESP32 when the supply is low. The supply voltage was not written down. Scope: C1 IO0, C2 EN.

| Check | Result |
| --- | --- |
| `TestEveryResetLogsTheFirstBootLine` (R3, R4) | Passes: 10 of 10 into firmware (`boot:0x13`), 10 of 10 into the bootloader (`boot:0x3`), each logged from the first line |
| `TestFlashAnd1MBWithin60Seconds`, 10 times (R5) | Passes: 10 of 10, with 35.7 to 37.5 s for 1 MB (`flash-test.txt`) |
| `TestOpeningThePortDoesNotResetTheBoard` (R6) | Passes: no reset in 50 openings (`port-test.txt`) |
| N1, N2 and R2 on the board | Not measured: the scope had no RTS or DTR, and there are screenshots only |

The flash test overwrote the board's firmware. Jesus decided not to back it up first, so there is no copy on the Pi.

`reset-test.txt` has the test's output, and a count of the boot modes and `waiting for download` in its serial log.

In `firmware-reset.png` IO0 is low while EN is low and rises with it. The likely cause is that the ESP32's internal pull-up is off during reset and the
scope's 1 MΩ pulls the line down. All 10 firmware resets still started the firmware.

## Fault found on the way

At first every firmware reset ended in the bootloader, because IO0 was always at 0 V (`firmware-reset-io0-stuck-low.png`). The jig had DTR and RTS
released, and both read 3.3 V, but so did Q4's gate, which should be at 0 V. The fault was gone at the next try. What removed it is not
written down, so if IO0 sticks low again, start at Q3, R3 and Q4's gate.
