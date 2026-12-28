# Lessons

Post-mortems and retro findings, newest first. Each entry: date, work item or incident, what happened, what changed (AGENTS.md line, check, REVIEW.md rule, eval).

## 2026-12-27, retro of 0002-auto-reset-adapter

Jesus was away and had asked for the retro and its MR, so these were not discussed one by one. Merging the MR accepts them.

Changed:

- **`make check` failed on the workstation without mosquitto.** Five sessions unpacked a copy by hand, and the release went out with 8 MQTT tests
  failing. Now `make local-mosquitto` does it once, and `make test` uses the copy.
- **`sdlc/bin/status` asked to merge build-03 after PRs #19 and #23 were merged**, because the branch still existed. It now ignores merged branches.
  The script comes from the ai-sdlc plugin's templates: the same fix is needed there, or a new bootstrap brings the fault back.
- **Checks written by the agent passed what they should not have**, three times: BSS138 models that did not follow the datasheet, an own definition of
  "EN starts to rise" for N2 (both #17), and a schematic check that missed a short to a serial line (#19). The verifier and the code review caught
  them, after a pass had been reported to Jesus for the first two. `AGENTS.md` line.
- **Parts that Jesus had not agreed to** (resistor type, plug, header, dummy load) were in the parts list of #19 without being named. Jesus noticed, the
  review did not. `REVIEW.md` rule.
- **`gh pr edit` failed without changing the PR**, in #8, #17 and #19. `AGENTS.md` line.
- **Empty or old scope readings** came back several times during tickets 04 and 05. `AGENTS.md` line.

Not changed:

- R2 and N2 were changed during the build (#16, #18): ticket 02 was there to settle them, and it stopped and asked as written.
- Wiring mistakes and the wire caught in the add-on: found by the tests in tickets 04 and 05, before any harm. No agent mistake.
- Measurements left out in tickets 04 and 05: Jesus's decision, recorded in the tickets.
- No eval added: none of these is a task with an outcome that a script can check.
