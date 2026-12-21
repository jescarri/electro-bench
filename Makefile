# `make check` is the check_command in sdlc/config.yml: it must fail on any problem.
.PHONY: check check-scripts lint test build deploy check-pi check-browser reference

PI      ?= jescarri@192.168.2.97
VERSION := $(shell git describe --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
SCRIPTS := $(wildcard sdlc/bin/*) sdlc/hooks/plan-gate $(wildcard sdlc/evals/*/check)
OURS    := $(wildcard deploy/*.sh) test/browser/check.sh

check: check-scripts lint test

check-scripts:
	@set -e; for f in $(SCRIPTS); do bash -n "$$f"; done
	@shellcheck $(OURS)
	@echo "scripts: ok"

# Covers formatting, go vet and the linters, for normal code and for the tests that run on the Pi.
lint:
	golangci-lint run ./...
	golangci-lint run --build-tags pi ./test/...

test:
	go test -race ./...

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
