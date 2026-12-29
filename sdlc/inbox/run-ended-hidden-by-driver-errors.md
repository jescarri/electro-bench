# Some operations report their own failure when the run ended

Source: exploration for the plan of `0003-review-leftovers`, 2026-12-29. Found by reading the code, not reproduced.

The core reports `run_ended` for a stopped operation only when the driver's error is not a `core.Error` already (`internal/core/core.go`, `perform`). These wrap every error with `core.Fail`,
so an agent is told that the WiFi or the broker failed:

- `wifi.ap-start`: `internal/drivers/wifi/ap.go:123`
- `wifi.join`: `failed` in `internal/drivers/wifi/client.go`
- `mqtt.start`: `internal/drivers/mqtt/mqtt.go:217`

`wifi.scan` has the same fault and is fixed in `0003-review-leftovers` (R11).
