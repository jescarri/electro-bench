# `make check` is the check_command in sdlc/config.yml: it must fail on any problem.
# Add tests, lint and firmware builds as prerequisites of `check` once they exist.
.PHONY: check check-scripts

SCRIPTS := $(wildcard sdlc/bin/*) sdlc/hooks/plan-gate $(wildcard sdlc/evals/*/check)

check: check-scripts

check-scripts:
	@set -e; for f in $(SCRIPTS); do bash -n "$$f"; done
	@echo "scripts: syntax ok"
