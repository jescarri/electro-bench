# Evals

Real tasks with accepted outcomes, run by `sdlc/bin/evals` on every change to `AGENTS.md`, `REVIEW.md`, `.claude/`, `.opencode/`, `skills/jig/`, `docs/upload-guide.md`,
`docs/bench-guide.md`, `docs/reference.md` or this folder. Aim for 20 to 50. There is no CI here: whoever makes such a change runs them, and says in the PR which passed.

Each eval is a folder:

- `prompt.md`: the task, as a user would type it.
- `check`: executable, runs in the eval worktree after the agent finishes, exits 0 on pass.

Every incident fix adds one. `_example/` is a template: its `check` is not executable, so the runner skips it. Copy the folder, write a real check, `chmod +x` it.

## jig-flash-unseen

It needs the bench, ESP-IDF, `JIG_URL` and `JIG_TOKEN`, and flashes the connected board. `sdlc/bin/evals` cannot run it with the default `SDLC_ALLOWED_TOOLS`, which
does not let the agent run `jig` or ESP-IDF. Instead, give `prompt.md` to a fresh agent, write its answer to a file, and run
`EVAL_LOG=<file> sdlc/evals/jig-flash-unseen/check`.
