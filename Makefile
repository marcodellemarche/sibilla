# Pinned tool versions and the shellcheck checksums, written here and nowhere else.
# A new shellcheck version needs the SHA-256 of both its linux.x86_64 and its
# linux.aarch64 archive.
SHELLCHECK_VERSION := 0.11.0
SHELLCHECK_SHA256_X86_64 := 8c3be12b05d5c177a04c29e3c78ce89ac86f1595681cab149b65b97c4e227198
SHELLCHECK_SHA256_AARCH64 := 12b331c1d2db6b9eb13cfca64306b1b157a86eb69db83023e261eaa7e7c14588
STATICCHECK_VERSION := v0.8.2

GO ?= go
NPM ?= npm
CACHE ?= $(CURDIR)/.cache
TOOLS := $(CACHE)/bin

# The host's architecture in the names the upstream releases use, so the cache
# path below never holds a binary of another architecture.
HOST_MACHINE := $(shell uname -m)
ifeq ($(HOST_MACHINE),x86_64)
HOST_ARCH := amd64
else ifeq ($(HOST_MACHINE),aarch64)
HOST_ARCH := arm64
else
$(error unsupported architecture $(HOST_MACHINE): shellcheck is downloaded for x86_64 and aarch64 only)
endif

ifeq ($(HOST_ARCH),amd64)
SHELLCHECK_SUFFIX := linux.x86_64
SHELLCHECK_SHA256 := $(SHELLCHECK_SHA256_X86_64)
else
SHELLCHECK_SUFFIX := linux.aarch64
SHELLCHECK_SHA256 := $(SHELLCHECK_SHA256_AARCH64)
endif

SHELLCHECK := $(CACHE)/shellcheck-$(SHELLCHECK_VERSION)-$(SHELLCHECK_SUFFIX)/shellcheck
E2E_DIR := $(CURDIR)/e2e
CONSOLE_WEB_DIR := $(CURDIR)/cmd/sibilla-console/web

# Installs the suite's dependencies from the lockfile when they are missing or
# older than it. npm ci also removes what the lockfile does not list.
E2E_DEPS = (cd "$(E2E_DIR)" && { { [ -x node_modules/.bin/tsc ] && [ node_modules/.package-lock.json -nt package-lock.json ]; } || $(NPM) ci --no-fund --no-audit; })

# The console application's dependencies, installed from its own lockfile when
# they are missing or older than it.
CONSOLE_WEB_DEPS = (cd "$(CONSOLE_WEB_DIR)" && { { [ -x node_modules/.bin/tsc ] && [ node_modules/.package-lock.json -nt package-lock.json ]; } || $(NPM) ci --no-fund --no-audit; })

# Sources the checks look at: the root module and the scripts. spikes/ and
# .worktrees/ are throwaway and have their own modules.
PRUNE := \( -name .git -o -name .cache -o -name node_modules -o -name spikes -o -name .worktrees \) -prune
GO_SOURCES := find . $(PRUNE) -o -name '*.go' -print | sort
SHELL_SOURCES := { find . $(PRUNE) -o -name '*.sh' -print; echo ./scripts/sibilla-upgrade; } | sort

SHELL := /usr/bin/env bash

.DEFAULT_GOAL := check
.PHONY: check check-selftest install-test upgrade-test rebuild-test release console-web console-dev demo demo-test env-up env-status env-project-create env-project-delete env-smoke env-api env-console env-bootstrap mcp platform-smoke env-down e2e e2e-core e2e-deps engine-test mail-samples cli dist vm-up vm-install vm-smoke vm-status vm-down vm-kubeconfig vm-e2e box-up box-install box-status box-down box-kubeconfig box-shell box-e2e

