GO ?= go
BUN ?= bun
SQLC_VERSION ?= v1.30.0
SQLC_FORCE ?= 0
SQLC_STAMP := .vrn/sqlc.sha256
WEB_STAMP := .vrn/web-build.sha256
WEB_DIST := internal/desk/ui/dist
WEB_INSTALL = ($(BUN) install --frozen-lockfile --backend=hardlink || $(BUN) install --frozen-lockfile)
LINT_BASE ?= main
VERSION ?= $(shell v="$$(git describe --tags --dirty 2>/dev/null || true)"; if printf '%s\n' "$$v" | grep -Eq '^v?[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$$'; then printf '%s' "$$v"; else sha="$$(git describe --always --dirty --exclude '*' 2>/dev/null || true)"; if [ -n "$$sha" ]; then printf '0.0.0-dev.%s' "$$sha"; else printf '0.0.0-dev'; fi; fi)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X main.buildVersion=$(VERSION) -X main.buildCommit=$(COMMIT) -X main.buildTime=$(BUILD_TIME)
RELEASE_STRICT_WINDOWS ?= 0
BUNDLE_POSTGRES ?= 1
BUNDLE_LLAMA ?= 1
BUNDLE_PLUGINS ?= 1
OFFICIAL_PLUGINS ?= office research jira telegram trace-import hindsight github confluence secret-scan mail
PLUGIN_BIN_DIR := bin/plugins
export VERNIER_APP_DST ?= /Applications/Vernier.app

include mk/test.mk

.DEFAULT_GOAL := build
.PHONY: build build-core build-plugins build-all test-plugins dogfood sqlc generate-api web-deps web-build macos-app macos-dmg macos-install macos-sync macos-test test test-go test-pages test-web lint lint-diff lint-critical spec-validate arch-check pages pdfs test-pdfs release clean

build: build-core

build-core: web-build
	mkdir -p bin
	$(GO) build -trimpath -o bin/ \
		-ldflags="./cmd/vrn=$(LDFLAGS)" -ldflags="./cmd/vrn-desk=$(LDFLAGS)" \
		./cmd/vrn ./cmd/vrn-agent ./cmd/vrn-desk

build-plugins:
	@set -eu; \
	hash_cmd() { command -v sha256sum >/dev/null 2>&1 && sha256sum "$$@" || shasum -a 256 "$$@"; }; \
	rm -rf "$(PLUGIN_BIN_DIR)"; \
	mkdir -p "$(PLUGIN_BIN_DIR)"; \
	out_dir="$$(cd "$(PLUGIN_BIN_DIR)" && pwd)"; \
	for plugin in $(OFFICIAL_PLUGINS); do \
		mkdir -p "$$out_dir/$$plugin"; \
		(cd "plugins/$$plugin" && $(GO) build -trimpath -ldflags="-s -w" \
			-o "$$out_dir/$$plugin/vrn-plugin-$$plugin" \
			"./cmd/vrn-plugin-$$plugin"); \
		chmod 755 "$$out_dir/$$plugin/vrn-plugin-$$plugin"; \
		cp "plugins/$$plugin/manifest.json" "$$out_dir/$$plugin/manifest.json"; \
		chmod 644 "$$out_dir/$$plugin/manifest.json"; \
	done; \
	(cd "$$out_dir" && \
		find . -type f ! -name SHA256SUMS | sed 's|^\./||' | LC_ALL=C sort | \
		while IFS= read -r f; do \
			[ -n "$$f" ] && hash_cmd "$$f"; \
		done > SHA256SUMS && \
		chmod 644 SHA256SUMS)

build-all: build-core build-plugins

dogfood: build-core $(if $(filter 1,$(BUNDLE_PLUGINS)),build-plugins)
	./bin/vrn setup --install-bin
	./bin/vrn init --git-hooks
	./bin/vrn doctor
	@if [ "$$(uname -s)" = "Darwin" ] && [ -d "$${VERNIER_APP_DST}" ]; then \
		echo "Syncing $${VERNIER_APP_DST} in-place..."; \
		VERSION="$(VERSION)" $(if $(BUILD_NUMBER),BUILD_NUMBER="$(BUILD_NUMBER)" )BUNDLE_PLUGINS=$(BUNDLE_PLUGINS) OFFICIAL_PLUGINS="$(OFFICIAL_PLUGINS)" bash macos/sync-app.sh --skip-build --no-launch; \
	fi

