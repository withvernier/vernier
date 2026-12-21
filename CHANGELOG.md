# Changelog

All notable changes to **Vernier** (`vrn`, formerly CTX Next / `sdd-harness-next`) are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [v0.5.2]

Vernier v0.5.2 introduces the responsive "Today" shift activity timeline and Archify architecture inspection tools, accelerates state reads and `A4` merges with SQL summaries, `paths`-scoped merge policies, and non-blocking background merges, adds the ACP stdlib client foundation (`ADR-0032`), reconciles all 32 ADRs and 6 OpenSpec specifications with `v0.5.x`, and hardens macOS Spotlight, Sliding Desk UI, Git hooks, and CI/DMG release reliability.

### Added

- **"Today" Shift Activity Overlay (`S`):** Restored the Today toolbar button and added `TodayShiftOverlay` backed by `GET /api/reports/activity-timeline`, featuring a responsive 1:1 SVG concurrency and rolling commit-rate step-area chart, live mouse/slider scrubbing, hourly delivery breakdown, and shift friction summary across all 9 locales.
- **Archify Graph Exploration & Structural Metrics:** Added BFS reachability (`Upstream` / `Downstream` / `Both`), `A -> B` Route Probe, Kind Lens, full 24-component C4 layout, and pinned code excerpts via `GET /api/git/file` in the Web Graph overlay, plus `max_nesting` checks in `erosion` and non-blocking `concentration` / `internal_leak` diagnostics in `reflexion`.
- **ACP Wave 1 Foundation (`ADR-0032`):** Added `ADR-0032` and the zero-dependency leaf package `internal/coordinator/acp` implementing the JSON-RPC 2.0 ACP client protocol for future coordinator harness integration.

### Changed

- **Faster State Reads, `A4` Merge Policy & Background Merges:** Added SQL-level `state_summary.sql` and a `rev`-keyed `singleflight` cache for `GET /api/state`, introduced `paths`-scoped `.vernier/policy.yaml` rules that filter `A4` checks by `DiffStats` with isolated proof caching, and switched single-task Web UI merges to non-blocking `background: true` polling (`GET /api/commands/{id}`) with per-task progress tracking.
- **Sliding Desk & Native Search Polish:** Redesigned the `AgentWorkspace` popover (split editor button, aligned tool grid, inline path copy) and `VernierCaliperBar` path-collision card (separated red collision card from neutral boundaries), removed the redundant in-app Web `Cmd+K` overlay while preserving the native macOS Spotlight bridge (`window.__vernierSpotlight`) and Stream filter, and restored the acyclic `0`-outdegree `ui-kit` DAG.
- **Full ADR, OpenSpec & Legacy Hygiene:** Reconciled all 32 ADRs (`ADR-0001..ADR-0032`), all 6 OpenSpec specifications (`159` requirements, `300` scenarios, `68` traces), `openspec/README.md`, and `openspec/architecture.yaml` with `v0.5.x`, and removed legacy HTML `pagesgen`, `goldmark`, dead `experiments/`, unused SQL queries, dead Web UI components, and 75 obsolete i18n keys.

### Fixed

- **Single-Click Merge Feedback & Post-Merge Refresh:** Wired `mergingTaskKeys` into `SlidingDesk` and `useDeskThread`, guarded duplicate merge triggers across footer, hotkey `A`, Diff pane, and confirmation dialogs, and refreshed state unconditionally after background merges when the server response omits `rev`.
- **UI & Native macOS Spotlight Visual Fixes:** Fixed split-button border color bleed on the "Merge" chevron, added a 9-slice `NSVisualEffectView.maskImage` on `VernierSpotlight` to eliminate square corner artifacts behind rounded corners, and aligned `TodayShiftChart` pointer scrubbing and width responsiveness across window resizes.
- **Git `pre-push` Hook & CI/DMG Stability:** Updated `vrn hook` `pre_push` to allow `v*` tag pushes and safe interactive operator fast-forward pushes to `main` (fixing `command -v vrn` in `init`), serialized `TestMergeBatchVerifyOnly` cleanup before temp-dir removal, and added a retry loop around `hdiutil create` in `macos/build-dmg.sh` to handle transient `Resource busy` runner errors.

