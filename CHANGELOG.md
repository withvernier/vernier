# Changelog

All notable changes to **Vernier** (`vrn`, formerly CTX Next / `sdd-harness-next`) are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [v0.6.2]

Vernier v0.6.2 introduces orthogonal 2D autonomy controls (`ADR-0046`) and product boundaries (`ADR-0047`), Agent-First Deterministic Observability with immutable Commit Fact Sheets and Run Ledgers (`ADR-0048`), deterministic `EpisodeTrace`, process grounding, and Guided Exit Interviews (`ADR-0049`), end-to-end configurable `project.task_prefix`, and single-file `.vrnbak` backup & restore with native macOS `WKWebView` download and file picker support. It also updates Codex CLI `0.179.0` compatibility, removes human-surveillance timers while improving Chief chat open performance, and hardens scheduler lineage, StackBase, autonomy/undo safety, hook cwd/mutator tracking, factsheet impact evaluation, and Merge Preview / Pair contracts.

### Added

- **Orthogonal 2D Autonomy & Safety Boundaries (`ADR-0046`, `ADR-0047`):** Replaced the single cumulative scale with independent two-axis operator controls (`auto_stage` x `max_auto_risk`), `merge_target_mode` (`main` vs `shift_branch`), `waveBudget` `0..500`, and live Hedwig agent-reliability calibration signals, alongside formalized product boundaries (`ADR-0047`) and built-in ACP runner profiles with Gatekeeper defaults.
- **Agent-First Deterministic Observability (`ADR-0048`):** Added immutable `Commit Fact Sheet` (`surface_changes`, `impact_eval`, `claims`), the `run_telemetry` Run Ledger (migration `042`), telemetry parsers (`RunLedgerAccumulator`, `RotDetector`, `ChiefRotState`), `vrn hook` `SessionLedger`, `TestRunFacts.Packages`, auto-compaction, and Agent-First UI components (`RunPassportStrip`, `DiffSheet` fact pill, `TodayShiftAgentHealth`, `AgentChatContextHealth`).
- **Deterministic `EpisodeTrace`, Process Grounding & Guided Exit Interview (`ADR-0049`):** Added `EpisodeRecorder` (`<= 8 KiB`) and compact failure digests, 8 pure process grounding checks in `factsheet`, the chronicle journal (migration `043`), a fail-closed IFC taint gate, the guided exit interview API, and an `L0` index in `dynamic_tail` preserving `StablePrefixSHA`.
- **Configurable `project.task_prefix`:** Added `project.task_prefix` in `.vernier/policy.yaml` with pure task-key helpers (`reviewpolicy`) parameterized end-to-end across Go, Web UI, and the macOS app.
- **Single-File `.vrnbak` Backup & Restore:** Added hardened `tar.gz` backup archives (`manifest.json` + `dump.sql` with constant-time SHA-256 verification and tar-slip/zip-bomb protection), `vrn-desk backup -file`, operator-only `/api/backup/{export,verify,restore}` endpoints with automatic `pre-restore-*.vrnbak` safety snapshots, Web UI `SettingsBackupSection` in `GlobalSettingsDialog`, and native macOS `WKWebView` download (`~/Downloads`) and file picker support with deferred blob URL revocation.

### Changed

