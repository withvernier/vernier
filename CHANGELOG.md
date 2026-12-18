# Changelog

All notable changes to **Vernier** (`vrn`, formerly CTX Next / `sdd-harness-next`) are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [v0.3.0]

Vernier brings planning, isolated agent runs and review into one local workspace. The project now lives at [withvernier/vernier](https://github.com/withvernier/vernier).

### Upgrade from CTX Next

- **Breaking change.** Update scripts and integrations to use `vrn`, `vrn-desk`, `VRN_*` environment variables and `X-VRN-*` headers. The old names have no compatibility aliases. Back up existing data and review [ADR-0018](https://github.com/withvernier/vernier/blob/v0.3.0/docs/adr/ADR-0018-vernier-rebrand.md) before upgrading. Database migration 015 converts task keys to `VRN-N`.
- Check custom runner profiles. Built-in profiles are available for Codex CLI, Claude Code and Antigravity.

### Added

- Try the full review cycle in a separate workspace with `vrn demo --open`. The demo can download a checksum-verified PostgreSQL 17 runtime when no local installation is available.
- Use the Chief coordinator to review proposed actions in chat, track active runs and process external input in isolated intake sessions.
- Compare checks against a baseline with `vrn agent evaluate -compare-base`. Reviewers can inspect merge check logs and distinguish regressions from pre-existing failures.
- Build the native macOS app with `make macos-install` and open projects in separate windows.

### Fixed

- Chief preserves the final response when a runner appends usage statistics. Intake rejects out-of-scope actions before saving cards.
- Resolved or stale Git changes no longer appear as active task collisions.

## [v0.2.0]

The last CTX Next milestone introduced the dual-lens Reality Graph, external input provenance and a VitePress documentation portal.

## [v0.1.0] - 2026-12-14

First public local-first release of **CTX Next** — a Spec-Driven Development (SDD) harness for AI coding agents built with Go, PostgreSQL 17, and a React Decision Cockpit.

### Added

#### CLI Split, Lifecycle Hooks & Onboarding
- **Operator vs Agent CLI Split (`ADR-0006`):** Unified `ctx` binary separating human operator commands (`ctx setup`, `ctx init`, `ctx doctor`, `ctx status`, `ctx open`, `ctx desk`, `ctx backup`, `ctx worktree`, `ctx close`) from the unprivileged non-interactive JSON subtree `ctx agent` (plus thin compatibility alias `ctx-agent`) and hidden runtime `ctx hook`.
- **5-Event Lifecycle Hooks (`ctx hook`):** Full lifecycle integration for `agy` and `codex` across `session_start`, `before_turn`, `pre_tool`, `post_tool`, and `stop` with PreToolUse shell/perimeter guard, co-edit tracker, Stop-gate, secret scanning (`gitleaks/v8`), and IFC taint tracking.
- **Onboarding & Doc-Gardening:** One-command workspace setup (`ctx setup`, `ctx init`), environment & brownfield diagnostics (`ctx doctor`, `ctx doctor -brownfield`), and read-only documentation/spec freshness auditing (`ctx doctor -garden`).
- **Operator Task Closure (`ctx close` & `close_task`):** Operator-only single and batch task closure (`cancelled` / `superseded` with optional `-by CTX-N` and `-reason`), blocked for `X-CTX-Actor: agent`.

#### Verification, Evaluator, Remediation & Diagnostics
- **Isolated Read-Only `tree_sha` Evaluator (`internal/eval` + `ctx agent evaluate`):** Resolves any Git ref to its exact `commit_sha` and `tree_sha`, executes verification commands sequentially inside a temporary detached worktree, asserts zero tree mutation (`dirty_after_eval: false`), and produces deterministic `evidence_sha256`.
- **AST Test-Weakening Guard (`test-guard`):** Multi-language AST guard (`gotreesitter`) detecting test deletions, skipped assertions, and weakening patterns with explicit L3 waiver support.
- **Actionable `remediation` Sensor Contract:** Structured JSON `remediation` payload (`violation`, `rule_id`, `allowed_boundary`, `remediation_hint`, `next_cmd`) emitted on failures in `ctx agent test-guard`, `ctx agent arch check` (including `-erosion`), and `ctx agent spec validate`.
- **Deterministic Risk Assessment (`AssessRisk`) & Persistent `TrajectoryTracker`:** Risk classification (`low`/`medium`/`high` → `lightweight`/`standard`/`strict`) surfaced in `/api/state` without bypassing mandatory L2/L4 gates, plus out-of-worktree sliding-window loop detection (`edit-thrashing`, `denied-loop`) across hook invocations.

#### Context Zones, Blobs, Telemetry & Day Mode
- **Context Zones (`confirmed` / `private` / `derived`) with Fail-Closed Isolation:** `GET`/`POST /api/zones` backed by PostgreSQL with strict `X-CTX-Actor: agent` enforcement (`403 application/problem+json` on `private` reads and `confirmed` writes; unfiltered reads strip `private` records).
- **Content-Addressed Blobs & Run Telemetry:** Deduplicated `desk_blobs(sha256)` storage (`/api/blobs`) and per-task/per-run resource accounting in `run_telemetry` (`/api/telemetry`).
- **Deterministic Team Hub Sync Snapshot:** Operator-only `GET /api/sync/snapshot` exporting strictly the `confirmed` zone (returns `403` for `X-CTX-Actor: agent`).
- **Day Mode (`GET /api/day` / `#day`):** Consolidated daily cockpit summary aggregating L1–L3 priorities, active runs with telemetry, pending merges, and zone snapshots.

#### Server API, MCP, Search & Contactless Merge
- **Huma v2 + Chi HTTP API:** Typed OpenAPI 3.1 API with RFC 9457 `application/problem+json` errors, PostgreSQL migrations via `goose/v3`, and live SSE event streaming (`/api/events` via `go-sse`).
- **Streamable HTTP MCP Server (`/mcp`):** Built with `modelcontextprotocol/go-sdk` for direct tool/resource access from AI coding harnesses.
- **Resilient OpenViking Client:** Circuit breaker (`sony/gobreaker/v2`), bounded exponential backoff (`backoff/v5`), URI scope guard, health diagnostics, and local BM25 fallback.
- **Contactless 3-Way Merge & Worktree Sync (`ADR-0007`):** Local fast-forward and contactless 3-way `git merge-tree` directly from Mail, `request_sync` → `ctx agent merge-sync`, `gofrs/flock`-protected worktree audit/prune, and automatic 15-second Git verification.

#### Mail / Decision Cockpit UI
- **Tailwind v4 + React Decision Cockpit:** Embedded web UI served by `ctx-desk` with 4-tab navigation, dark/light/system theme toggle, live SSE updates, Decision Dock, Click-to-Annotate line comments, and Command Palette (`⌘K`).
- **Bounded Read Recovery:** Separated `readError` and `writeError` state channels preventing transient read failures from clobbering form state or hiding actionable retry controls.
- **Task Segments, Bulk Close & `RiskPill`:** Open-only header badges, task status segments with operator bulk close, `RiskPill` risk indicators, Inbox Zero Day Pulse, fixed inline Markdown code rendering, and interactive OpenSpec & C4 Knowledge Atlas (`#knowledge`).

#### Specifications, Architecture & Release Infrastructure
- **Consolidated OpenSpec Catalog:** 6 base capability specifications (`agent-inbox`, `context-sources`, `mail`, `spec-governance`, `work-review`, `worktree-git`), 11 C4 components in `openspec/architecture.yaml`, and 12 ADRs (`ADR-0001..ADR-0007` accepted, `ADR-0008..ADR-0012` proposed).
- **Distribution & Documentation Portal:** GitHub CI, automated GitHub Releases with `install.sh` installer, and GitHub Pages documentation site.
