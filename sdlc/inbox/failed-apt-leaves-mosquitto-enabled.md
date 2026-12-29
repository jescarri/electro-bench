# After a failed `apt`, Debian's mosquitto can start at the next boot

Source: exploration for the plan of `0003-review-leftovers`, 2026-12-29. Found by reading the code, not reproduced.

`deploy/pi-setup.sh` installs the packages in step 1 and masks their services in step 2. When `apt` fails after mosquitto was installed, step 2 does not run, so
`mosquitto.service` may stay enabled and hold port 1883 after a reboot. The next install masks it. Masking before `apt` would avoid it.
