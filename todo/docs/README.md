# Later work: context

What we already know about jig features that are not in round 1, so nobody has to research them again.
Round 1 itself is described in `sdlc/inbox/esp32-jig.md`. Nothing here is a commitment or a design decision.

| Topic | File | State |
| --- | --- | --- |
| Garmin Varia RTL515: record, replay, emulate | [varia/README.md](varia/README.md) | Protocol known, one byte to confirm |
| Nordic PPK2 power profiler | [ppk2.md](ppk2.md) | Protocol known, licence choice open |
| benchctl instruments (scope, generator, DMM) | [benchctl.md](benchctl.md) | Working tool, integration choice open |
| Bluetooth, WiFi and other sniffers, radios | [sniffers-radios.md](sniffers-radios.md) | Hardware not chosen |
| Analog and I2C sensor emulation | [sensor-emulation.md](sensor-emulation.md) | Ideas only |

Labels used in these files:

- **Confirmed:** Jesus has seen it work, or it was checked against data or source code.
- **Reported:** someone else's project or forum post says so.
- **Unknown:** needs a test on real hardware.

Researched 2026-12-21. Nothing was run on hardware.