## [v0.5.1]

Vernier v0.5.1 removes manual confirmation friction on `A1-A4`, accelerates `A2` approvals and `A4` merges, aligns the C4 architecture graph (`24/24`) and OpenSpec catalog with `ADR-0031`, synchronizes all user, localized (`i18n`), and engineering documentation, and prunes dead Go, Web UI, and macOS code.

### Added

- **Trusted `A1` Proposal Auto-Accept & `eval-*` `A0` Gate Proof:** Allowed the server autonomy gate to auto-accept trusted local `A1` proposals (and chain `A2+` draft plan approvals when Chief Coordinator is disabled) while keeping `ask` questions fail-closed to Coordinator/Operator. Added standalone proposal support in `core/revision/locks.go` and honored verified immutable `eval-*` `run_check_outcome` records matching exact `code_sha` and `tree_sha` in `checkSubmitEvaluatorGate` when `RequiredChecks` is empty.
- **ADR-0031 Layered C4 Architecture & Full Web Coverage:** Exposed `desk-orchestration` and `desk-transaction` as dedicated C4 components (`24/24` mediated, `70/70` pairs, `85` verified Reflexion edges, `0/0` drift), added `internal/desk/pgops` to `desk-shared`, mapped all `799/799` production `web/src/` files, updated `usage_specs`, and archived the 4 remaining completed OpenSpec changes (`0` active).

### Changed

- **Faster `A2` Approvals & `A4` Merges:** Enabled fast-forward prewarming in `MergePrewarmer`, keyed `integrationProofCache` by `.vernier/policy.yaml` blob SHA, switched `CurrentPlanMergeWarnings`/`ApprovedPlanMergeWarnings` to targeted `MailGetTaskDetailJSON`, avoided redundant `StateQuery`/`Integrations` reads in `MergeReviewed` on unchanged `rev`, cached `LoadActivePolicy` by `headSHA`, and enabled `GOFLAGS=-trimpath` in isolated `eval`.
- **Web UI Control-Level Clarity & SSE Efficiency:** Separated machine/coordinator vs operator responsibilities in the `Control Level` (`A0-A4`) menu across all 9 locales, added `minRev` deduplication to `createStateRefresh` (`sse.ts`) and targeted post-approve invalidation, and removed 161 unused i18n keys and 2 dead CSS tokens.
- **Complete Documentation & Diagram Synchronization:** Updated `README.md`, `README.ru.md`, `docs/README.md` (adding 10 previously unindexed docs), RU/EN guides and concepts, all 21 `docs/i18n/*/guide/` files, engineering docs (`docs/dev/*`, `docs/specs/*`, `docs/architecture/c4.md`, `docs/data-model.md`, `docs/agent.md`, `docs/go.md`, `docs/libraries.md`, `docs/c4.md`, `docs/macos-extensions.md`), and rebuilt `docs/diagrams/atlas.html`.
- **Go & macOS Codebase Hygiene:** Removed 59 unused Go symbols and dead aliases across 21 files, pruned unused macOS helper methods, renamed `status.action.openHQ` to `status.action.openCoordinator` across all 9 locales, and added a fail-fast bash guard in `macos/scripts/run-tests.sh`.

## [v0.5.0]

Vernier v0.5.0 delivers a redesigned Sliding Desk interface, operator-selectable cumulative `A3` delegation, fast cached `Cmd+K` search, summary-mode state loading, expanded native macOS extensions, and a full package architecture decomposition (`ADR-0031`).

### Upgrade from v0.4.1

