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

Suspects, none proven: the FT232R or its driver holding back received data; the auto-reset add-on not resetting the chip; a loose
cable (the jig is not firmly fixed).

To find out:

1. Fix the cables in place. Then flash the ESP-IDF sample and the Arduino sample in turn until it fails: at 2 in 22, 50 rounds would show it 99 times in 100.
2. Flash the Arduino sample twice in turn, as a comparison, and do the first loop on a D1 Mini.
3. On a failure, before anything resets the adapter: does it still hold data, and does a USB reset alone cure it? Scope on EN, IO0 and the adapter's RX.

Then decide on a fix. A retry in the jig may hide a real fault, so any retry must stay visible, as with `ble.connect` (ticket 18).
Until then, about 1 full run in 11 can fail on this, and ten in a row on the WROOM-32E pass about 4 times in 10.
