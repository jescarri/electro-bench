# `make check` is the check_command in sdlc/config.yml: it must fail on any problem.
.PHONY: check check-scripts lint test local-mosquitto build deploy check-pi check-browser reference fullrun fullruns soak

PI      ?= jescarri@192.168.2.97
VERSION := $(shell git describe --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
SCRIPTS := $(wildcard sdlc/bin/*) sdlc/hooks/plan-gate $(wildcard sdlc/evals/*/check)
OURS    := $(wildcard deploy/*.sh) test/browser/check.sh test/local-mosquitto.sh $(wildcard test/fullrun/*.sh) $(shell find hardware/auto-reset -name '*.sh')

check: check-scripts lint test

check-scripts:
	@set -e; for f in $(SCRIPTS); do bash -n "$$f"; done
	@shellcheck -x $(OURS)
	@python3 test/fullrun/recordcheck_test.py --quiet
	@python3 test/fullrun/n3check_test.py --quiet
	@python3 sdlc/hooks/pr-base_test.py --quiet
	@printf '%s\n' test/scripts/*_test.py | xargs -P 4 -I{} python3 {} --quiet
	@echo "scripts: ok"

# Covers formatting, go vet and the linters, for normal code and for the tests that run on the Pi.
lint:
	golangci-lint run ./...
	golangci-lint run --build-tags pi ./test/...

# An installed mosquitto comes first; bin/mosquitto is the copy from make local-mosquitto.
test:
	PATH="$$PATH:/usr/sbin:$(CURDIR)/bin/mosquitto" go test -race ./...

# The real broker for the MQTT tests on a machine without mosquitto and without sudo.
local-mosquitto:
	test/local-mosquitto.sh

# The operation reference, from the operations of this build. make check fails when docs/reference.md is out of date.
reference:
	go run ./cmd/jigd reference >docs/reference.md

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/jig ./cmd/jig
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/arm64/jigd ./cmd/jigd

# Install the jig on the Pi, or update it. Safe to repeat: see deploy/install.sh.
deploy: build
	deploy/install.sh $(PI)

# Tests against the real Pi: compiled here, run there as root. They need the bench, so they are not in `check`.
check-pi: deploy
	deploy/check-pi.sh $(PI)

# Headless Chromium on this machine uses the board's pages through the jig's web proxy (ticket 09). Needs the bench.
check-browser: deploy
	test/browser/check.sh $(lastword $(subst @, ,$(PI)))

# Every action on the connected board, through the CLI, with nobody at the bench (ticket 14). Resets and flashes it.
BOARD ?= d1-mini-esp32
fullrun: build
	test/fullrun/fullrun.sh $(BOARD)

# COUNT full runs in a row; it stops at the first that fails (ticket 16).
COUNT ?= 10
fullruns: build
	test/fullrun/repeat.sh $(BOARD) $(COUNT)

# The serial line at 921,600 baud for 10 minutes at a quarter of what the line carries, first with WiFi and MQTT active, then, after
# a rest, with Bluetooth LE active (N3; the two never run at once, R35). GPIO is active in both when the board is
# wired. SOAK_SECONDS=60 for a short one; SOAK_PACE=50 for half the line; SOAK_RADIOS=ble for one phase only.
SOAK_SECONDS ?= 600
SOAK_PACE ?= 25
SOAK_RADIOS ?= wifi ble
SOAK_REST ?= 60
soak: build
	set -e; first=1; for r in $(SOAK_RADIOS); do \
		[ $$first = 1 ] || sleep $(SOAK_REST); first=0; \
		test/fullrun/soak.sh $(BOARD) $(SOAK_SECONDS) $(SOAK_PACE) $$r; \
	done
