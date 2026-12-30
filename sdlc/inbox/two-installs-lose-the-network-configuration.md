# Two different installs within 90 seconds can lose the original network configuration

Source: the verifier of `0003-review-leftovers`, 2026-12-30, reproduced with the fake Pi. The fault was there before that work.

An install changes `90-jig.conf` and fails before it is confirmed. A second one, from another version of the repository with other text for that file, runs within the 90
seconds. `net-rollback.sh arm` then saves the first one's unconfirmed file as the configuration "from before", so an undo restores that one and not the original.
It needs a version that changes `nm_want` in `deploy/pi-setup.sh`. Possible fix: `arm` keeps what is saved already.
