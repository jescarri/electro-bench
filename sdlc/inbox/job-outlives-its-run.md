# A job that outlives its run can make `job.wait` answer too early

Source: exploration for the spec of `0003-review-leftovers`, 2026-12-29. Found by reading the code, not reproduced.

When a job does not end within the safe state's time limit, its run ends without it. When it ends later, it clears the jig's current job
(`internal/core/jobs.go:195`), also when a job of a new run is current by then. `job.wait` on the new job would then answer `running` at once
instead of waiting.
