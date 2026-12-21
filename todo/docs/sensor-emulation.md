# Analog and I2C sensor emulation

Round 1 GPIO is digital only: 0 V or 3.3 V, directly or through a MOSFET. This is what comes after.

## Analog

- The Pi has no analog output. Options: a small I2C or SPI DAC on the Pi, the bench generator through benchctl, or
  PWM with an RC filter for slow signals.
- ESP32 inputs take 3.3 V at most, and their ADCs are not very accurate. Tests need tolerances, not exact values.
- A scenario is a list of voltages over time, in the same format as the GPIO and BLE scripts.

## I2C and SPI

The ESP32 is the bus controller, so the emulator must answer as a target device.

- The Pi's chip has target-mode hardware. The `pigpio` library is reported to use it to receive messages. Unknown on a
  Pi 4 with a current kernel, and Linux timing makes it fragile.
- **A small microcontroller is probably better:** an RP2040 or spare ESP32 on USB that holds the register map and
  takes updates from the jig. It would be one more driver process.
- Describe a sensor as data: address, registers, values over time. Then the same file works for any hardware.
- Fault cases are the main value: no answer, a stuck bus, a wrong device ID, corrupt data.

## MOSFET outputs

- The gate needs a pull resistor so the load stays off while the Pi boots and its pins float.
- Use a logic-level MOSFET that is fully on at 3.3 V.
- Record per pin whether high means on or off, so tests can say "on".
