# Lessons

Post-mortems and retro findings, newest first. Each entry: date, work item or incident, what happened, what changed (AGENTS.md line, check, REVIEW.md rule, eval).

## 2026-12-30, retro of 0003-review-leftovers

Decided with Jesus one by one.

Changed:

- **The last fixes were not seen by the security review**, in #33 and again in #37. Those of #37 changed the install's network rollback, the WiFi internet switch and secret headers. A
  second code review then found a secret `Host` header that went along with a redirect to another device. `AGENTS.md` line.
- **`deploy/check-pi.sh` broke a test filter with a `|`**, on 2026-12-21 and 2026-12-30: the Pi's shell read it. The script now quotes each flag, and `test/scripts/check_pi_test.py`
  checks it in `make check`.
- **The fixes of `sdlc/bin/status` never reached the ai-sdlc harness**, although the retro of 0002 and the release note of 0003 said that they had to. They are now in its merge request `ai/ai-sdlc!2`,
  which is still to be merged.

Not changed:

- The deploy command that Claude gave with a `!` in front, while Jesus was in `!` mode already: rejected, too small.
- Flaky tests: some new ones failed now and then during the build and were fixed there. On `main`, all Go tests passed 5 of 5 times on 2026-12-30.
- The `serial.wait` that split a line: the verifier found it, before the PR.

## 2026-12-29, retro of 0001-esp32-jig

Decided with Jesus one by one.

Changed:

- **Review findings were lost.** #7, #10 and #31 listed about 25 faults that they did not fix, only in their descriptions, and nobody read those again. `REVIEW.md` rule:
  they go in `sdlc/inbox/`. The old ones, checked against `main`, are in `sdlc/work/0003-review-leftovers/intent.md`.
- **A flaky test stood for a week**, reported in #14 and #31: `TestWhatTheBoardDoesIsOnTheTimeline` failed 24 of 200 times under load. The cause was in the driver, which
  handled a board's connection, requests and disconnection in goroutines without an order. They are now handled as they arrive; 0 of 200. The first fix, a wait, made new
  ordering faults: the code review found them, the tests did not.
- **#13 was merged into a branch that had been merged already**, and had to be done again as #14. The hook `sdlc/hooks/pr-base` blocks another base than `main`.
- **The eval `jig-flash-unseen` had not run since 2026-12-21**, although the skill had changed, and its check looked at the wrong place in the serial log. Fixed, and
  `sdlc/evals/README.md` now names the skill and its guides as reasons to run it. It passed on 2026-12-29 (`20261229T213816-7557cf06`). The agent found that
  neither the skill nor the upload guide said that an upload needs the hold; now they do.
- **Ticket 18 was added to an open branch and got a code review only.** `AGENTS.md` line. Its missing reviews were done now: security found nothing. Conformance found that
  its 100 connects had run on an earlier version; on the board, 91 of 91 now passed before the time was up. The verifier found one criterion that is not met: ending the run while a link
  is up takes 2 to 3 s, not under 1 s. It is in the inbox.

Not changed:

- N3 and the radio shared by WiFi and Bluetooth: the spec was changed for them, as the process says.
- The flashes that got no data: already in the inbox. Boards with the same USB identity: already in `AGENTS.md`.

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
