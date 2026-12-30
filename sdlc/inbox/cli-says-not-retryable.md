# The CLI says that some errors cannot be retried, while the API says they can

Source: the verifier of `0003-review-leftovers`, 2026-12-30. The fault was there before that work.

`internal/cli/cli.go`, `Run`, does not pass on `retryable` from the API for an error that it prints itself: it is true only for exit code "unreachable". For example,
with a `tokens.json` that the service cannot read, `jig hold status` prints `"retryable":false` for `tokens_unreadable`, and the API answers `true`.