# Every step runs even when an earlier one fails. Each step prints a header,
# then its own tool output, and the run ends with one PASS or FAIL line per step.
check:
	@results=$$(mktemp); \
	trap 'rm -f "$$results"' EXIT; \
	failed=0; \
	record() { \
		if [ "$$2" -eq 0 ]; then line="PASS $$1"; else line="FAIL $$1"; failed=1; fi; \
		printf '%s\n' "$$line" >> "$$results"; \
	}; \
	printf '==> gofmt\n'; \
	unformatted=$$($(GO_SOURCES) | xargs -r gofmt -l); \
	if [ -n "$$unformatted" ]; then printf '%s\n' "$$unformatted"; fi; \
	[ -z "$$unformatted" ]; record gofmt $$?; \
	printf '\n==> go vet\n'; \
	$(GO) vet ./...; record 'go vet' $$?; \
	printf '\n==> staticcheck\n'; \
	if [ ! -x "$(TOOLS)/staticcheck" ]; then \
		mkdir -p "$(TOOLS)" && GOBIN="$(TOOLS)" $(GO) install honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION); \
	fi; \
	staticcheck_rc=1; \
	if [ -x "$(TOOLS)/staticcheck" ]; then \
		staticcheck_rc=0; \
		"$(TOOLS)/staticcheck" ./... || staticcheck_rc=1; \
	fi; \
	record staticcheck $$staticcheck_rc; \
	printf '\n==> shellcheck\n'; \
	if [ ! -x "$(SHELLCHECK)" ]; then \
		scripts/fetch-shellcheck.sh $(SHELLCHECK_VERSION) $(SHELLCHECK_SUFFIX) $(SHELLCHECK_SHA256) "$(CACHE)"; \
	fi; \
	shellcheck_rc=1; \
	if [ -x "$(SHELLCHECK)" ]; then \
		shellcheck_rc=0; \
		for script in $$($(SHELL_SOURCES)); do "$(SHELLCHECK)" "$$script" || shellcheck_rc=1; done; \
	fi; \
	record shellcheck $$shellcheck_rc; \
	printf '\n==> install preflight\n'; \
	install_rc=1; \
	if scripts/install-test.sh; then install_rc=0; fi; \
	record 'install preflight' $$install_rc; \
	printf '\n==> go test\n'; \
	$(GO) test ./...; record 'go test' $$?; \
	printf '\n==> e2e typecheck\n'; \
	e2e_rc=1; \
	if $(E2E_DEPS); then \
		e2e_rc=0; \
		(cd "$(E2E_DIR)" && node_modules/.bin/tsc --noEmit) || e2e_rc=1; \
	fi; \
	record 'e2e typecheck' $$e2e_rc; \
	printf '\n==> design tokens\n'; \
	node docs/design/check.mjs; record 'design tokens' $$?; \
	printf '\n==> console web\n'; \
	console_web_rc=1; \
	if $(CONSOLE_WEB_DEPS); then \
		console_web_rc=0; \
		(cd "$(CONSOLE_WEB_DIR)" && $(NPM) --silent run typecheck && $(NPM) --silent test && $(NPM) --silent run build) || console_web_rc=1; \
	fi; \
	record 'console web' $$console_web_rc; \
	printf '\n==> summary\n'; \
	cat "$$results"; \
	[ "$$failed" -eq 0 ]

check-selftest:
	@scripts/check-selftest.sh

# The install's preflight, without root and without a server. make check runs it
# too; this target is for running it alone while working on install.sh.
install-test:
	@scripts/install-test.sh

# The upgrade of a server that has been running: the box installs the bundle of an
# older commit, a project is filled with everything a project has, then this
# tree's bundle upgrades it. Everything is still there and works, and a request
# loop says the site and the REST API never stopped answering.
upgrade-test:
	@scripts/upgrade-test.sh

# The box wiped and rebuilt from the bucket and the private key, by the procedure
# in docs/install.md: the project comes back on the same ref with the same keys.
rebuild-test:
	@scripts/rebuild-test.sh

# The application of the console, built on its own: the type check, the unit
# tests and the build, which is what `make check` runs as its last step.
console-web:
	@$(CONSOLE_WEB_DEPS)
	@cd "$(CONSOLE_WEB_DIR)" && $(NPM) run typecheck && $(NPM) test && $(NPM) run build

# Vite against a running environment's console: the pages are served by Vite and
# every call it makes is passed on to the console that is up.
console-dev:
	@$(CONSOLE_WEB_DEPS)
	@cd "$(CONSOLE_WEB_DIR)" && $(NPM) run dev

# The tour: the console built against a made-up platform that lives in the page,
# as static files in dist/demo/ for the path DEMO_BASE (default /sibilla/), on a
# host that serves 404.html for an unknown address. No server is needed.
demo:
	@$(CONSOLE_WEB_DEPS)
	@cd "$(CONSOLE_WEB_DIR)" && $(NPM) run build:demo

# The tour in Chromium at 390 and 1440 px, served as plain files under DEMO_BASE.
# It builds the tour itself and needs no environment. Playwright reads where its
# browsers are when it loads, so the path is set before the test starts.
demo-test:
	@$(E2E_DEPS)
	@$(CONSOLE_WEB_DEPS)
	@cd "$(E2E_DIR)" && PLAYWRIGHT_BROWSERS_PATH="$(CACHE)/ms-playwright" node --test --test-reporter=spec demo/console-demo.test.ts

env-up:
	@scripts/env.sh up

