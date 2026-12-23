# Copyright © 2026 Michael Shields
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# trackage build and lint targets.
#
# Conventions per github.com/shields/right-answers:
#   * Makefile is the entry point for build / test / lint / fmt.
#   * gofumpt formats; golangci-lint v2 lints.
#   * Both tools are pulled in via `go tool` directives in go.mod and
#     invoked through `go tool ...` so a fresh checkout needs nothing
#     beyond a working Go toolchain.

.PHONY: all build test coverage coverage-check lint lint-go lint-mod lint-md fmt fmt-go fmt-md setup hooks run clean

GO ?= go
COVERAGE_FILE ?= coverage.out

all: build

build:
	$(GO) build ./...

test:
	$(GO) test -race ./...

coverage:
	$(GO) test -race -coverprofile=$(COVERAGE_FILE) -covermode=atomic ./...
	@LC_ALL=C awk 'NR>1{t+=$$2;if($$3>0)c+=$$2} \
	  END{printf "Coverage: %.1f%% (%d/%d statements)\n",(t>0?100*c/t:0),c,t}' $(COVERAGE_FILE)

# Enforces 100% statement coverage per right-answers go.md.
coverage-check: coverage
	@LC_ALL=C awk 'NR>1{t+=$$2;if($$3>0)c+=$$2} \
	  END{if(c!=t){print "FAIL: coverage is not 100.0%"; exit 1}}' $(COVERAGE_FILE)

lint: actions-lock-verify-local lint-go lint-mod lint-md

lint-go:
	@diff=$$($(GO) tool gofumpt -d .); \
	  if [ -n "$$diff" ]; then \
	    printf '%s\n\n' "$$diff"; \
	    echo "gofumpt found formatting drift. Run 'make fmt'."; \
	    exit 1; \
	  fi
	$(GO) tool golangci-lint run ./...

# `go mod tidy -diff` prints the needed changes and exits non-zero when
# go.mod/go.sum are not tidy; run `make fmt` to apply them.
lint-mod:
	$(GO) mod tidy -diff

lint-md: bun-install
	$(BUN) fmt --no-script --check '**/*.md'

fmt: fmt-go fmt-md

fmt-go:
	$(GO) tool gofumpt -w .
	$(GO) mod tidy

fmt-md: bun-install
	$(BUN) fmt --no-script '**/*.md'

setup: bun-install

hooks:
	$(GO) tool lefthook install

run:
	$(GO) run ./cmd/trackage $(ARGS)

clean:
	rm -f $(COVERAGE_FILE) trackage
	rm -rf node_modules

.PHONY: actions-lock-install actions-lock actions-lock-verify-local actions-lock-verify

# `gh extension install` leaves an installed extension unchanged, and `--force`
# upgrades an out-of-date one to the latest release, unpinned. Remove it first.
actions-lock-install:
	installed=$$(gh extension list) && \
		if printf '%s\n' "$$installed" | grep -q '^gh actions-lock[[:space:]]'; then gh extension remove actions-lock; fi
	gh extension install github/gh-actions-lock --pin v0.5.1

actions-lock:
	gh actions-lock --no-interactive

actions-lock-verify-local:
	gh actions-lock --verify-local

actions-lock-verify:
	gh actions-lock --verify

# package.json pins Bun as its platform builds. Recipes run this machine's as
# $(BUN) because GNU Make 3.81, which macOS ships, finds a recipe's command on
# the PATH it started with; the scripts that recipes run get the exported PATH.
BUN_BUILD := bun-$(shell uname -sm | LC_ALL=C tr 'A-Z ' 'a-z-' | sed 's/arm64/aarch64/; s/x86_64/x64/')
BUN := $(CURDIR)/node_modules/@oven/$(BUN_BUILD)/bin/bun
BUN_VERSION := $(or $(shell sed -n 's/.*"@oven\/$(BUN_BUILD)":[[:space:]]*"\([^"]*\)".*/\1/p' package.json),none)
export PATH := $(dir $(BUN)):$(PATH)

# Every target that runs Bun depends on bun-install, which runs on every make:
# bun install finds what is out of date and changes nothing otherwise. bun.lock
# is a prerequisite because, with no lockfile, bun install --frozen-lockfile
# installs whatever it resolves and succeeds. CI bootstraps from packageManager,
# so it must equal the pinned version. The install runs the pinned build when it
# is current and otherwise a Bun from outside node_modules, since the build it
# replaces may be broken or too old to read bun.lock. Its report goes to stderr
# so that stdout carries only the output of the targets that depend on it. bun
# install only warns when a download fails and keeps an older build, so the
# version is checked afterwards. The recipe deletes nothing in node_modules,
# since another make's install may be writing the build.
.PHONY: bun-install
bun-install: bun.lock
	@grep -q '"packageManager":[[:space:]]*"bun@$(BUN_VERSION)"' package.json || { echo "package.json must pin @oven/$(BUN_BUILD) and set packageManager to bun@ that version." >&2; exit 1; }
	@if test "$$($(BUN) --version 2>/dev/null)" = "$(BUN_VERSION)"; then $(BUN) install --frozen-lockfile >&2; else PATH='$(subst ','\'',$(subst $(dir $(BUN)):,,$(PATH)))' bun install --frozen-lockfile >&2; fi
	@test "$$($(BUN) --version 2>/dev/null)" = "$(BUN_VERSION)" || { echo "bun install did not install Bun $(BUN_VERSION) at $(BUN). Remove node_modules/@oven/$(BUN_BUILD)/package.json and run make again; if that fails, run bun pm cache rm first." >&2; exit 1; }