- **Existing databases.** Desk automatically creates a verified pre-migration backup before applying migration `037_control_level_a3.sql` and backfilling extra migrations `016` through `027`.
- **Automation URIs.** Deep links and macOS routing now use the `vernier://` scheme while maintaining dual-accept compatibility for legacy `ctx://` URIs.
- **Optional `A3` delegation.** Operators may now select `A3` in the cumulative control scale (`A0` through `A4`). Deterministic `A0` machine verification checks remain strictly fail-closed, and changing `control_level` stays operator-only (`403` for agents).

### Added

- **Redesigned Sliding Desk Workspace:** Rebuilt Task Sheet layout with the task brief first, five uniform collapsible neutral cards (Plan, Result, Checks, Changed Files, History), individual thread cards with hover action menus, and a single-row split Merge footer. Added pure Diff sheets, live SVG connectors between Stream rows and the active sheet, an upward-expanding bottom Agent Dock in Chat, a redesigned Sessions rail, global topbar Settings and control-level switcher, uniform `48px` Search rows, and a 4-tab Onboarding modal.
- **Operator-Selectable Cumulative `A3` Delegation:** Added `A3` (`control_level` and `autonomy_mode`) across SQL migrations, the Go autonomy engine, Chief coordinator actions (`approve_critical`), Web UI, macOS app, and all 9 locales.
- **Fast Cached Universal Search (`Cmd+K`):** Added `HEAD`/`rev`-keyed `singleflight` caching and parallel source collection in `POST /api/search/universal`, removing synchronous embedding latency from interactive Spotlight search and tightening UI debounce.
- **Summary State & Lazy Sheet Details:** Added slim `GET /api/state?mode=summary` snapshots, on-demand task and review detail endpoints, and a shared SSE hub used by both the Web UI and `vrn agent` CLI.
- **Expanded Native macOS Experience:** Added WidgetKit project snapshots, sandboxed Share Extension drafts, nonactivating floating Spotlight search with live previews, Quick Look (`Space`) previews for attachments and diffs, native worktree actions (editor, Finder, Terminal), adaptive SF Symbols, staged signed app sync with extension checks, and `Localizable.xcstrings` + `OSLog` integration.
- **Coordinator & Review Workflow Improvements:** Added opt-in Docker isolation for coordinator worktree dispatches, meeting intake in live agent chat, live merge-queue inspection, private task attachments with bounded Git file previews, and mandatory operator-language and background reply-subscription rules in worker prompts and embedded skills.

### Changed

- **Package Architecture Decomposition (`ADR-0031`):** Split monolithic `desk`, `agentcli`, `gitcheck`, `openspec`, and macOS bridge code into acyclic domain subpackages with narrow interfaces, per-project lifecycle ownership, tightened `archtest` boundaries, and 126 domain-colocated scenario tests.
- **Standardized Libraries & Security Boundaries:** Migrated `vrn` CLI commands to declarative Kong structs, unified `RouteRegistry` ACL, prod/test HTTP middleware, and structured `deskkit.Error`, adopted `http.CrossOriginProtection`, `renameio`, `flock`, `os.OpenRoot`, `dompurify`, `lowlight`, `remend`, `goldmark`, `go-cmp`, and `react-hotkeys-hook`, enforced the Web API boundary and Base UI primitives, and archived 20 completed OpenSpec changes.
- **CI & Release Hardening:** Optimized GitHub Actions workflows, eliminated PostgreSQL test leaks, and made macOS release signing fail-closed on partial Apple credentials while supporting explicit ad-hoc builds when credentials are unset.

### Fixed

- **macOS App Shutdown Deadlock:** Fixed a `@MainActor` deadlock in `applicationShouldTerminate` that could leave `Vernier.app` stuck on a blank window during quit or rebuild.
- **Pair CLI from Repository Root:** Fixed `vrn pair finish` and `vrn pair abort` to resolve the active pair worktree path from the run binding before checking `HEAD` and running architecture checks.
- **Approval & SSE Stability:** Serialized approval clicks with safe single-retry handling on revision conflicts, bounded SSE refresh coalescing, bound review check logs to the submitted part and commit, and hardened flaky test deadlines.

