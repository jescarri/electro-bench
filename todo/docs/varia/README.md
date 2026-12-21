# Garmin Varia RTL515 over BLE

Goal: record a real radar, replay it, and let the jig pretend to be an RTL515, so ESP32 firmware can be developed
without a radar or traffic.

Sources: working ESP32 code in `~/opencity-radar-ble` (commit `d14037f`; only `src/RadarManager.cpp`,
`include/Config.h` and the capture logger are useful, ignore the rest), its captures, and the public projects below.

## Connecting to a real radar

No pairing is needed (confirmed):

1. Press the radar's power button.
2. Wait for the BLE LED to light up.
3. Scan, connect, subscribe. It connects immediately.

- **Find it:** by service UUID in the advertisement, or by a name starting with `RTL`. The code uses an active scan.
- **Do not pair or bond.** The working code sets no security at all.
- **It may switch itself off:** one project reports the radar giving up after about 5 minutes if it does not consider
  itself paired, and kept it awake with a Garmin head unit. That project's radar model is not stated.
- **Other models differ:** the newer Rearvue 820 reportedly needs a secure bond and a handshake. Out of scope.

## GATT

| UUID | What | Use |
| --- | --- | --- |
| `6a4e3200-667b-11e3-949a-0800200c9a66` | Radar service | Also in the advertisement |
| `6a4e3203-667b-11e3-949a-0800200c9a66` | Radar data | Notify |
| `6a4e3205-667b-11e3-949a-0800200c9a66` | Configuration | Write `[mode, 0x00]` to set the light |
| `0x180F` / `0x2A19` | Standard battery service / level | Read, 0-100% |

`6a4e3201` appears in an old design document there. It is the wrong UUID for radar data.

Light modes from the code, effect on the light not verified: `0x00` off, `0x01` solid, `0x03` slow flash,
`0x04` peloton, `0x07` night flash, `0x0F` day flash, `0x10` auto. The code turns the light off after connecting.

## Radar data notification

Length is `1 + 3 x vehicles`.

| Byte | Meaning | Confidence |
| --- | --- | --- |
| 0 | Packet identifier. **Not a vehicle count.** | Reported by pycycling and variaconnector; exact values unknown |
| 1, 4, 7... | Vehicle ID; stays the same while a vehicle is tracked | Confirmed in captures (128-245 seen) |
| 2, 5, 8... | Distance in metres | Confirmed: agrees with the approach speed |
| 3, 6, 9... | Approach speed in km/h | Likely: speed derived from distance is typically 85% of it |

- One byte alone means no vehicles.
- At most 6 vehicles fit in a packet (19 bytes; BLE's default limit is 20).
- For more than 6, an RTL515 project treats a packet whose identifier is the previous one plus 2 as a continuation,
  and joins the two lists. It saw 8 vehicles in the radar's demo mode. Our captures contain no such case.
- Updates come every 140 ms (confirmed: 140 ms is by far the most common gap, longer gaps are multiples of it).

## The captures

`captures/raw-*.data`, copied from the radar repo. They hold no GPS data; the vehicle CSVs left behind do.

Each record, little-endian and packed:

    uint32 timestamp_ms    milliseconds since the ESP32 booted
    uint16 length
    uint8  data[length]

**They are not truly raw.** The logger rebuilt each packet, which matters in three ways:

1. **Byte 0 is the logger's vehicle count, not the radar's byte.** The original value is lost.
2. **Unchanged packets are missing.** The logger only wrote a record when something changed.
3. **Timestamps are the ESP32's.** Some records arrive in bursts, under 40 ms apart.

Files are named by date, and several boots can be appended to one file, so time can jump backwards. Split there.

| File | Records | Most vehicles | Good for |
| --- | --- | --- | --- |
| `raw-20251128.data` | 2,682 | 6 | Heavy traffic, about 65 vehicle IDs |
| `raw-20260126.data` | 210 | 1 | Several single vehicles, 3 backward time jumps |
| `raw-20260123.data` | 57 | 1 | A backward time jump |
| `raw-20260111.data` | 49 | 1 | A slow approach down to 0 m, 1 backward time jump |
| `raw-20260122.data` | 30 | 1 | Shortest case: one vehicle, never clears |
| `raw-00000078`, `-110`, `-171`, `raw-20260110` | 13-33 each | 1 | Short single vehicles with clears |

All 3,132 records parse with no leftover bytes. Start of the first multi-vehicle passage in `raw-20251128.data`:

    73209  01 9a 65 3e              ID 9a at 101 m, 62 km/h
    73361  02 9b 43 38 9a 63 3e     ID 9b at 67 m, 56 km/h; ID 9a at 99 m, 62 km/h
    73501  02 9b 41 37 9a 61 3d

Vehicles are always listed nearest first: true in all 1,714 multi-vehicle records.

## What the jig needs to do

**Record.** The Pi connects as a client, as above, and stores every notification exactly as received, with its own
timestamp. No sniffer is needed. Do this first: one recording with the radar's demo mode settles byte 0.

**Replay.** Convert old captures by replacing byte 0, repeating the last packet every 140 ms to fill the gaps, and
splitting at backward time jumps. New recordings replay as they are.

**Emulate.** Advertise as `RTL` plus digits with the radar service UUID, serve the characteristics above, accept
subscriptions without pairing, and log what the firmware writes to the light characteristic.

- TinyGo Bluetooth covers all of this on Linux: advertising, GATT server, notifications, write events. Its missing
  pairing support does not matter here.
- The Pi keeps its own Bluetooth address, so firmware that looks for one specific radar address will not find it.

**Generate.** Scripted scenarios are more useful than captures for tests: one car approaching at a set speed, two cars
swapping order, an ID that disappears mid-approach, 7 or more cars, a dropped connection, a low battery.

## To confirm with the real radar

1. Values of byte 0: when idle, with 1 to 6 vehicles, and across a split packet.
2. Does it send a notification every 140 ms when nothing changes, or when there are no vehicles?
3. Full advertisement, characteristic properties, and any services not listed here.
4. Does it switch off without a paired head unit, and after how long?
5. Can the ESP32 and the Pi be connected at once? If so, one drive gives both sides of the comparison.
6. Light modes: what each value does.

## References

- [hansbakker/variaconnector](https://github.com/hansbakker/variaconnector): RTL515, split packets. No licence file.
- [pycycling](https://github.com/zacharyedwardbull/pycycling): RVR315 parser, MIT.
- [akosborn/varia-consumer](https://github.com/akosborn/varia-consumer): parser with tests; byte 0 of `0x10` and `0x11`
  appears in its test data, which may be invented.
- [maciejwie/radar-logger](https://github.com/maciejwie/radar-logger): the 5-minute report, MIT.
- [Garmin forum thread on the RTL515](https://forums.garmin.com/developer/connect-iq/f/discussion/240452/bluetooth-profile-for-garmin-varia-rtl515)
- [Garmin Radar Data BLE program](https://developer.garmin.com/radar-data-ble/overview/): possible official documentation.
