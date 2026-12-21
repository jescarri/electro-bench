# 01: Service and CLI skeleton

Status: todo
Blocked by: None
Type: feature

## What to build

From the development machine, `jig health` reaches the service on the Pi and prints JSON. Without a valid token it is refused. The
operation registry, result format, HTTP routes and CLI commands exist, so later tickets only add operations.

- `make check` runs format, lint, `go vet`, tests with the race detector, and the existing script check.
- `make deploy` cross-compiles for arm64, copies to the Pi and starts the service. Ticket 06 replaces this with a real install.
- `make check-pi` exists and runs one test on the Pi.
- `docs/installed-software.md` starts here.

## Acceptance criteria

- [ ] An operation defined once appears in `GET /v1/ops`, as an HTTP route and as a CLI command, with no other code (R29).
- [ ] Every response is an observation or a jig error with a code, a reason and `retryable`, in the spec's format (R26).
- [ ] The CLI prints JSON and uses the plan's exit codes for success, jig error, usage error, unreachable and refused (R28).
- [ ] `jigd token create`, `list` and `revoke` work on the Pi. The token is shown once and stored hashed; a revoked token stops working without a restart (R30, N6).
- [ ] Missing and wrong tokens get the same refusal on every path, including health, documentation and paths that do not exist (R30).
- [ ] The listen address is configurable and defaults to the Ethernet interface only (N5).
- [ ] A secret field never appears in the service's logs (N6).
- [ ] `jig health` works from this machine against the Pi.

## Proof

HTTP API and CLI seams. First red test: a request without a token to an existing and a non-existing path gets the same refusal. On the Pi: the API answers on `eth0` and on no other address.
