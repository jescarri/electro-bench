# The install does not say when the undo of its network change only half worked

Source: the verifier of `0003-review-leftovers`, 2026-12-30, reproduced with the fake Pi. It needs two faults at once.

The countdown of `net-rollback.sh extend` cannot start, and `nmcli general reload conf` fails while the change is undone. The install fails and the old file is back, but NetworkManager has not
read it, and the output mentions only the countdown. When `nmcli` exits with 3, `deploy/pi-setup.sh` takes that for "nothing left to undo" and tries again; that failed safely in the test.