env-status:
	@scripts/env.sh status

env-project-create:
	@scripts/env.sh project-create NAME=$(NAME)

env-project-delete:
	@scripts/env.sh project-delete NAME=$(NAME)

env-smoke:
	@scripts/env-smoke.sh

env-api:
	@scripts/env.sh api

env-console:
	@scripts/env.sh console

env-bootstrap:
	@scripts/env.sh bootstrap EMAIL=$(EMAIL) ORG_SLUG=$(ORG_SLUG) ORG_NAME=$(ORG_NAME) PASSWORD=$(PASSWORD)

# The pinned MCP server on stdio against the local environment, for a person to
# try with an MCP client of their own. NAME=<ref> scopes it to a project, and
# FEATURES=<groups> picks its tool groups.
mcp:
	@scripts/env.sh mcp NAME=$(NAME) FEATURES=$(FEATURES)

platform-smoke:
	@scripts/platform-smoke.sh

env-down:
	@scripts/env.sh down

e2e-deps:
	@$(E2E_DEPS)

# The Studio frame test drives Playwright's Chromium, which the first run
# downloads into .cache/ms-playwright; run.ts does it, so a clone needs only
# npm and the network once.
e2e:
	@$(MAKE) --no-print-directory env-up
	@$(E2E_DEPS)
	@cd "$(E2E_DIR)" && node run.ts

# The files that run on the suite's one project only, as the gate before a
# merge: the ones that bring up projects of their own run with make e2e.
e2e-core:
	@$(MAKE) --no-print-directory env-up
	@$(E2E_DEPS)
	@cd "$(E2E_DIR)" && SIBILLA_E2E_CORE=1 node run.ts

# The engine's integration test needs a cluster: it creates a real project, so
# it is not part of make check and it brings the environment up itself.
engine-test:
	@$(MAKE) --no-print-directory env-up
	@$(GO) test -tags engine -count=1 -v -timeout 25m ./internal/engine/

# The platform's default auth mails, rendered with sample data, one HTML file
# per mail to open in a browser.
MAIL_SAMPLES_DIR ?= /tmp/sibilla-mail-samples
mail-samples:
	@SIBILLA_MAIL_SAMPLES="$(MAIL_SAMPLES_DIR)" $(GO) test -count=1 -run '^TestWriteMailSamples$$' ./internal/engine/
	@ls "$(MAIL_SAMPLES_DIR)"

# The sibilla CLI of this host, in .cache/bin/sibilla. make dist builds the four
# platforms into the bundle, so a laptop has one too.
cli:
	@scripts/cli.sh

# The bundle a fresh server installs from, and the throwaway VM that plays the
# fresh server. The bundle is this host's architecture unless ARCH says so; the
# VM's 5432 is the local environment's port too, so never run both.
dist:
	@scripts/dist.sh

# Builds both bundles of the HEAD tagged VERSION, signs their checksums and
# publishes them as a GitHub release; RELEASE_DRY_RUN=1 stops before publishing.
release:
	@scripts/release.sh "$(VERSION)"

vm-up:
	@scripts/vm.sh up

vm-install:
	@scripts/vm.sh install

vm-smoke:
	@scripts/vm-smoke.sh

vm-status:
	@scripts/vm.sh status

vm-down:
	@scripts/vm.sh down

vm-kubeconfig:
	@scripts/vm.sh kubeconfig

# The whole suite against the server the bundle installs on the VM: the bundle,
# the VM, the install, then the suite with SIBILLA_E2E_TARGET=vm. The VM goes
# away at the end, also when the suite fails; VM_KEEP=1 keeps it.
vm-e2e:
	@scripts/vm-e2e.sh

# The same fresh server in a container, for a machine with no KVM or too loaded
# for a VM. It publishes the VM's ports and installs the same bundle, so
# SIBILLA_E2E_TARGET=vm reaches either.
box-up:
	@scripts/box.sh up

# BOX_BUNDLE=<file> installs that archive instead of the newest bundle of this
# host's architecture, which is what an upgrade of an old install needs.
box-install:
	@scripts/box.sh install $(BOX_BUNDLE)

box-status:
	@scripts/box.sh status

box-down:
	@scripts/box.sh down

box-kubeconfig:
	@scripts/box.sh kubeconfig

box-shell:
	@scripts/box.sh shell

# The whole suite against the server the bundle installs in the box: the bundle,
# the box, the install, then the suite with SIBILLA_E2E_TARGET=vm. The box goes
# away at the end, also when the suite fails; BOX_KEEP=1 keeps it.
box-e2e:
	@scripts/box-e2e.sh
