# 08: WiFi client and HTTP requests

Status: todo
Blocked by: 07
Type: feature

## What to build

An agent finds the board's own WiFi, joins it, and sends HTTP requests to the board through the jig. The same request operation works when the
board is on the jig's access point.

`wpa_supplicant` runs as a child program on `wlan0`, separate from the system's. Get the address with a DHCP client inside the jig that takes the
address only. The rule "only devices on the test WiFi" lives in one place, because ticket 09 uses it too. The test firmware gains a command to
start its own access point with a small web server.

## Acceptance criteria

- [ ] A scan lists networks. An empty list is returned only when the scan ran; a scan that could not run is a jig error (R13, R26).
- [ ] The jig joins by SSID and password and reports its address. A wrong password, a missing network and no DHCP answer are told apart (R13).
- [ ] The Pi's default route and DNS do not change while in client mode (R13).
- [ ] A board network that overlaps the Ethernet addresses is a jig error (R26).
- [ ] The agent sends any method, headers and body, and gets status, headers and body, in both WiFi modes (R14).
- [ ] Requests to any address outside the test WiFi are refused, including through redirects and names that resolve elsewhere (R15).
- [ ] In client mode the board's network cannot reach the API, the proxy port or SSH (R15).
- [ ] A board that does not answer is an observation; WiFi being off is a jig error (R26).

## Proof

Driver seam: a stub wpa_supplicant and a local HTTP server. On the Pi: join the test firmware's WiFi, load its page and change a setting with a POST. First red test: a request to an address outside the test WiFi is refused.
