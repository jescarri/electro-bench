# Evals

Real tasks with accepted outcomes, run by `sdlc/bin/evals` on every change to `AGENTS.md`, `REVIEW.md`, `.claude/`, `.opencode/` or this folder. Aim for 20 to 50.

Each eval is a folder:

- `prompt.md`: the task, as a user would type it.
- `check`: executable, runs in the eval worktree after the agent finishes, exits 0 on pass.

Every incident fix adds one. `_example/` is a template: its `check` is not executable, so the runner skips it. Copy the folder, write a real check, `chmod +x` it.
