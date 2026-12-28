# AI-native SDLC: how this repo works

Every stage commits one artifact to a branch, opens one merge request, and a human merges it. **A merge to `main` is acceptance of that stage.** Closing the MR unmerged is rejection. `sdlc/bin/status` reads the default branch and tells you where every work item stands and what to run next.

## Stages

| # | Stage | Command | Artifact | Branch | Gate (merges) |
| - | ----- | ------- | -------- | ------ | ------------- |
| 0 | Bootstrap | `/sdlc` | this directory | `sdlc/bootstrap` | repo owner |
| 1 | Intent | `/sdlc-intent <idea or inbox file>` | `work/<id>/intent.md` | `sdlc/<id>/intent` | jescarri |
| 2 | Spec | `/sdlc-spec <id>` | `work/<id>/spec.md` | `sdlc/<id>/spec` | jescarri |
| 3 | Plan | `/sdlc-plan <id>` | `work/<id>/plan.md`, `work/<id>/tickets/NN-*.md` | `sdlc/<id>/plan` | jescarri |
| 4 | Build | `/sdlc-build <id> <NN>` | code, tests, ticket `Status: done` | `sdlc/<id>/build-NN` | jescarri |
| 5 | Release | `/sdlc-release <id>` | `work/<id>/release.md` | `sdlc/<id>/release` | jescarri |
| 6 | Maintain | `/sdlc-incident <alert>`, `/sdlc-retro <id>` | new intent, eval, `lessons.md`, `AGENTS.md` | `sdlc/<id>/intent`, `sdlc/retro-*` | service owner |

High-risk work (`Risk: high` in `spec.md`) also needs a tech lead's approval on the spec and plan MRs.

Run `/sdlc` at any time: it prints the status table and the single next command.

## Layout

```
sdlc/
  config.yml        settings read by skills and scripts
  PROCESS.md        this file
  inbox/            raw ideas and bug reports, one file each, not yet intents
  work/<id>/        one folder per work item: intent, spec, plan, tickets, release
  adr/              architecture decision records
  evals/<name>/     prompt.md + check: real tasks with known-good outcomes
  lessons.md        post-mortems and retro findings
  bin/              status, agent (CI wrapper), evals, install-harness
  hooks/plan-gate   blocks code edits until the plan is accepted
```

Work item ids are `NNNN-slug` (`0007-login-rate-limit`). `sdlc/bin/status --next-id <slug>` allocates one.

## Ticket file fields

Each ticket in `work/<id>/tickets/NN-slug.md` carries, near the top:

```
Status: todo | done
Blocked by: None | 01, 03
Type: feature | bug | refactor
```

A ticket is **ready** when it is `todo` and every ticket it lists is `done` on `main`. A ticket is **in progress** while a `sdlc/<id>/build-NN` branch has commits that are not on `main`. The build MR flips it to `done`.

## Gate hand-off

Every stage skill ends with this block, filled in. Nothing is pushed or opened without your yes.

```
✅ <Stage> ready: sdlc/work/<id>/<artifact>  (committed on sdlc/<id>/<stage>)

Next:
1. Read the artifact. Ask for changes here, or accept it as is.
2. Push and open the MR:   <push command>   then   <MR command>
3. Gate: <role> merges the MR = accepted. Closing it = rejected.
4. After the merge: /clear, then /sdlc   (expected next: <next command>)
```

MR commands by `mr_cli` in `config.yml`:

- `glab`: `glab mr create --source-branch <branch> --target-branch main --title "<title>" --description-file <file> --yes`
- `gh`: `gh pr create --head <branch> --base main --title "<title>" --body-file <file>`
- `tea`: `tea pr create --head <branch> --base main --title "<title>" --description "<text>"`
- `none`: `git switch main && git merge --no-ff <branch>` (solo; the merge commit is the acceptance)

## Context rules

The artifact on the default branch is the primary source between stages, so a gate is the natural place to clear.

| Boundary | Move | Why |
| -------- | ---- | --- |
| Any stage MR opened | `/clear` | The gate is async; the next stage reads the merged artifact, not this conversation |
| Intent grilling to writing `intent.md` | continue | The writing needs the answers verbatim |
| Plan grilling to `plan.md` to tickets | continue | Tickets must build on the same reasoning as the plan |
| Ticket to ticket in build | `/clear` | Each ticket needs only its ticket, the plan and the spec |
| Verification, review, codebase exploration | subagent | Fresh context, verdict not shaped by the implementer's assumptions |
| Moving work to another harness, machine or person | handoff note | Portability |
| Window filling up inside a stage | `/compact <what the next phase needs>` at the next phase boundary | Last resort; it flattens decisions |

## Rules

- Nothing is implemented without an accepted plan (enforced by `sdlc/hooks/plan-gate` in Claude Code).
- When implementation departs from `plan.md`, update `plan.md` in the same commit.
- Bug fixes commit the failing test first; the fix commit leaves that test unchanged.
- Agents never push to `main`. All agent writes arrive as MRs.
- When an agent makes the same mistake twice, `/sdlc-retro` adds it to `AGENTS.md`.
- Every incident fix adds an eval under `sdlc/evals/`.