sqlc:
	@set -eu; \
	hash_cmd() { command -v sha256sum >/dev/null 2>&1 && sha256sum "$$@" || shasum -a 256 "$$@"; }; \
	current_hash="$$( { printf 'sqlc=%s\n' "$(SQLC_VERSION)"; \
		LC_ALL=C hash_cmd sqlc.yaml internal/desk/sql/schema/*.sql \
			internal/desk/sql/migrations/*.sql internal/desk/sql/migrations/extra/*.sql internal/desk/sql/queries/*.sql; \
	} | hash_cmd | awk '{print $$1}' )"; \
	if [ "$(SQLC_FORCE)" != "1" ] && [ -f "$(SQLC_STAMP)" ] && \
		[ -f internal/desk/dbgen/db.go ] && \
		[ -f internal/desk/dbgen/crashdb/db.go ] && \
		[ -f internal/desk/dbgen/metricsdb/db.go ] && \
		[ "$$(cat "$(SQLC_STAMP)")" = "$$current_hash" ]; then \
		echo "sqlc: inputs unchanged (skipping; set SQLC_FORCE=1 to regenerate)"; \
		exit 0; \
	fi; \
	sqlc_bin=""; \
	for cand in "$$(command -v sqlc 2>/dev/null || true)" "$$($(GO) env GOPATH)/bin/sqlc"; do \
		if [ -n "$$cand" ] && [ -x "$$cand" ] && [ "$$("$$cand" version 2>/dev/null)" = "$(SQLC_VERSION)" ]; then \
			sqlc_bin="$$cand"; \
			break; \
		fi; \
	done; \
	if [ -n "$$sqlc_bin" ]; then \
		"$$sqlc_bin" generate; \
	else \
		$(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) generate; \
	fi; \
	mkdir -p "$$(dirname "$(SQLC_STAMP)")"; \
	printf '%s\n' "$$current_hash" > "$(SQLC_STAMP)"

OAPI_CODEGEN_VERSION ?= v2.9.0
.PHONY: generate-go-client

generate-go-client:
	@set -eu; \
	mkdir -p internal/agentcli/deskclient/oapigen; \
	oapi_bin=""; \
	for cand in "$$(command -v oapi-codegen 2>/dev/null || true)" "$$($(GO) env GOPATH)/bin/oapi-codegen"; do \
		if [ -n "$$cand" ] && [ -x "$$cand" ] && "$$cand" -version 2>/dev/null | grep -Fq "$(OAPI_CODEGEN_VERSION)"; then \
			oapi_bin="$$cand"; \
			break; \
		fi; \
	done; \
	if [ -n "$$oapi_bin" ]; then \
		"$$oapi_bin" -config internal/agentcli/deskclient/oapi_codegen.yaml web/openapi.json; \
	else \
		$(GO) run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION) -config internal/agentcli/deskclient/oapi_codegen.yaml web/openapi.json; \
	fi

generate-api:
	$(GO) run -mod=readonly scripts/gen_openapi.go -out web/openapi.json
	cd web && $(BUN) install --frozen-lockfile --ignore-scripts && $(BUN) ./node_modules/.bin/orval --config orval.config.ts
	$(MAKE) generate-go-client

# A branch switch can leave node_modules/.bin present with an older dependency set.
web-deps:
	cd web && $(WEB_INSTALL)

# Serialize Vite's writes to the shared output directory across make invocations.
web-build: SHELL := /bin/bash
web-build:
	@set -euo pipefail; \
	mkdir -p .vrn; \
	exec 9>>.vrn/web-build.lock; \
	python3 -c 'import fcntl; fcntl.flock(9, fcntl.LOCK_EX)'; \
	hash=(shasum -a 256); \
	if command -v sha256sum >/dev/null 2>&1; then hash=(sha256sum); fi; \
	tree_hash() { \
		local dir="$$1"; shift; \
		(cd "$$dir" && find -L . "$$@" -type f -print0 | \
			xargs -0 "$${hash[@]}" | LC_ALL=C sort | "$${hash[@]}" | awk '{print $$1}'); \
	}; \
	bun_version="$$( $(BUN) --version )"; \
	node_version="$$(node --version 2>/dev/null || true)"; \
	inputs="$$(tree_hash web \( -name node_modules -o -path ./dist \) -prune -o)"; \
	input_hash="$$(printf '%s\n' "$$inputs" "$$bun_version" "$$node_version" "$${NODE_ENV:-}" | "$${hash[@]}" | awk '{print $$1}')"; \
	if [[ -f "$(WEB_STAMP)" && -s "$(WEB_DIST)/index.html" && -s "$(WEB_DIST)/app.js" && \
		-x web/node_modules/.bin/vite && -x web/node_modules/.bin/tsc ]]; then \
		output_hash="$$(tree_hash "$(WEB_DIST)")"; \
		if [[ "$$(cat "$(WEB_STAMP)")" == "$$input_hash $$output_hash" ]]; then \
			echo "web-build: inputs and outputs unchanged (skipping)"; \
			exit 0; \
		fi; \
	fi; \
	rm -f "$(WEB_STAMP)"; \
	(cd web && $(WEB_INSTALL) && $(BUN) run build); \
	[[ -s "$(WEB_DIST)/index.html" && -s "$(WEB_DIST)/app.js" ]]; \
	output_hash="$$(tree_hash "$(WEB_DIST)")"; \
	printf '%s %s\n' "$$input_hash" "$$output_hash" > "$(WEB_STAMP)"

