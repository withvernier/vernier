# Run from the repository root with make -f mk/test.mk test-t0 (or test-t1..test-t3).
GO ?= go

.PHONY: test-t0 test-t1 test-desk-short test-t2 test-t3 health

T0_PACKAGES := ./internal/acceptance ./internal/ctx ./internal/desk/riskpath ./internal/security
T1_PACKAGES := $(T0_PACKAGES) ./internal/coordinator ./internal/jira ./internal/langast \
	./internal/rag ./internal/research

# T0: fast unit tests without Git, PostgreSQL, or Bun.
test-t0:
	$(GO) test $(T0_PACKAGES)

# T1: the fast unit suite plus selected component packages.
test-t1:
	$(GO) test $(T1_PACKAGES)

# Fast Desk tests without booting the shared PostgreSQL 17 cluster.
test-desk-short:
	$(GO) test -short ./internal/desk/...

# T2: all Go suites, including Git worktrees and the Desk PostgreSQL harness.
test-t2:
	GO="$(GO)" bash scripts/test-go.sh -timeout 25m ./...

# T3: the full root test suite, including vet, race, Pages and web checks.
test-t3:
	$(MAKE) -f Makefile test GO="$(GO)"

# Resolve the comparison commit once, before running any checks.
health:
	@set -eu; \
	: "$${BASE:?use make health BASE=main}"; \
	base=$$(git rev-parse --verify --quiet --end-of-options "$$BASE^{commit}") || \
		{ echo "Invalid health comparison base: $$BASE" >&2; exit 1; }; \
	$(GO) run ./cmd/vrn agent arch check -reflexion -strict; \
	$(GO) run ./cmd/vrn agent arch check -erosion -base "$$base"
	$(GO) test $(T1_PACKAGES)
