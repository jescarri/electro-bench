# 13: Skill and guides

Status: done
Blocked by: 09, 10, 12
Type: feature

## What to build

An agent that has never seen the jig uses the skill and the documentation to flash a project it has not seen and read its boot log.

The operation reference is generated from the registry, and `make check` fails if it is out of date. The skill leaves GPIO out until ticket 15
adds it. Fill in the empty sections of `AGENTS.md` with what the earlier tickets settled.

## Acceptance criteria

- [x] `skills/jig/SKILL.md` covers setup, taking and releasing the jig, the flash and boot log workflow, and telling a jig error from a firmware failure (R32).
- [x] The upload guide covers PlatformIO, ESP-IDF and Arduino (R32).
- [x] The operation reference is generated, and the jig serves it to token holders (R29, R30).
- [x] The bench guide tells Jesus how to install, manage tokens, edit the bench config and free the jig by restarting it.
- [x] A fresh agent with only these files and a token flashes an unseen project and reports its boot log with no help (R32).

## Proof

An eval at `sdlc/evals/jig-flash-unseen/`. Its check reads the run record: the right bundle was flashed and the boot log was read. In `make check`: the generated reference matches the registry.
