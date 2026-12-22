# A dedicated Bluetooth adapter for the jig

The Pi 4's WiFi and Bluetooth share one radio. With the jig's access point on, Bluetooth LE connections from the Pi fail
(`le-connection-abort-by-local`, 33 of 33 tries in ticket 14 of 0001-esp32-jig), so the jig keeps WiFi and Bluetooth LE
exclusive (spec 0001-esp32-jig, R35).

Idea: plug a USB Bluetooth LE adapter into the Pi (a separate radio, such as one with a CSR8510 or a Realtek RTL8761B chip),
point the BLE driver at it (`hci1`), and say in the bench config that it has its own radio. Then the jig can test firmware that
uses WiFi and Bluetooth LE at the same time, such as a board that is provisioned over BLE and then joins WiFi.

To find out: which adapter BlueZ on Debian 13 drives without extra firmware, whether the internal Bluetooth should be turned
off (`dtoverlay=disable-bt`) so that the two do not mix, and the soak (N3) with WiFi, MQTT and Bluetooth LE active together.