- **No Human Surveillance, Decluttered UI & Faster Chief Chat (`ADR-0048`):** Removed human-surveillance timers and review-latency metrics per `ADR-0048`; decluttered `DiffSheet`, Runners panel, and chat dock; improved Chief chat open performance with cursor pagination and incremental history sync; generalized `derived_paths`, polyglot test paths, diff layers, and configuration defaults (DB pool/timeouts, ports, codexrules path, Ollama detection, and Hedwig paths); consolidated Hedwig oversight and deduplicated batch merge-tree helpers; and removed legacy `ctx-compare`, `internal/ctx`, `start.command`, and Windows CI.
- **Codex CLI `0.179.0` Compatibility & Chief Prompt Updates:** Updated Codex CLI built-in presets, `buildCodexResumeArgs`, the 0-tool intake profile (`--sandbox read-only exec --json -`), and the Chief prompt example for existing-task executable plans (`codex-cli 0.179.0`, incorporating contributions from `@aleyakovle` in PR #6 and PR #7).

### Fixed

- **Scheduler, StackBase & Merge Contract Hardening:** Verified accepted Git lineage and `DivergenceConflict` detection in `StackBaseForPart` / `VerifyAcceptedLineage`, prioritized immutable `StackBaseSHA` over mutable `StackBaseBranch`, added stacked delta overlap calculation in `EvaluateCandidate`, wired `StackBaseForPart` in `runners.Service.Launch`, added non-blocking `shared_directory_reservation` and blocking `directory_missing_trailing_slash` plan preflight diagnostics, added `ProtectedPaths` plan-stage diagnostics with Unicode/case-folding matching, tightened `propose` draft validation, prevented OpenSpec cycle deadlocks while preserving waiting branches, hardened delivery closed-task cursor binding / 503 retries / review hash stability, and added `closed_status IS NULL` filtering in `CandidateListPendingParts` alongside `state_summary.sql` / `slim.go` parity.
- **Autonomy & Undo Safety:** Added fail-closed aggregation of `AutonomyGateInput` across stacked `plan.Commits` and veto-drift replanning, resolved `work_run` in Chief `buildSubmitInputInTx`, enforced `MergeTargetMode` (`shift_branch`) in A4, captured `mergedSHA` under `LockRepoMerge`, and recorded A4 Undo revert commits in `harness_merge_log`.
- **Hook, FactSheet & Merge Preview Consistency:** Added `cd`/`pushd` and subdirectory `WorkDir` tracking, opaque mutator enforcement, and unterminated heredoc rejection (`sh v3.15`) in `vrn hook`, added leading `./` and case-sensitive normalization in `CheckWritePaths`, fixed `testguard` false positives, fixed `go test` value-flag parsing (`-p`, etc.) and file-only `path.Dir` matching in `factsheet/impact_eval`, validated `fast_forward` `IntegrationSuite` in Merge Preview, preserved clean base branches in `finalizeIntegrationPlans`, restored Pair `derived_artifacts`/`PendingOutside`/`AcceptedPairRange` parity, switched `verifyDocsOnlyDiff` to merge-base diffing, fixed Web SSE `connected` rev / DiffSheet filters / `#day` routing / narrow-viewport `aria-label` regressions, and restored CI and `archtest` hygiene (`TestDeskRootOwnership`, `TestDeskImportBoundaries`, `cmd/vrn-agent` journal mocks, Hedwig SQL fixtures, and `contextcheck`/`staticcheck` findings).

## [v0.6.1]

Vernier v0.6.1 ships the live ACP runner transport with write-time `Gatekeeper` and Runners UI presets (`ADR-0042`), opt-in `mergiraf` structural 3-way conflict resolution with atomic metrics (`ADR-0041`), read-only BLRD safe-batch planning and live Hedwig calibration telemetry (`ADR-0043`), 16 verified OpenSpec `INV-*` system invariants with filesystem verification and Knowledge/C4 UI (`ADR-0044`), read-only `POST /api/waves/plan` and visual `Wave Plan Preview` (`ADR-0035`), fast `DiffSheet` filters with surviving-mutant highlights (`ADR-0036`), shift friction analytics with one-click task drafting in `TodayShiftOverlay`, adaptive per-theme OKLCH semantic harmony across all 12 themes, completed Web UI i18n hygiene and Russian copy polish, simplified `GraphOverlay` and `ControlLevelSwitcher` chrome, confirmation dialog initial focus fixes, and a full repository-wide cognitive complexity decomposition (`96 -> 58` peak across `13,169` functions with `0` functions `>= 60` CC) alongside pre-release hygiene and refreshed `0.6.1` guides and macOS manifests.

### Added

- **Live ACP Runner Transport in Coordinator (`ADR-0042`):** Wired the live ACP runner transport (`ParserACP = "acp"`, `PromptModeACP = "acp"` in `internal/coordinator/types.go`, delegated from `StartProcess` into `startACPProcess` in `internal/coordinator/runner_acp.go`) into `DeskCoordinatorSupervisor` (`internal/desk/orchestration/coordination/coordinator_supervisor.go`, `coordinator_supervisor_process.go`) with active plan `AllowedPaths` forwarding (`resolveDispatchAllowedPaths`), stripped environment via `BuildAgentEnv`, write-time `Gatekeeper` with structured stderr logging and `AuditLog()`, sliding-window `LoopDetector`, fail-closed read-only MCP enforcement, best-effort `session/cancel` plus `-pgid` (`SIGTERM`/`SIGKILL`) shutdown, and pure-Go subprocess tests (`internal/coordinator/runner_acp_test.go`).
- **ACP Runner Presets & Runners UI Support (`ADR-0042`):** Added `IsACPProfile`, auto-paired `ParserACP` / `PromptModeACP` normalization in `MergeProfiles`, and `HookStatusReady` reporting via the native write-time `Gatekeeper` in `internal/coordinator/presets.go`, plus `acp` parser/prompt-mode selector options and the `ACP · Gatekeeper` badge in `CoordinatorRunnersPanel` (`web/src/features/coordinator/coordinator-runners-panel.tsx`, covered by `internal/coordinator/presets_test.go` and `web/test/coordinator-acp-runner.test.tsx`).
- **Adaptive Per-Theme OKLCH Semantic Harmony:** Harmonized semantic (`--success-*`, `--warning-*`, `--danger-*`, `--info-*`), decision-level (`--l1..l4-*`), architecture (`--c4-*`), and diff (`--diff-*`) tokens across all 12 light and dark themes (`web/src/styles/themes.css`, `themes-extended.css`, `globals.css`) via `color-mix(in oklch, var(--surface) ..., oklch(...) ...)` with per-theme hue/chroma temperature tuning, verified for WCAG AA+ contrast (`>= 4.5:1` contract; actual minimums `>= 6.8:1` light and `>= 7.7:1` dark) in `web/test/theme-semantic-harmony.test.ts`.
- **Opt-In `VRN_STRUCTURAL_MERGE=1` (`mergiraf`) with Atomic Metrics (`ADR-0041`):** Wired opt-in structural 3-way conflict resolution (`VRN_STRUCTURAL_MERGE=1`, optional `VRN_MERGIRAF_BIN` override) into contactless `writeMergeTree` (`internal/gitcheck/merge/structural_optin.go`, `threeway.go`) via the `StructuralResolver` interface, context overrides (`WithStructuralMerger`, `WithStructuralMergeMetrics`), thread-safe atomic `StructuralMergeMetrics` (`attempts`, `resolved`, `fallbacks`, `errors`), and fail-closed fallback to standard `git merge-tree` conflicts (`internal/gitcheck/merge/structural_optin_test.go`).
- **Read-Only BLRD Merge-Batch Plan Preview & Live Hedwig Calibration (`ADR-0043`):** Added the operator-only read-only endpoint `POST /api/git/merge-batch/plan` (`internal/desk/api_work.go`) powering BLRD risk and safe sub-batch previews inside `BatchMergeDialog` (`web/src/features/desk/batch-merge-dialog.tsx`), and added the live 12-hour `hedwig` (`HedwigLiveSummary`) calibration summary (`internal/desk/orchestration/coordination/autonomy_hedwig.go`, safe non-degraded fallback at `0` decisions) to `GET /api/coordinator/autonomy` with the `HedwigCalibrationIndicator` badge in `ControlLevelSwitcher` (`web/src/features/coordinator/control-level-switcher.tsx`).
- **Filesystem Verification of OpenSpec `INV-*` Paths (`ADR-0044`):** Added `ExtractVerificationPaths`, `ValidateInvariantsInFS` (`invariant_verification_missing_path` on missing, absolute, or `..` traversal paths), `Bundle.ValidateFS`, and `ValidateCatalogInvariants` (`internal/openspec/invariants.go`, `bundle.go`), and surfaced the validated `"invariants"` count in the `vrn agent spec validate` JSON summary (`internal/agentcli/codecheck/spec_validate.go`).
- **16 Verified System Invariants (`INV-001..INV-016`) & Knowledge/C4 UI (`ADR-0044`):** Declared 16 verified `INV-*` invariants across all 8 OpenSpec specs (`openspec/specs/*/spec.md`), exposed `SpecDocument.Invariants` in `internal/openspec/library.go` and OpenAPI/Orval (`KnowledgeSpecDocument.invariants`, `SpecInvariant`), and surfaced live invariant cards with clickable test links in `KnowledgeOverlay` and `C4NodeSheet` (`web/src/features/desk/knowledge-invariants-section.tsx`).
- **Read-Only `POST /api/waves/plan` & Visual `Wave Plan Preview` (`ADR-0035`):** Added stateless `POST /api/waves/plan` (`PlanWave` in `internal/desk/runtime/api_wave_plan.go`, ACL in `internal/desk/routes/acl_rules.go`, Orval `postWavePlan`) and the interactive `WavePlanPreview` panel in `ChatLiveAgentsDock` (`web/src/features/coordinator/wave-plan-preview.tsx`) showing DAG execution layers, `exact`/`nested`/`glob` path collisions, sequential recommendations, and collapsible `Shared Convention Block` previews across 9 locales.
- **Fast `DiffSheet` Filters, `[` / `]` File Navigation & Surviving Mutant Highlights (`ADR-0036`):** Added instant filter chips (`All`, `Out of Plan`, `High Risk`, `Code Only`, `Surviving Mutants` in `diff-filter-bar.tsx`), bracket keyboard navigation (`[` / `]`), `l4_mutation_failed` artifact parsing (`diff-mutation-summary.ts`), clickable mutation summaries (`diff-mutation-banner.tsx`), and inline surviving-mutant badges on `CodeDiff` lines (`unified`, `split`, and virtualized).
- **Shift Friction Analytics & One-Click Task Creation in `TodayShiftOverlay`:** Added `TodayShiftFriction` (`web/src/features/desk/today-shift-friction.tsx`) aggregating shift friction by category and C4 component with one-click task drafting (`vernier:compose` prefill) across all 9 locales.

### Changed

- **Completed Web UI i18n Hygiene:** Removed the last 5 hardcoded `locale === "ru"` branches across `web/src/` (`desk-dialogs.tsx`, `draft-files.tsx`, `file-preview.tsx`, `c4-map-view.tsx`, `file-markdown.tsx`), added 9 keys across all 9 locales, and added a regression guard in `web/test/i18n.test.ts`.
- **Simplified `GraphOverlay` Header & Cleaner Top-Bar `ControlLevelSwitcher`:** Removed the redundant manual Work/Architecture lens toggle from `GraphOverlayHeader` (`web/src/features/desk/graph-overlay-controls.tsx`, `graph-overlay.tsx`) while keeping automatic `defaultLensForNode`, Kind Lens, and Working Set; removed the top-bar Hedwig badge from `ControlLevelSwitcher` (`web/src/features/coordinator/control-level-switcher.tsx`) so review fatigue and calibration oversight remain focused in `TodayShiftOverlay` while `hedwig` (`HedwigLiveSummary`) stays available on `GET /api/coordinator/autonomy`.
- **Russian UI Copy, Glossary & Pluralization Polish:** Polished Russian UI copy, glossary terms, prefix spelling, and pluralization across Web (`web/src/lib/i18n/locales/ru.json`, claims, mutations, connections, and `pr-publish-panel.tsx`), macOS (`macos/Resources/Localizable.xcstrings`, Swift views and widgets), and `internal/desk/` (removing tautologies such as "Подтвердить утверждение" and calques).
- **Top-4 Cognitive Complexity Decomposition:** Decomposed the four highest-complexity Go functions (`parseJUnitRegression` `96 -> 9` in `internal/eval/regression_junit.go`, `requirements` `89 -> 7` in `internal/openspec/requirements.go`, `resolvePreLockTaskIDs` `83 -> 14` in `internal/desk/http.go`, and `checkGitHarnessPerimeter` `81 -> 4` in `internal/hook/policy_git.go`), bringing every function in all four files to `<= 25` cognitive complexity.
- **Second Cognitive Complexity Decomposition Pass:** Decomposed four high-complexity Go functions to `<= 25` cognitive complexity (`integrationsForBranch` `74 -> 2` in `internal/desk/orchestration/integration/integrations.go`, `analyzeGo` `72 -> 9` in `internal/openspec/reflexion/request_trace_go.go`, `extractGoHTTPConsumers` `70 -> 3` in `internal/openspec/reflexion/reflexion_go_consumers.go`, and `SearchService.Finalize` `65 -> 2` in `internal/desk/knowledge/search.go`).
- **Third Cognitive Complexity Decomposition Pass (TypeScript & Go Hotspots):** Decomposed the top TypeScript and Go hotspots (`addClaimEdges` `83 -> 1` in `web/src/lib/reality-graph/claim-edges.ts`, `C4MapSvgLayer` `79 -> 2` in `web/src/features/desk/c4-map-view.tsx` / `c4-map-svg-helpers.ts`, `useBindScrollFade` `72 -> 4` in `web/src/lib/use-scroll-fade.ts`, `analyzeJSTestSource` `70 -> 2` in `internal/gitcheck/testguard/js.go`, `checkCommandSecrets` `70 -> 3` in `internal/hook/policy_secrets.go`, and `(Engine).Integrations` `65 -> 1` in `internal/gitcheck/merge/integration.go`), reducing the repository-wide cognitive complexity peak from `96` to `70`.
- **Full Repository Cognitive Complexity Decomposition & Pre-Release Hygiene:** Completed the repository-wide cognitive complexity decomposition (`96 -> 58` peak across `13,169` functions, `0` functions `>= 60` CC across Go production, Go tests, and TypeScript -- including `inspectSedScript`, `KnowledgeGaps`, `catalog.Load`, `buildDocPassport`, `collectGoverningContext`, `resolveClaimScope`, `runDecideItems`, `resolveCardPresentation`, `mergeUniversalResults`, `describeOverlaySheet`, `ResolvePreLockTaskIDs`, `(*SubmitCmd).Run`, `AnalyzeCommitCoupling`, and the 4 highest-complexity Go test suites with `test-guard` parity) plus pre-release repository hygiene (unused Go symbols & test `bodyclose`, unused Web i18n keys & dead graph controls, `max_cognitive_complexity: 60` erosion ratchet, and refreshed docs/PDFs/macOS `0.6.1` manifests).

### Fixed

- **Confirmation Dialog Initial Focus:** Set initial confirmation focus in `DeskApproveDialog` and `BatchMergeDialog` (`DialogContent initialFocus={confirmBtnRef}`) so `Enter` confirms and `Esc` cancels (`web/test/desk-decision-dialog-focus.test.tsx`).

## [v0.6.0]

Vernier v0.6.0 delivers three architecture and autonomy waves (Waves A, B1, B2, and C) spanning `ADR-0033` through `ADR-0045` (`45` accepted ADRs) and reorganizes the OpenSpec catalog into `8` balanced capability specifications. It formalizes A0-as-Oracle and the `spec_test_conflict` escape hatch, adds shift Review Fatigue oversight, Architectural Flow Order and Intent vs. Diff Drift, wave Shared Convention Blocks and DAG scheduling, prod-diff anti-cheating checks and `facts_v1`, a diff-scoped Go AST mutation gate, dual-contour erosion/reflexion risk telemetry with a SonarSource cognitive complexity ratchet and critical lint gates, speculative `O(log N)` batch bisection and BLRD, cache-aware prompt prefix ordering, a content-addressed Blob-OID LRU AST cache, optional fail-safe `mergiraf` structural 3-way merge, the ACP Wave 2 Client Gatekeeper, live Hedwig dynamic `A0-A4` calibration with Anti-Rubber-Stamp Guard, declarative `INV-*` OpenSpec invariants and enforced frozen holdout/canary checks, the Working-Set Dual Projection graph view with a redesigned `GraphOverlay` and overlay suite, a darker `.hudWindow` native macOS Spotlight backdrop, and comprehensive pre-release audit hardening.

### Added

- **A0-as-Oracle, `spec_test_conflict` Escape Hatch & Anti-Cheating Verification (`ADR-0033`):** Added `-reason spec_test_conflict` validation to `vrn agent ask`, end-to-end blameless `spec_test_conflict` support in `vrn agent friction`, production-diff anti-cheating checks (`AnalyzeProdDiff` blocking library `exit` calls and test-environment probes and warning on conditional literal overlap), and real Go/JUnit test execution accounting in `facts_v1` rejecting empty or all-skipped test runs.
- **Human Oversight Review Fatigue & Architectural Diff Flow (`ADR-0034`):** Added deterministic shift Review Fatigue telemetry (`ComputeActivityOversight` with `rubber_stamp_risk` and `cooldown_recommended`) to `GET /api/reports/activity-timeline` and the non-blocking `TodayShiftOversight` card in `TodayShiftOverlay`, plus `Architectural Flow Order` (`contracts -> domain -> adapters -> tests -> other` with C4 subgrouping and generated-noise hiding) and the 9-locale `Intent vs. Diff Drift` banner (`DiffDriftBanner`) in `DiffSheet`.
- **Wave Coordination Conventions & DAG Scheduling (`ADR-0035`):** Added deterministic order-independent `BuildSharedConventionBlock`, pre-launch overlap diagnostics (`exact`/`nested`/`glob`) with `RecommendSequential` coupling analysis, and deterministic conflict-free DAG execution layers (`SuggestedLayers`) in `internal/desk/runtime/wave_convention.go`.
- **Diff-Scoped Go AST Mutation Gate (`ADR-0036`):** Added `-mutate`, `-mutate-base`, `-mutate-max`, and `-mutate-min-score` to `vrn agent evaluate` and `internal/eval/mutation.go`, running deterministic Go AST mutants (`rel_op`, `bool_op`, `bool_lit`, `boundary`) strictly on added/changed production diff lines inside an isolated worktree while enforcing `dirty_after_eval == false`.
- **Dual-Contour Architectural Risk & Anti-Fragmentation (`ADR-0037`):** Added non-blocking `DualContourSummary` (`AgentRisk` and `HumanRisk` with configurable `erosion.anti_fragmentation` policy and marker-file exemptions) to `CheckErosionFS` and non-blocking `hub_autonomy_risk` and `over_fragmentation` diagnostics to `CheckReflexionFS`.
- **Cognitive Complexity Ratchet & Critical Lint Gates (`ADR-0037`):** Added SonarSource-compatible Go and TypeScript cognitive complexity telemetry (`goFuncCognitiveComplexity`, `treeSitterFuncCognitiveComplexity`) and `CompareErosionFS` ratchet (`--max-cognitive-complexity`, `max_cognitive_complexity` policy, `arch.func-too-complex`), plus `make lint-critical` (`0` issues across `bodyclose`, `errcheck`, `ineffassign`) and `make lint-diff` / `scripts/check-quality.sh` diff-lint.
- **Speculative Binary Batch Bisection & BLRD (`ADR-0038`):** Added `BisectBatch` isolating failing batch culprits in `O(log N)` probes with early promotion of green halves and `InteractionConflict` detection, plus `EvaluateBatchRisk`/`AssessBatchRisk` and order-preserving `PartitionSafeBatches`/`SelectSafeBatches` in `internal/desk/merge/bisect.go`.
- **Cache-Aware Prompt Prefix Ordering (`ADR-0039`):** Added canonical 6-section ordering (`CanonicalSectionOrder`, `PartitionAndOrderMaterials`, `OrderContextMaterials`) and `PromptPrefixCacheMeta` (`stable_prefix_sha`, `stable_prefix_ratio`) to `vrn agent context` (`internal/agentcli/contextpack/prefix_cache.go`) so stable architecture, ADR, spec, outline, and task artifacts strictly precede volatile tail data.
- **Content-Addressed Blob-OID LRU AST Cache (`ADR-0040`):** Added thread-safe `BlobOutlineCache` keyed by Git SHA-256 blob OID (`GitBlobOID`) with deep cloning and transparent `DefaultBlobCache` reuse across `OutlineFile`, `BuildRepoMap`, and `FindRefs` (`internal/langast/blob_cache.go`).
- **Optional Fail-Safe `mergiraf` Structural 3-Way Merge (`ADR-0041`):** Added `StructuralMerger` (`DetectMergiraf`, 12 supported extensions, `5s` timeout, conflict-marker and empty-output rejection) integrated into contactless `WriteMergeTreeWithStructural` (`internal/gitcheck/merge/structural.go`) with atomic fallback to `git merge-tree`.
- **ACP Wave 2 Client Gatekeeper (`ADR-0042`):** Added write-time `Gatekeeper` (`EvaluatePermission`, `WithGatekeeper`) enforcing `WorktreeRoot`/`AllowedPaths`, `.git`/`openspec/specs` protection, read-only shell allowlist, bounded `AuditLog`, sliding-window `LoopDetector`, and `ValidateReadOnlyMCPServers` loopback/read-only MCP validation in `Client.NewSession` inside the zero-dependency stdlib package `internal/coordinator/acp`.
- **Dynamic Hedwig Calibration & Anti-Rubber-Stamp Guard (`ADR-0043`):** Added `EvaluateHedwigCalibration` (deterministic `+/-1` step `A0-A4` calibration over clean streaks, return rates, evaluator/test-guard incidents, spec conflicts, and oversight fatigue) and fail-closed `EvaluateAntiRubberStamp` / `EvaluateAutonomyGateWithHedwig` blocking auto-delegation on `risk=high`, `A3`, and critical paths (`internal/desk/coord/hedwig.go`, `autonomy.go`).
- **Declarative OpenSpec `INV-*` Invariants & Frozen Holdout/Canary Checks (`ADR-0044`):** Added `ParseSpecInvariants` and `ValidateInvariants` enforcing globally unique `INV-NNN` IDs and mandatory `- Test:` / `- Property:` bindings inside `Bundle.Validate` (`internal/openspec/invariants.go`), alongside `holdout`, `canary`, and `protected_paths` rules in `mergepolicy.Check` with unconditional `SelectChecksWithHoldouts` and fail-closed `ValidateHoldoutIntegrity` (`internal/desk/mergepolicy/holdout.go`).
- **Working-Set Dual Projection Graph View (`ADR-0045`):** Added `computeWorkingSetProjection` and non-mutating `filterGraphToWorkingSet` (`web/src/lib/reality-graph/working-set.ts`) with BFS 1-hop focusing, 2nd-step ADR/OpenSpec enrichment on touched C4 components, active-work auto-seeding, and a 9-locale Working Set toggle and hidden-node badge in `GraphOverlay` and `GraphArchifyToolbar`.
- **GraphOverlay & Overlay Suite Polish (Increments 1-3):** Decomposed `GraphOverlay` and `DeskOverlayStage` into modular components (`expose-overlay.tsx`, `graph-node-inspector.tsx`, `graph-floating-hud.tsx`, `graph-geometry.ts`, `graph-node-card.tsx`), added 2-row chrome with Kind Lens popover, quick node search (`/`), right-side 340 px Node Inspector with inline `PinnedCodeExcerpt`, floating Zoom/Fit/Legend HUD, drag-to-pan, `Cmd/Ctrl+wheel` zoom, auto-fit in `layers`, directional SVG arrows, honest Working-Set empty state (`emptyReason: "no_seeds"`), staged `Esc`, unified `color-mix` `SegmentedTrack` across all 12 themes (`TodayShiftChart`), design-system `HTTPRegistryPanel` with "Drift only" filter, Expose `1..9` and Knowledge `/` hotkeys, clickable C4 badges in `CausalWavesInspector`, and 9-locale i18n parity (`1357` keys).

### Changed

- **8 Balanced OpenSpec Specifications & Complete ADR-0033..ADR-0045 Governance:** Split legacy specifications into `8` balanced OpenSpec capability documents (`agent-inbox`, `context-sources`, `coordinator-waves`, `desk-workbench`, `mail`, `spec-governance`, `work-review`, `worktree-git`), formalized `ADR-0033` through `ADR-0045` (`45/45` accepted ADRs, `24/24` C4 components and `8/8` specs ADR-governed), and registered verified C4 traces for all new modules in `openspec/architecture.yaml`.
- **Live End-to-End Integration of `Hedwig`, Holdout/`ProtectedPaths`, `ConventionBlock`, and `BLRD`/`BisectBatch`:** Wired `loadLiveHedwigSignals` and `EvaluateAutonomyGateWithHedwig` into Desk A2/A3 gates (`work_plan.go`, `work_submit.go`), enforced always-run holdout/canary checks and fail-closed `ProtectedPaths` integrity with 3-way `merge-base` and lock-time batch policy re-check (`internal/desk/merge/policy.go`, `suite.go`, `merge_batch.go`), persisted `Shared Convention Block` in `work_run` (`040_wave_convention_block.sql`) and injected it as a stable prompt prefix (`PromptInput.WaveConventionBlock`), and added read-only `PlanSafeBatches` (BLRD) plus fail-closed `BisectBatch` failure diagnostics in `merge_batch_diag.go`.

### Fixed

- **Fail-Closed Mutation Gate & Diagnostics:** Made the diff-scoped Go AST mutation gate fail closed on timeout/cancellation (`MutantsGenerated`/`MutantsTimedOut`/`MutantsSkipped`/`Incomplete`/`FailureReason`), removed the CLI `-mutate-base` `HEAD~1` default, included `Mutation` in canonical `EvidenceSHA256`, and added `l4_mutation_failed` diagnostic and review artifact output in `mergediag`.
- **DiffSheet Revision Sync, Focus Navigation & Planned-Path Matching:** Synchronized `DiffSheet` revision selection (`selectedTargetId`), fixed focus navigation (`focusSeqRef` and stale `lineNum`), unified `matchesPlannedPath` with authoritative `serverPlanCheck.outside`, and extracted `diff-flow-outline.tsx`.
- **BisectBatch Invariant & Wave DAG Disambiguation:** Enforced the `probe(Passed) == true` invariant in `BisectBatch` via `passedChunks` final verification and conflicting-chunk decomposition, and guaranteed unique worker labels and an integer-indexed conflict DAG in `wave_convention.go`.
- **macOS Installer TOCTOU & Cleanup Hardening:** Hardened `macos/install-app.sh`, `app-destination.sh`, `bundle-postgres.sh`, and `bundle-llama.sh` against TOCTOU swaps and unsafe `rm -rf` targets using `O_NOFOLLOW`, `flock`, `dev:ino`, `renamex_np(RENAME_SWAP/RENAME_EXCL)`, and regression coverage in `test-install-app.sh`.
- **Coordinator Chat History, Archived Cards & Cancel State:** Fixed Coordinator chat history out-of-order races (`AbortController`/`requestSeqRef`), prevented archived session card leakage, and cleared the stuck Stop button on cancel failure (`clearTurnCancelling`).
- **Workspace Preview, Concurrent GGUF Downloads, Merge Log & macOS Lifecycle:** Prevented exited workspace previews from transitioning back to `ready` with `port 0`, fixed concurrent GGUF download temp-file collisions (`os.CreateTemp`) and `bodyclose`, preserved post-commit `harness_merge_log` task attribution (`ON CONFLICT DO UPDATE` + `context.WithoutCancel`), and fixed macOS `DeskProcessShutdown` quit hang and restart cleanup cancellation (`DeskProcessLifecycle.swift`).
- **Darker Native macOS Spotlight Backdrop:** Switched `SearchBackdrop` (`macos/Sources/VernierSearchPreview.swift`) from `.popover` to `.hudWindow` with an appearance-adaptive translucent `windowBackgroundColor` tint (`darkAqua` vs `aqua`) and updated `SpotlightTests.swift`.
- **Parallel Mock `mergiraf` Timeout Test Stability:** Stabilized the mock `mergiraf` timeout fixture in `internal/gitcheck/merge/structural_test.go` under parallel macOS test load.

## [v0.5.2]

Vernier v0.5.2 introduces the responsive "Today" shift activity timeline, Archify architecture inspection tools, linear multi-commit Pair verification, and the Quiet Precision / Warm Graphite design system with theme-adaptive color-coding across all 12 themes. It accelerates state reads and `A4` merges, adds the ACP stdlib client foundation (`ADR-0032`), resolves all 14 GitHub Dependabot and 31 `bun audit` alerts, reconciles all 32 ADRs, 6 OpenSpec specifications, embedded skills, diagrams, and PDF guides, and polishes native macOS Spotlight, the floating audio recorder, 9-locale macOS localization, Docker/CI pipelines, Biome lint (`0/0`), and Go/E2E test stability.

### Added

- **"Today" Shift Activity Overlay (`S`):** Restored the Today toolbar button and added `TodayShiftOverlay` backed by `GET /api/reports/activity-timeline`, featuring a responsive 1:1 SVG concurrency and rolling commit-rate step-area chart, live mouse/slider scrubbing, hourly delivery breakdown, Today Spotlight action, and shift friction summary across all 9 locales.
- **Archify Graph Exploration & Structural Metrics:** Added BFS reachability (`Upstream` / `Downstream` / `Both`), `A -> B` Route Probe, Kind Lens, full 24-component C4 layout, and pinned code excerpts via `GET /api/git/file` in the Web Graph overlay, plus `max_nesting` / `-max-nesting` in `vrn agent arch check -erosion` and `structural_diagnostics` in `reflexion`.
- **Linear Multi-Commit Pair Verification:** Added full linear `base..tip` range inspection (`pair_result_range`, `tree_sha`, per-commit path enforcement, pre-accept commit list and `diff --stat` preview, and scoped merge coverage with pre-merge re-verification and strict legacy compatibility).
- **UI Design System Concept & Theme-Adaptive Color-Coding:** Added [docs/concepts/ui-design-system.md](docs/concepts/ui-design-system.md) (RU/EN), softened `--primary` to Warm Graphite (`oklch(0.36 0.010 260)`), harmonized `--l1..l4` / `--c4` semantic tokens across all 12 themes, and removed hardcoded emerald/amber colors from `TodayShiftChart`, `DeskCommands`, and `MermaidBlock`.
- **ACP Wave 1 Foundation (`ADR-0032`):** Added `ADR-0032` and the zero-dependency leaf package `internal/coordinator/acp` implementing the JSON-RPC 2.0 ACP client protocol for future coordinator harness integration.
- **Modular macOS Floating Recorder & System Audio Capture:** Extracted `VernierFloatingRecorder.swift` and `VernierSystemAudioRecorder.swift` (Core Audio Process Tap) from `VernierMeetingRecorder.swift`, keeping the transcription window coordinator focused and adding settings dialog labels/validation and `Cmd+=` zoom.

### Changed

- **Faster State Reads, `A4` Merge Policy & Background Merges:** Added SQL-level `state_summary.sql` and a `rev`-keyed `singleflight` cache for `GET /api/state`, introduced `paths`-scoped `.vernier/policy.yaml` rules that filter `A4` checks by `DiffStats` with isolated proof caching, and switched single-task Web UI merges to non-blocking `background: true` polling (`GET /api/commands/{id}`) with per-task progress tracking.
- **Sliding Desk, Native Spotlight & 9-Locale macOS Polish:** Redesigned `AgentWorkspace` and `VernierCaliperBar`, removed the redundant in-app Web `Cmd+K` overlay while keeping native macOS Spotlight (`window.__vernierSpotlight`) and Stream filter, extracted `VernierAgentProcessProbe.swift` from `VernierApp.swift` (`<500L`), localized native macOS modules and Widget/Share extensions across all 9 locales (`208` keys), added `Cmd+Shift+Z` Redo, reduced-motion boot screen CSS, pipe handle cleanup, and menu item validation, and restored the acyclic `0`-outdegree `ui-kit` DAG.
- **Security, Docker & CI Pipeline Hardening:** Resolved all 14 GitHub Dependabot alerts and 31 `bun audit` findings (`orval@^8.54.0`, `vitepress@^1.6.4`, `mermaid@^12.4.1`, `vite@^6.4.6`, `ulikunitz/xz@v0.5.18`, `rardecode/v2@v2.4.6`, `mholt/archives@v0.1.5`) with `.github/dependabot.yml`, added a multi-stage Bun UI build to `Dockerfile`, trimmed `desk-browser-report` artifact uploads to failures, and added extension tests to `release.yml`.
- **Full Skills, ADR, OpenSpec, Diagrams, CLI & Legacy Hygiene:** Synchronized `skills/vernier/`, CLI `completion`/`help`, `Makefile` (`arch-check`, `macos-test`), `.vernier/policy.yaml`, `pagesgen` logo/CSS, all 32 ADRs, all 6 OpenSpec specifications (`159` requirements, `300` scenarios, `68` traces), `docs/diagrams/atlas.html`, and all `output/pdf/` guides; removed legacy `pagesgen`, `goldmark`, `experiments/`, 107 obsolete i18n keys, `CTX` branding tails, and all 20 Biome lint errors and 5 warnings (`0/0`).

### Fixed

- **Single-Click Merge Feedback & Stable Split Button:** Wired `mergingTaskKeys` into `SlidingDesk` and `useDeskThread`, guarded duplicate merge triggers across footer, hotkey `A`, Diff pane, and confirmation dialogs, kept the Merge split button in `primary` styling with `active:scale-100` during `isMerging` to eliminate right-border flash, and refreshed state unconditionally after background merges.
- **Native macOS Spotlight Glass & System Theme:** Switched `SearchBackdrop` to `material = .popover` with a clean 9-slice `maskImage` (removing conflicting `layer.masksToBounds` and muddy default tint), bound `SpotlightWindow` exclusively to the macOS system appearance (`panel.appearance = nil`), fixed `SearchBackdrop` observer cleanup in `deinit`, and fixed `TodayShiftChart` scrubbing and `GraphOverlay` click propagation.
- **Go, E2E & Release Stability:** Fixed `locale_test.go` (`A1-A3`) and `mcp_test.go` (`proposed` ADR fixture), isolated all remaining integration `HOME` fixtures via `newIsolatedMergeFixture`, split `demo_test.go` and hardened CPU-bound test timeouts, updated E2E `#day` fixtures, fixed `vrn version` (`ctx` -> `vrn`), and hardened `vrn hook` `pre_push` and `hdiutil` retries in `macos/build-dmg.sh` and `bundle-postgres.sh`.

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
