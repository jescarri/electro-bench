# Review rules

Read by `sdlc-review`. It reports three axes separately: **Conformance** (this file + the work item), **Code** (correctness and `AGENTS.md` rules: Claude Code's `code-review`, or `sdlc-code-review`), **Security** (Claude Code's `security-review`, or `sdlc-security-review`). Findings are advisory: they never approve or block; the code owner merges.

## Severity

- **important**: wrong behaviour, spec mismatch, missing test for new behaviour, a breach of a Standard below that causes harm.
- **nit**: a Standard breached without harm, naming, small simplifications tooling does not catch.
- Nit cap: 5 per axis.

## Standards

<!-- Judgement-call rules for this codebase, checked on the Conformance axis. Anything mechanical belongs in a linter, hook or check_command, not here. -->

- A part, value or rating in a schematic or parts list that is in neither the spec nor the plan is listed in the MR description as a choice for
  Jesus to confirm. Not listed: important.
- A review finding that is left unfixed, `pre_existing` ones included, is in a file in `sdlc/inbox/` on the same branch, with its place in the code. In the MR description
  alone it is lost after the merge. Missing: important.

## Security exclusions

<!-- Project-specific false-positive rules for the security axis, e.g. "internal admin endpoints sit behind the VPN gateway; do not report missing auth on /internal/*". -->

## Exclusions

- Generated files and lockfiles.
