GO ?= go
BUN ?= bun
SQLC_VERSION ?= v1.29.0
SQLC_FORCE ?= 0
SQLC_STAMP := .vrn/sqlc.sha256
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X main.buildVersion=$(VERSION) -X main.buildCommit=$(COMMIT) -X main.buildTime=$(BUILD_TIME)
RELEASE_STRICT_WINDOWS ?= 0
BUNDLE_POSTGRES ?= 1
BUNDLE_LLAMA ?= 1

include mk/test.mk

.DEFAULT_GOAL := build
.PHONY: build dogfood sqlc generate-api web-build macos-app macos-dmg macos-install macos-sync test test-go test-pages test-web lint spec-validate arch-check pages pdfs test-pdfs release clean

build: web-build
	mkdir -p bin
	$(GO) build -trimpath -ldflags="$(LDFLAGS)" -o bin/vrn ./cmd/vrn
	$(GO) build -trimpath -ldflags="$(LDFLAGS)" -o bin/vrn-agent ./cmd/vrn-agent
	$(GO) build -trimpath -ldflags="$(LDFLAGS)" -o bin/vrn-desk ./cmd/vrn-desk

dogfood: build
	./bin/vrn setup --install-bin
	./bin/vrn init --git-hooks
	./bin/vrn doctor
	@if [ "$$(uname -s)" = "Darwin" ] && [ -d "/Applications/Vernier.app/Contents/MacOS" ]; then \
		echo "Syncing /Applications/Vernier.app in-place..."; \
		bash macos/sync-app.sh --skip-build --no-launch; \
	fi

sqlc:
	@set -eu; \
	hash_cmd() { command -v sha256sum >/dev/null 2>&1 && sha256sum "$$@" || shasum -a 256 "$$@"; }; \
	current_hash="$$( { printf 'sqlc=%s\n' "$(SQLC_VERSION)"; \
		LC_ALL=C hash_cmd sqlc.yaml experiments/data-model/schema.sql internal/desk/tables.sql internal/desk/extensions.sql \
			internal/desk/sql/migrations/*.sql internal/desk/sql/queries/*.sql; \
	} | hash_cmd | awk '{print $$1}' )"; \
	if [ "$(SQLC_FORCE)" != "1" ] && [ -f "$(SQLC_STAMP)" ] && [ -f internal/desk/dbgen/db.go ] && [ "$$(cat "$(SQLC_STAMP)")" = "$$current_hash" ]; then \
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

generate-api:
	$(GO) run -mod=readonly scripts/gen_openapi.go -out web/openapi.json
	cd web && $(BUN) install --frozen-lockfile --ignore-scripts && $(BUN) ./node_modules/.bin/orval --config orval.config.ts

web-build:
	cd web && ([ -d node_modules/.bin ] || $(BUN) install --frozen-lockfile --backend=hardlink || $(BUN) install --frozen-lockfile) && $(BUN) run build

macos-app: web-build build
	BUNDLE_POSTGRES=$(BUNDLE_POSTGRES) BUNDLE_LLAMA=$(BUNDLE_LLAMA) bash macos/build-app.sh

macos-dmg: macos-app
	VERSION=$(VERSION) bash macos/build-dmg.sh

macos-install: macos-app
	bash macos/install-app.sh

macos-sync:
	BUNDLE_LLAMA=$(BUNDLE_LLAMA) bash macos/sync-app.sh

test-go:
	$(GO) vet ./...
	$(GO) test -race -timeout 25m ./...

test-pages:
	$(GO) vet -tags pagesgen ./scripts/...
	$(GO) test -race -tags pagesgen ./scripts/...

test-web:
	cd web && ([ -d node_modules/.bin ] || $(BUN) install --frozen-lockfile --backend=hardlink || $(BUN) install --frozen-lockfile) && ./node_modules/.bin/tsc --noEmit && $(BUN) test && $(BUN) run build

test: test-go test-pages test-web

lint:
	@set -eu; \
	lint_bin=""; \
	for cand in "$$(command -v golangci-lint 2>/dev/null || true)" "$$($(GO) env GOPATH)/bin/golangci-lint"; do \
		if [ -n "$$cand" ] && [ -x "$$cand" ]; then \
			lint_bin="$$cand"; \
			break; \
		fi; \
	done; \
	if [ -n "$$lint_bin" ]; then \
		"$$lint_bin" run ./...; \
	else \
		echo "golangci-lint not found on PATH (install: brew install golangci-lint)" >&2; \
		exit 1; \
	fi

spec-validate:
	$(GO) run ./cmd/vrn agent spec validate

arch-check:
	$(GO) run ./cmd/vrn agent arch check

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
	rm -rf dist/$(VERSION)
	mkdir -p dist/$(VERSION)
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(VERSION)/vrn-darwin-arm64 ./cmd/vrn
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(VERSION)/vrn-darwin-amd64 ./cmd/vrn
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(VERSION)/vrn-linux-amd64 ./cmd/vrn
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(VERSION)/vrn-linux-arm64 ./cmd/vrn
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(VERSION)/vrn-desk-darwin-arm64 ./cmd/vrn-desk
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(VERSION)/vrn-desk-darwin-amd64 ./cmd/vrn-desk
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(VERSION)/vrn-desk-linux-amd64 ./cmd/vrn-desk
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(VERSION)/vrn-desk-linux-arm64 ./cmd/vrn-desk
	@for arch in amd64 arm64; do \
		for pair in "vrn:./cmd/vrn" "vrn-desk:./cmd/vrn-desk"; do \
			name="$${pair%%:*}"; pkg="$${pair#*:}"; \
			out="dist/$(VERSION)/$${name}-windows-$${arch}.exe"; \
			if ! CGO_ENABLED=0 GOOS=windows GOARCH="$$arch" $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o "$$out" "$$pkg"; then \
				rm -f "$$out"; \
				if [ "$(RELEASE_STRICT_WINDOWS)" = "1" ]; then \
					echo "error: failed to build $$out" >&2; exit 1; \
				fi; \
				echo "warn: skipped $$out (set RELEASE_STRICT_WINDOWS=1 to fail on Windows syscall incompatibilities)" >&2; \
			fi; \
		done; \
	done
	cp LICENSE dist/$(VERSION)/LICENSE
	cp scripts/install.sh dist/$(VERSION)/install.sh
	cp scripts/install.ps1 dist/$(VERSION)/install.ps1
	chmod +x dist/$(VERSION)/install.sh
	cd dist/$(VERSION) && (command -v sha256sum >/dev/null 2>&1 && sha256sum vrn-* > checksums.txt || shasum -a 256 vrn-* > checksums.txt)

clean:
	rm -rf bin dist _site macos/build internal/desk/ui/dist docs-site/content docs-site/.vitepress/cache docs-site/.vitepress/dist docs-site/.vitepress/generated-sidebar.json