macos-app: build-core $(if $(filter 1,$(BUNDLE_PLUGINS)),build-plugins)
	VERSION="$(VERSION)" $(if $(BUILD_NUMBER),BUILD_NUMBER="$(BUILD_NUMBER)" )BUNDLE_POSTGRES=$(BUNDLE_POSTGRES) BUNDLE_LLAMA=$(BUNDLE_LLAMA) BUNDLE_PLUGINS=$(BUNDLE_PLUGINS) OFFICIAL_PLUGINS="$(OFFICIAL_PLUGINS)" bash macos/build-app.sh

macos-dmg: macos-app
	VERSION="$(VERSION)" $(if $(BUILD_NUMBER),BUILD_NUMBER="$(BUILD_NUMBER)" )bash macos/build-dmg.sh

macos-install: macos-app
	bash macos/install-app.sh

macos-sync:
	VERSION="$(VERSION)" $(if $(BUILD_NUMBER),BUILD_NUMBER="$(BUILD_NUMBER)" )BUNDLE_LLAMA=$(BUNDLE_LLAMA) BUNDLE_PLUGINS=$(BUNDLE_PLUGINS) OFFICIAL_PLUGINS="$(OFFICIAL_PLUGINS)" bash macos/sync-app.sh

macos-test:
	bash macos/scripts/run-tests.sh && bash macos/scripts/test-extensions.sh && bash macos/scripts/test-sync-extensions.sh && bash macos/scripts/test-install-app.sh

test-plugins:
	@set -eu; \
	for mod in pkg/pluginapi $(addprefix plugins/,$(OFFICIAL_PLUGINS)); do \
		(cd "$$mod" && $(GO) vet ./... && $(GO) test -race ./...); \
	done

test-go:
	$(GO) vet ./...
	GO="$(GO)" bash scripts/test-go.sh -race -timeout 25m ./...

test-pages:
	$(GO) vet -tags pagesgen ./scripts/...
	$(GO) test -race -tags pagesgen ./scripts/...

test-web: web-deps
	cd web && ./node_modules/.bin/tsc --noEmit && $(BUN) test && $(BUN) run build

test: test-go test-plugins test-pages test-web

LINT_EXEC = set -eu; \
	lint_bin=""; \
	for cand in "$$(command -v golangci-lint 2>/dev/null || true)" "$$($(GO) env GOPATH)/bin/golangci-lint"; do \
		if [ -n "$$cand" ] && [ -x "$$cand" ]; then \
			lint_bin="$$cand"; \
			break; \
		fi; \
	done; \
	if [ -z "$$lint_bin" ]; then \
		echo "golangci-lint not found on PATH (install: brew install golangci-lint)" >&2; \
		exit 1; \
	fi; \
	"$$lint_bin"

lint:
	@$(LINT_EXEC) run ./...

lint-diff:
	@$(LINT_EXEC) run --new-from-rev="$(LINT_BASE)" ./...

lint-critical:
	@$(LINT_EXEC) run --enable-only=bodyclose,errcheck,ineffassign ./...

spec-validate:
	$(GO) run ./cmd/vrn agent spec validate

arch-check:
	$(GO) run ./cmd/vrn agent arch check -reflexion -strict
	$(GO) run ./cmd/vrn agent arch check -erosion

pages:
	$(GO) run -tags pagesgen ./scripts/gen_pages.go -format vitepress -out docs-site/content -sidebar docs-site/.vitepress/generated-sidebar.json
	cd docs-site && $(BUN) install --frozen-lockfile && $(BUN) run build && touch .vitepress/dist/.nojekyll

pdfs:
	python3 docs/print/build_atlas.py
	uv run --with reportlab --with pillow python3 docs/print/work_context.py
	uv run --with reportlab python3 docs/print/data_model.py
	uv run --with reportlab python3 docs/print/atlas.py
	uv run --with pillow python3 docs/print/presentation.py

test-pdfs:
	python3 docs/print/check_guides.py

release: web-build
	bash scripts/release-artifacts.sh build "$(VERSION)" "$(GO)" "$(LDFLAGS)" "$(RELEASE_STRICT_WINDOWS)"

clean:
	rm -rf bin dist macos/build internal/desk/ui/dist docs-site/content docs-site/.vitepress/cache docs-site/.vitepress/dist docs-site/.vitepress/generated-sidebar.json
