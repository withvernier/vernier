# Contributing to Vernier

Thank you for your interest in **Vernier** -- a local-first Spec-Driven Development (SDD) harness and Sliding Desk Decision Cockpit for agentic development. This guide covers environment setup, the Vernier development lifecycle, OpenSpec/ADR conventions, OpenAPI/Orval code generation, and mandatory quality gates.

Detailed engineering references live in [`docs/dev/index.md`](docs/dev/index.md).

## Prerequisites

| Tool | Minimum / Recommended Version | Purpose |
| :--- | :--- | :--- |
| **Go** | **1.26.10+** (see [`go.mod`](go.mod)) | Building `vrn`, `vrn-agent`, `vrn-desk`, OpenAPI export, the `pagesgen` portal generator, and running Go tests with `-race`. |
| **PostgreSQL** | **17** (`pg_config`, `initdb`, `pg_ctl` on `PATH`) | Local `vrn-desk` instance database and integration tests (`TestDeskPostgres`). |
| **Bun** | **1.2+** | Building Sliding Desk UI (`web/` on Vite 6 + React 19 + Tailwind v4), TypeScript typecheck, Orval API generation, `bun test`, and building the VitePress portal (`docs-site/`). |
| **Git** | **2.38+** | Worktree isolation, `tree_sha` verification, and contactless 3-way `git merge-tree`. |

> [!TIP]
> On macOS (Homebrew), add PostgreSQL 17 binaries to `PATH`:
> `export PATH="/opt/homebrew/opt/postgresql@17/bin:$PATH"` (Apple Silicon) or `/usr/local/opt/postgresql@17/bin`.

## Build and Verification

```sh
git clone https://github.com/withvernier/vernier.git
cd vernier

# 1. Build binaries: bin/vrn, bin/vrn-agent, and bin/vrn-desk
make build

# 2. Run the full verification suite (Go -race, pagesgen, web tsc + bun test + vite build)
make test

# 3. Rebuild Sliding Desk UI (web/ -> internal/desk/ui/dist/)
make web-build

# 4. Regenerate OpenAPI 3.1 spec and Orval client whenever Go HTTP routes or schemas change
go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api

# 5. Build the GitHub Pages documentation portal (VitePress + Mermaid)
make pages
```

To run the local Desk server during development, use `vrn desk start` or `go run ./cmd/vrn-desk -project -repo .` (see [`docs/dev/development.md`](docs/dev/development.md) for details).

## Working Inside Vernier

Development of this repository follows the same SDD workflow that Vernier enforces:

### 1. Isolated Git Worktrees

Each task runs on a dedicated branch `feat/vrn-N` in an isolated worktree `.worktrees/vrn-N` created from up-to-date `main`:

```sh
git worktree add -b feat/vrn-N .worktrees/vrn-N main
vrn worktree audit
```

Do not develop multiple tasks inside the same worktree, and do not switch the target `main` branch while confirming a merge in Desk.

### 2. Task Lifecycle (`vrn agent`)

Full lifecycle for a plan part `R1..Rk`:

```text
brief -> proposal -> plan -> start -> check-write -> evaluate -> submit -evidence -> A2 review -> A4 merge
```

1. **Orientation (`brief`, `next`, `context`):** inspect the task queue and current context with `--since` cursors.
2. **Proposal (`proposal`):** submit new work for operator decision in Desk.
3. **Plan (`plan`, A2 gate):** define parts `R1..Rk`, verifiable criteria, declared inputs (`-input`), required checks (`-check`), an optional OpenSpec change (`-change <slug>`), and the exact list of allowed write paths (`-path`).
4. **Start (`start`):** open an active `work_run` bound to a specific part, branch, and worktree.
5. **Write control (`check-write`):** before writing any file, the tool or `pre_tool` hook calls `vrn agent check-write` -- the server verifies the path against the approved run scope and checks that the run is not tainted.
6. **Independent evaluation (`evaluate`, A0 gate):** `vrn agent evaluate` executes verification commands inside a temporary read-only detached worktree pinned to exact `tree_sha` and computes `evidence_sha256`.
7. **Submission (`submit -evidence`):** bind the result to an exact `HEAD` commit and scenario evidence. The server verifies the actual Git diff via `gitcheck.CheckDiff`.
8. **Acceptance (A2) and local merge (A4):** the operator reviews and accepts parts in `vrn-desk` and confirms fast-forward or contactless 3-way merge into the target branch.

### 3. Strict Write Scope and the Trailing `/` Rule

- **Files** are listed by exact repo-relative path (for example, `CONTRIBUTING.md`, `docs/go.md`).
- **Directories** MUST include a trailing `/` (for example, `docs/dev/`, `web/src/`, `scripts/pagesgen/`). Without a trailing `/`, a path is treated as an exact file, not a directory prefix.
- Edits outside approved paths are rejected by `pre_tool` / `check-write` and block `submit` during server-side Git diff validation.
- Agents must never modify harness perimeter files (`.agents/hooks.json`, `.codex/hooks.json`, `.codex/rules/vrn.rules`, installed skills) or invoke operator-only commands (`vrn setup`, `vrn init`, `vrn hook`, `vrn backup`, `vrn desk`, `vrn worktree prune`).

### 4. OpenSpec and ADR Conventions