## [v0.4.1]

Vernier v0.4.1 protects existing Desk databases during upgrades, reduces conflicts between parallel agents, and gives operators more control over timeouts and backups.

### Upgrade from v0.4.0

- **Pair scripts.** Pass `--checks-passed=true` or `--checks-passed=false` to [`vrn pair finish`](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/internal/agentcli/cmd_pair.go). Omitting the flag now returns an error.
- **Existing databases.** Desk requires a compatible `pg_dump` and enough disk space for a [verified snapshot](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/internal/desk/migration_backup.go) before applying migrations 035 and 036. Snapshots stay in `backups/pre-migration` outside scheduled rotation, even with `VRN_AUTO_BACKUP=0`.
- **Installer mirrors.** When using `VRN_BASE_URL`, set `VRN_CHECKSUMS_SHA256` to an independently obtained digest of `checksums.txt`. [Custom mirrors](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/docs/config-release.md) require HTTPS outside loopback.

### Added

- [`vrn-desk config`](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/docs/config-runtime.md) shows effective settings. Add `-data DIR` to check backup status. Use an owner-only `~/.vernier/runtime.yaml` file (mode `0600`) to configure backup retention, startup timeouts, [integration and indexing limits](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/docs/config-integrations.md), and self-hosted GitHub or GitLab endpoints.
- Operators can set [task priorities and retry limits](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/docs/config-coordinator.md), tighten project architecture thresholds, and configure [merge check and generation timeouts](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/docs/config-policy.md).

### Fixed

