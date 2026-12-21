# 06: Pi install

Status: todo
Blocked by: 01
Type: feature

## What to build

One documented step takes the Pi from its current state to a running jig that starts on boot. Running it again is safe.

It installs hostapd and mosquitto from Debian, fetches the pinned esptool, turns off the packages' own services, tells NetworkManager to
leave `wlan0` alone, unblocks both radios, sets the WiFi country to CA, installs the systemd unit and creates the first token.

Changing NetworkManager can cut off SSH. Before the change, start a timer on the Pi that restores the old configuration, and cancel it only
after a new SSH connection works.

## Acceptance criteria

- [ ] The documented step works from the Pi's current state and leaves `jig health` working from this machine (R33).
- [ ] A second run changes nothing, keeps existing tokens and the bench config, and does not print a new token (R33).
- [ ] Both radios are unblocked and the country is CA, also after a reboot (R33).
- [ ] `wlan0` is unmanaged, and `eth0` keeps its address and its management (R33).
- [ ] No mosquitto, hostapd or dnsmasq started by Debian is running (R33).
- [ ] The service starts on boot and restarts after a crash (N8).
- [ ] The rollback restores the network when the install does not confirm.
- [ ] `docs/installed-software.md` lists every package and system change on the Pi, with how to undo it.

## Proof

On the Pi: install twice, compare the state, reboot, and check health. Test the rollback once by not confirming. In `make check`: the install script passes shellcheck.