- Core capability specifications live in [`openspec/specs/`](openspec/README.md) (`spec.md` containing `### Requirement:` and `#### Scenario:` entries).
- Proposed specification changes are authored under `openspec/changes/<slug>/`.
- The C4 architecture manifest and code-to-test traces are maintained in [`openspec/architecture.yaml`](openspec/architecture.yaml).
- Architecture decisions are recorded in [`docs/adr/ADR-NNNN-*.md`](docs/adr/README.md) with YAML frontmatter (`status`, `affects_c4`, `capabilities`).
- After modifying specs, ADRs, or traces, always validate the catalog:

```sh
vrn agent spec validate
vrn agent arch trace ADR-0006
vrn agent arch check
```

## Quality Gates and Architectural Budgets

Before submitting a part (and before committing), all relevant checks must pass:

| Check | Command | Pass Criteria / Budget |
| :--- | :--- | :--- |
| **Go unit & integration + race** | `go vet ./... && go test -race ./...` | 0 errors, 0 data races (`TestDeskPostgres` requires `pg_config`). |
| **Critical Go lint** | `make lint-critical` | 0 issues across `bodyclose`, `errcheck`, and `ineffassign`. |
| **Diff-scoped Go lint** | `make lint-diff` | 0 new `golangci-lint` issues introduced relative to `main` (`LINT_BASE`). |
| **Pages generator** | `go vet -tags pagesgen ./scripts/... && go test -race -tags pagesgen ./scripts/...` | 100% PASS, 0 broken links, 0 stale references. |
| **Web UI TypeScript, build & tests** | `cd web && ./node_modules/.bin/tsc --noEmit && bun run build && bun test` | 0 TypeScript errors, clean Vite 6 build into `internal/desk/ui/dist/`, all unit tests passing (including `reality-graph.test.ts`). |
| **12 OKLCH themes & 9-locale i18n parity** | `cd web && bun test test/theme-semantic-harmony.test.ts test/i18n.test.ts test/i18n-parity.test.ts` | WCAG AA+ semantic contrast across all 12 adaptive OKLCH themes and strict 9-locale i18n parity with zero hardcoded `locale === "ru"` branches. |
| **OpenAPI / Orval sync** | `go run scripts/gen_openapi.go -out web/openapi.json && cd web && bun run generate:api` | Whenever Huma v2 routes or schemas change, `web/openapi.json` and `web/src/api/generated/` are regenerated. |
| **Plugins (`pkg/pluginapi` & `plugins/*`)** | `make test-plugins` | 0 errors, 0 data races across out-of-process plugin modules (`ADR-0064`). |
| **OpenSpec & 16 `INV-*` invariants** | `vrn agent spec validate` | `valid: true`, 0 warnings; validates all 8 OpenSpec specs, 66 ADRs, and all 16 `INV-001..INV-016` invariants with filesystem verification of `- Test:` / `- Property:` paths (`ADR-0044`). |
| **C4 Architecture & Reflexion** | `vrn agent arch check -reflexion -strict` | 0 C3 dependency violations; all 122 traces, 26 components, and OpenSpec contracts valid. |
| **Code erosion & dual-contour budget** | `vrn agent arch check -erosion` | **<= 600 lines/file**, **<= 120 lines/function**, **`max_nesting <= 7`** (actual `6`), **`max_cognitive_complexity <= 60`** (actual peak `58`), **<= 15% clone ratio** (6-line window), plus non-blocking dual-contour risk telemetry (`DualContourSummary`, `ADR-0037`). |
| **Diff-scoped AST mutation gate** | `vrn agent evaluate -mutate -mutate-base <base-sha> ...` | Fail-closed Go AST mutation testing strictly on changed diff lines (`dirty_after_eval == false`), included in canonical `EvidenceSHA256` (`ADR-0036`). |
| **AST test protection & escape hatch** | `vrn agent test-guard -base main -worktree` / `vrn agent ask -reason spec_test_conflict` | `findings: []` -- deleting tests, adding `t.Skip*`/`.skip`, or cutting assertions in half is forbidden. When a spec and a test genuinely contradict, use the blameless `vrn agent ask -reason spec_test_conflict` valve (`ADR-0033`). |
| **Doc-gardening audit** | `vrn doctor -garden` | Read-only freshness audit of OpenSpec, ADRs, C4, and docs. |
| **VitePress portal build** | `make pages` | 0 dead links (`ignoreDeadLinks: false`), 0 Vue compiler warnings, `.nojekyll` generated. |

### Mandatory Visual Verification in Headless Chrome (CDP)

Any change to the **Web UI (`web/`)** or **documentation portal (`docs-site/`, `scripts/pagesgen/`, `docs/dev/`)** requires visual verification in headless Chrome via CDP:

1. Build the artifact (`make web-build && make build` for UI, or `make pages` for the docs portal).
2. Start a local server on a temporary port (for example, `127.0.0.1:18803`) and capture screenshots of key screens across **light and dark adaptive OKLCH themes** (12 themes total, WCAG AA+) at desktop (`1440x900`) and mobile/narrow (`390x844` / `520x920`) viewports.
3. Inspect visually for zero horizontal overflow (`scrollWidth <= innerWidth`), clean SVG/Mermaid diagrams and `DeskFlowLines` curves, readable contrast, and zero console errors.
4. Stop the temporary server and do not commit generated portal artifacts (`docs-site/content`, `docs-site/.vitepress/dist`, `docs-site/node_modules`).

See [`docs/dev/development.md`](docs/dev/development.md) and [`docs/dev/web-ui.md`](docs/dev/web-ui.md) for detailed development recipes.
