# A flash sometimes gets no data from the board

`board.flash` failed 2 times out of 110 on 2026-12-28, the day the bare WROOM-32E (`compute-board`, FTDI FT232R with the auto-reset add-on) did its
full runs. Both times esptool tried for about 40 s and ended with `Failed to connect to Espressif device: No serial data received`.
The jig reported `flash_failed` correctly, and the board booted normally right after. The cause is not known.

How often, from the jig's log and the kept run records:

| Flashes | Failed |
| --- | --- |
| All on 2026-12-28 | 2 of 110 |
| Arduino sample, right after the ESP-IDF sample, in the full runs on the WROOM-32E | 2 of 22 |
| The other two flashes of those full runs | 0 of 48 |
| Arduino sample in the full runs on the two D1 Minis (CP2102) | 0 of 37 |
| All before 2026-12-28, all boards | 1 of 238, after 3 s, so not this fault; its reason was not in the log |

Two failures are too few to say that the Arduino step or this board is to blame, but both point there. A loop of 142 connects with the jig's
esptool options did not fail; it did not have the ESP-IDF sample running.

What is known of the two (more in `sdlc/work/0001-esp32-jig/plan.md`, Deviations):

- `20261228T194841-ae8b1006`: esptool's first call worked, its second (`write-flash`) failed. About 8 minutes after a board swap.
- `20261228T211759-7be43c38`: the first call (`flash-id`) failed. Afterwards the jig found 456 bytes held in the USB adapter that esptool had not
  reported (`adapter_reset` on the timeline), and reset the adapter.
- No USB disconnect and no undervoltage in the Pi's logs.

**Not seen again since the programmer was reconnected** later that day: 133 flashes, none failed, 61 of them the Arduino sample right after the ESP-IDF sample.
At 2 in 22 that is under a 1 % chance, so a bad contact is now the likeliest cause. After the first reconnecting, IO0 was not pulled low at all (0 of 15 resets into the
bootloader, EN fine) until the connection was worked on again. That gave another error, "Invalid head of packet", so it is not proven to be the same fault.

Suspects, none proven: the FT232R or its driver holding back received data; the auto-reset add-on not resetting the chip; a loose
cable (the jig is not firmly fixed).

To find out:

1. Fix the cables and the add-on in place. The two samples in turn, 50 rounds, already passed after the reconnecting. If it comes back, move each wire in turn during that loop.
2. Flash the Arduino sample twice in turn, as a comparison, and do the first loop on a D1 Mini.
3. On a failure, before anything resets the adapter: does it still hold data, and does a USB reset alone cure it? Scope on EN, IO0 and the adapter's RX.

Then decide on a fix. A retry in the jig may hide a real fault, so any retry must stay visible, as with `ble.connect` (ticket 18).

Also found: `board.reset` with `mode: bootloader` answers `ok` when the chip boots its firmware instead (`boot:0x13`, not "waiting for download"). The jig could read the
boot line and say so, and a failed flash could name the line that does not work: EN, IO0 or the serial data.
