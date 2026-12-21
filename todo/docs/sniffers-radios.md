# Sniffers and radios

Goal: see what is on the air independently of both the ESP32 and the Pi's own radios. No hardware chosen yet.

## Shared design

- A sniffer is a `Capture` driver: start with a filter, stop, get a file ID. Files are pcapng, so Wireshark and tshark
  can read them.
- Drivers run as separate processes. Most of these tools are Python or C, and they hang.
- Put start, stop and matched packets on the jig timeline, and note the clock offset of the device.
- Each sniffer gets its own radio. The Pi's radio stays a test instrument.
- Record "the sniffer failed" separately from "nothing was on the air".

## Bluetooth LE

- **Nordic nRF52840 dongle with nRF Sniffer firmware.** Shows up as a serial port with a Python plugin for Wireshark.
  Forum answers conflict on whether it works with `tshark`; Nordic staff suggest `nrfutil ble-sniffer`.
  Unknown: whether `nrfutil` runs on the Pi's ARM processor. One report says it misses LE Coded PHY packets.
- Encrypted connections stay unreadable unless the sniffer sees the pairing or has the keys.
- **Not needed for the Varia:** connecting as a client gives the data directly.
- For traffic to or from the Pi itself, BlueZ's `btmon` records everything without extra hardware.

## WiFi

- The Pi 4's radio cannot sniff with its normal firmware. The nexmon patches can, but their build instructions list
  kernels up to 5.15, and sniffing would take the radio away from the test.
- Use a USB adapter whose Linux driver supports monitor mode. Check the exact chipset before buying.
- For traffic through the jig's own access point, `tcpdump` on that interface is enough.

## Sub-GHz and other radios

- The [SensorsIot bench](https://github.com/SensorsIot/Embedded-AI-Harness) has working examples: RTL-SDR with `rtl_433`
  to receive, Si5351 with a PE4302 attenuator to transmit on 433 MHz.
- **ANT+:** the Varia also uses it. An nRF52840 can receive it with the right firmware. Only relevant if BLE is not enough.
- Transmitting needs care with local radio rules. A cable and attenuator avoid the problem.

## Logic level

A cheap USB logic analyzer with `sigrok-cli` would cover I2C, SPI and UART, as another `Capture` driver.