- [Parallel submissions and individual reviews](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/internal/desk/rev_floor.go) tolerate unrelated updates while still rejecting stale decisions. Single and batch merges recheck [policy and Git state](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/internal/desk/merge.go#L162).
- [Go regression checks](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/internal/eval/regression.go) require passing results on the candidate for subtests that failed on the baseline. Evaluation logs and results use the selected Desk port.
- [Chief](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/internal/coordinator/response.go) preserves final replies across long JSONL streams. Chat distinguishes an active session from running agents and reports actual launch outcomes.
- Desk [redacts sensitive text and captions](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/internal/desk/review_artifact_scrub.go) before saving review artifacts and rejects writes when redaction fails.
- The [macOS app](https://github.com/withvernier/vernier/blob/acd9e40615fb07d51f31be632ad85b64d2c0f974/macos/scripts/bundle-postgres.sh) bundles the PostgreSQL tools needed for backups. CLI and macOS startup now track database preparation progress.

## [v0.4.0]

Vernier v0.4.0 introduces graduated operator autonomy (`A0-A4`), full 9-language localization, live Chief Coordinator streaming, unified `Cmd+K` Spotlight search, a Chat-First workspace, guided repository onboarding, and automated Apple Silicon `.dmg` releases.

### Added

- **Control Level `A0-A4` (`ADR-0029`):** Graduated coordinator autonomy with visible `gate_decision` cards, one-click Override, Veto, and Undo actions, a calibration banner, and a locked human-only `A3` invariant.
- **9-Language Localization (`ADR-0028`):** Full UI localization across `en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, and `pt-BR` in the Web UI, native macOS app, and Desk/CLI with an automated key-parity gate and complete EN/RU user guides.
- **Chief Coordinator Live Turn Streaming:** Real-time SSE turn streaming (`/api/coordinator/chief/stream` with `after_seq` reconnect), a collapsible step/tool activity strip, and true turn cancellation that preserves partial replies.
- **Universal Spotlight Search (`Cmd+K`):** Unified search combining 0ms client matches with server-side 4-factor authority and adequacy ranking (`POST /api/search/universal`), 2-column Live Preview, category filters, query prefixes, and an "Ask Chief Coordinator" fallback.
- **Chat-First Workspace:** Replaced the legacy "HQ" topbar pill with an embedded `ChatLiveAgentsDock` (coordinator dispatches, inline logs, external manual runs, and wave launch) and `ChatSettingsDrawer`.
- **Guided First-Run & Bare-Repository Onboarding:** Added `/api/onboarding/*` endpoints with CLI/skills/runner detection, `~/.vernier/runners.yaml` auto-seeding, dry-run `local_only` vs `tracked` initialization preview, a project-preparation analysis task, and a macOS CLI install bridge.
- **ADR-Mediated Reality Graph:** Governed all `18/18` C4 components through ADRs (`48/48` pairs, `6/6` specs, `30` ADRs), added an `adr_mediation` ratchet to `vrn agent arch check -reflexion -strict`, and surfaced an architecture coverage quality badge in Graph.
- **Extended Plan Preflight Diagnostics:** Added `warn`-mode dependency diagnostics detecting missing coupled Go types, API handlers, derived OpenAPI/Orval artifacts, and test fixtures during plan preflight.
- **Automated macOS `.dmg` Releases:** GitHub Releases now build and attach an Apple Silicon `Vernier-v0.4.0-arm64.dmg` installer with a verified `.sha256` checksum.

### Changed

- **Calm Sheet Grammar, Caliper Bar & Scroll Preservation (`ADR-0025`):** Unified sheet and tab layouts (`DisclosureSection`, no card-in-card nesting), harmonized `VernierCaliperBar` with neutral pending borders and monochrome C4 chips across all 9 locales, widened default sheets (`760px` reading sheets, `860px` diffs), removed the duplicate topbar new-task button, added vertical `ScrollFade` indicators on secondary lists, and preserved scroll positions across SSE updates and fold/unfold transitions.
- **Embedded PG17 RAG Consolidation (`ADR-0026` Stage 2):** Migrated remaining local utilities (chunking, BM25, HTTP embedder, RRF fusion, provenance) from `internal/viking/` into `internal/rag/`, removed the deprecated `internal/viking/` package and `viking` C4 component, and refreshed architecture diagrams and docs.
- **Frontend Bundle & Render Performance:** Split the Web UI into dedicated vendor and lazy sheet/overlay chunks plus 8 on-demand non-English locale chunks (`app.js` reduced by ~60% from `2.68 MB` to `1.08 MB` raw / `302 KB` gzip), fixed memoized sheet panes, added structural sharing for SSE updates, and made claim cache invalidation selective.
- **Human-Readable Documentation & Refreshed Agent Skills:** Rewrote all 25 user-facing docs (`README`, EN/RU guides, EN/RU concepts) in plain developer language with full EN/RU parity, and refreshed embedded `skills/vernier/` workflows for v0.4.0.
- **Approval Gate Terminology Hard-Cut:** Renamed approval gates from `L0-L4` to `A0-A4` across backend, UI, macOS shell, notifications, docs, and skills, reserving `L0`/`L1`/`L2` strictly for `--tier` context loading.

### Fixed

- **Conflict-Free One-Click Merge:** Validated merges against per-task `updated_rev` and live Git pins (`merge_rev_check.go`) instead of strict global `desk_meta.rev`, eliminating false `409` retries during concurrent agent runs, and added an explicit "Merging..." spinner state in the task footer.
- **Honest Stream Collision Radar & Prominent Live Indicators:** Excluded already-accepted parts, suppressed false broad-directory `MAIL-*` OOB overlaps, prioritized live `VRN-*` runs, made active run indicators easier to spot, and fixed left-edge clipping of the `animate-ping` worker dot.
- **Notifications, Multi-Part Provenance & UI Reliability:** Fixed `A1-A4` gate codes in macOS and browser notifications, eliminated false `# tree` staleness warnings on multi-part (`R1`/`R2`) task artifacts via per-part `expectedTreeShaByPart`, and fixed `sonner` toast contrast across all themes, binary-stale notification stacking, acceptance of non-dispatch Action Cards while paused, and `harness_improvement` routing.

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
