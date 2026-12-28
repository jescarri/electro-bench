# 18: ble.connect gives up after one dropped link

Status: done
Blocked by: None
Type: bug

## The bug

`ble.connect` has a time limit, but fails at the first link that drops, within about a second. BlueZ then reports `le-connection-abort-by-local`.
It happens with the WiFi off too, on two boards:

- D1 Mini ESP32 (ticket 14): 1 of 6 connects. One later full run needed a retry (`20261222T183421-8451b055`).
- WROOM-32E (ticket 17): 2 of 17 full runs, and 4 of 44 connects in a loop with nothing else running (run `20261228T203113-55df8159`), two of them in a row. In `20261228T201306-d8241bb4` the link came up and was gone 0.3 s later, 0.5 s into a limit of 20 s. The
  board did not reset.

Likely cause, not proven: the first packets of a new link are lost. An LE link counts as open before the other side has answered.

## What to build

`ble.connect` tries again until its time limit when a link drops while connecting. Every dropped link stays visible, so that the retry hides no failure
(the rule of ticket 16). The full run still retries nothing itself.

Two faults in the same code, found by reading it in the review of ticket 17, are fixed with it, because trying again makes both more likely:

- The wait for the board's services does not notice that the run has ended (`internal/drivers/ble/client.go`, the `ServicesResolved` loop).
- A link lost between the services resolving and `connected` being set is missed, and the jig then reports a connection that is gone.

## Acceptance criteria

- [x] A link that drops while connecting is tried again within `timeout_ms`, and the connect succeeds when a later link holds (R22).
- [x] Each dropped link is on the timeline with its reason, and the result says how many attempts it took (R25).
- [x] When no link holds within the limit, the error is `ble_connect_failed` and names the last reason and the number of attempts. It ends at the limit (R26).
- [x] Other errors, such as BlueZ stopped or the adapter off, are not retried.
- [x] Ending the run stops a connect within a second, and the safe state is reached (R24).
- [x] A link lost just before the connect finishes is never reported as connected (R26).
- [x] On the Pi with the WiFi off, 100 connects in a row succeed. The number of dropped links before and after the fix is in the PR.
- [x] The full run's `check.json` shows how many links dropped while connecting, and `docs/reference.md` and the skill match the new behaviour.

## Proof

Driver seam: the fake BlueZ (`internal/drivers/ble/fakebluez`) drops the first links with `le-connection-abort-by-local`. First red test, committed alone: one
dropped link, then a good one, and `ble.connect` fails today. On the Pi: first measure how often a link drops with the unchanged jig, by
connecting to the test firmware (`ble-serve a`) and disconnecting repeatedly, then the same with the fix.
