# 07: WiFi access point

Status: done
Blocked by: 05, 06
Type: feature

## What to build

An agent gives the board a WiFi network, sees it join, and switches internet access on and off without restarting the network. Nothing on
that WiFi can reach the jig's API, SSH or the home network.

hostapd and dnsmasq run as child programs. The firewall uses its own nftables table, loaded before the radio starts. The test firmware gains
commands to join a network and to try a connection to a given address.

## Acceptance criteria

- [x] WiFi is off, access point or client. A conflicting request is refused and names the current mode (R10).
- [x] The agent sets SSID, password and channel. An invalid value is refused before the radio is touched (R11).
- [x] Devices get an address, and each join and leave is on the timeline with its address (R11).
- [x] Internet access is off by default, and changes without the board losing its connection (R12).
- [x] With internet off, the Pi forwards nothing and resolves no outside names (R12).
- [x] From the board, only DHCP, DNS and the broker port on the Pi are reachable. The API, the proxy port and SSH fail (R15).
- [x] With internet on, the board reaches a public address, but no private address on the Ethernet side (R15).
- [x] No IPv6 path gets around these rules (R15).
- [x] hostapd failing or dying is a jig error with a reason, and WiFi is then reported as off (R26, R27).
- [x] The safe state turns WiFi off and removes the firewall table and forwarding (R24).
- [x] Passwords are not in logs or run records (N6).

## Proof

Driver seam: stub hostapd and dnsmasq for modes, events and failures. On the Pi: the board joins, and tries each allowed and forbidden address with internet off and on. First red test: starting client mode while the access point runs is refused and names the mode.
