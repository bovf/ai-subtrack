SHELL := /usr/bin/env bash
.PHONY: build test lint run-cli run-watch sync lint-noctalia clean check

GO ?= go
CGO_ENABLED := 0
BIN_DIR := bin

build:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=$(CGO_ENABLED) $(GO) build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/subtrack ./pkgs/subtrack/cmd/subtrack
	CGO_ENABLED=$(CGO_ENABLED) $(GO) build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/subtrackd ./pkgs/subtrack/cmd/subtrackd

test:
	CGO_ENABLED=$(CGO_ENABLED) $(GO) test -v -count=1 ./pkgs/subtrack/...

lint:
	CGO_ENABLED=$(CGO_ENABLED) $(GO) vet ./pkgs/subtrack/...
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./pkgs/subtrack/...; \
	else \
		echo "golangci-lint not found; ran go vet only"; \
	fi

run-cli:
	CGO_ENABLED=$(CGO_ENABLED) $(GO) run ./pkgs/subtrack/cmd/subtrack

run-watch:
	CGO_ENABLED=$(CGO_ENABLED) $(GO) run ./pkgs/subtrack/cmd/subtrack -w

sync:
	CGO_ENABLED=$(CGO_ENABLED) $(GO) run ./pkgs/subtrack/cmd/subtrack sync

lint-noctalia:
	@if command -v noctalia >/dev/null 2>&1; then \
		(cd pkgs/noctalia-subtrack && noctalia plugins lint .); \
	else \
		echo "error: 'noctalia' binary not found in PATH." >&2; \
		echo "Install Noctalia Shell (v5+) via its Nix flake or package and re-run." >&2; \
		exit 1; \
	fi

check: build test lint lint-noctalia

clean:
	rm -rf $(BIN_DIR)
