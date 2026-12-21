---
status: accepted
affects_c4: [agent, desk, desk-orchestration, spec-catalog, skill-catalog, ui-api, ui-desk, ui-hq, macos-shell]
capabilities: [work-review, worktree-git, spec-governance]
---

# ADR-0030: Guided Onboarding, Read-Only Environment Diagnostics, and Safe Repository Bootstrap

## Summary in Four Rules

1. **Strictly read-only on repository open.** Opening any repository in Vernier Desk or `Vernier.app` NEVER writes files into the repository, `.git/info/exclude`, `.git/hooks/`, or `~/.vernier/runners.yaml`. `GET /api/onboarding/status` is purely observational and operator-only (`403 Forbidden` for agent tokens).
2. **Four independent readiness steps with explicit operator confirmation.** Onboarding separates (1) operator preferences and starting Control Level (`A0 | A1 | A2`, where `A3` remains operator-only by default at starting levels `A0`–`A2`; explicit `A3`/`A4` opt-in is defined in the Addendum of [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md)), (2) local user environment outside the repo (CLI in `PATH`, embedded agent skills/rules sync, and detected AI runners), (3) repository initialization with mandatory `--dry-run` preview before applying either `local_only` (`.git/info/exclude`, zero Git diff) or `tracked` scaffold, and (4) zero-risk quick start (Demo Sandbox and idempotent 3-part C4/ADR/OpenSpec project preparation task).
3. **Non-intrusive dismissal and zero noise on ready repositories.** Initialized and ready repositories (such as `vernier` itself) never display blocking onboarding modals. When only skills drift after a Vernier update, the header surfaces a single compact, dismissible 1-click sync chip. Operators may skip onboarding per repository (persisted in `~/.vernier/repos/<slug>`) and reopen Setup anytime from the header, command palette, or native macOS bridge.
4. **Native macOS CLI install bridge and 9-locale parity.** Inside `Vernier.app`, the trusted loopback `WKWebView` bridge (`vernierInstallCLI`) exposes 1-click installation of bundled `vrn` / `vrn-agent` / `vrn-desk` symlinks into `~/.local/bin` via `DeskProcessManager.installCLIToLocalBin()`, while every onboarding surface adheres to Quiet Precision ([ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)) and full 9-locale parity ([ADR-0028](ADR-0028-i18n-and-multilingual-docs.md)).

## Context

New open-source users opening Vernier for the first time — or existing operators opening an uninitialized ("bare") Git repository — face four distinct setup gaps:

1. **Local environment outside the repo:** `vrn` and `vrn-agent` may not yet be linked into `PATH`, embedded agent skills (`skills/vernier`) may be missing or drifted across installed AI coding tools (`codex`, `claude`, `agy`, `gemini`), and `~/.vernier/runners.yaml` may not yet be seeded.
2. **Immediate preference and trust calibration:** first-time operators need immediate access to interface language (all 9 locales), theme presets, and their starting Approval Gate Control Level (`A0`, `A1`, or `A2`, with explicit clarity that `A3` remains operator-only by default at `A0`–`A2`; explicit `A3`/`A4` opt-in is defined in the Addendum of [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md)).
3. **Repository initialization anxiety in shared team repos:** silently creating `.vernier/`, `openspec/`, or `docs/adr/` on open would dirty `git status` in someone else's repository and violate the no-surprise craft invariant ([ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).
4. **Cold-start orientation:** without a zero-risk sandbox (`vrn demo --open`) and a concrete first task to verify generated C4 boundaries, starter ADRs, and OpenSpec contracts, new users do not immediately experience Vernier's spec-driven review loop.

This decision builds on [ADR-0006](ADR-0006-hooks-and-cli-split.md), [ADR-0019](ADR-0019-zero-config-postgres-and-demo.md), [ADR-0020](ADR-0020-macos-desktop-app-and-dmg.md), [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0028](ADR-0028-i18n-and-multilingual-docs.md), and [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md).

## Decision

### 1. Operator-Only Onboarding API (`desk`, `ui-api`)

Vernier Desk exposes five strictly operator-only endpoints (`RoleOperator`; agent tokens receive `403 Forbidden`):

| Endpoint | Semantics | Write Boundary |
| :--- | :--- | :--- |
| `GET /api/onboarding/status` | Read-only diagnostic snapshot of CLI `PATH`, embedded skills freshness across detected tools, local AI runners & `~/.vernier/runners.yaml`, repository readiness (C4/ADR/OpenSpec/hooks, stack scan), control level, and first-run prepare task. | Strictly read-only (zero writes). |
| `POST /api/onboarding/setup-skills` | Explicitly installs or syncs embedded Vernier skills/rules (`skills/vernier`) and non-destructively seeds `~/.vernier/runners.yaml` with detected runners and optional default profile. | User home config only (`~/.codex`, `~/.claude`, `~/.gemini`, `~/.vernier`). |
| `POST /api/onboarding/init-repo` | With `dry_run: true`, returns exact planned file actions, previews, detected stack, C4 component candidates, and `.git/info/exclude` impact without writing. With `dry_run: false`, applies `local_only` (shadow mode via `.git/info/exclude`) or `tracked` scaffold (`openspec/`, `docs/adr/`, optional managed Git hooks). | Active non-demo repository only, after explicit operator confirmation. |
| `POST /api/onboarding/prepare-project` | Idempotently creates a 3-part first-run analysis task (`R1` C4 map verification, `R2` starter ADRs, `R3` initial OpenSpec contracts) marked with `[vrn-onboarding:prepare-project]`. | Local Desk PostgreSQL state only. |
| `POST /api/onboarding/dismiss` | Persists or clears per-repository onboarding prompt dismissal under `~/.vernier/repos/<slug>`. | User home state only (zero repo writes). |

### 2. Guided Onboarding UI and Craft Invariants (`ui-desk`, `ui-hq`)

- **Component ownership:** Onboarding UI modules live under `web/src/features/onboarding/` inside C4 component `ui-desk` and consume generated Orval React Query hooks from `ui-api` and Control Level controls from `ui-hq`.
- **Mandatory dry-run gate:** In Step 3 (Repository Initialization), the Apply button remains disabled until the operator runs a dry-run preview matching the currently selected `(mode, bootstrap_c4, include_git_hooks)` configuration. Changing any option invalidates the preview and re-locks Apply.
- **ADR-0029 gate fidelity:** The starting Control Level picker exposes `A0`, `A1`, and `A2` with a callout that `A3` remains operator-only by default at starting levels `A0`–`A2` (explicit `A3`/`A4` opt-in is defined in the Addendum of [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md)) and never uses `L0-L4` terminology for approval gates.
- **ADR-0025 quiet precision:** Onboarding uses four flat single-border `DisclosureSection` groups with hairline `divide-y` rows, zero card-in-card nesting, ordinary keyboard punctuation, and zero decorative emoji.
- **Non-intrusive lifecycle:** Auto-display triggers only when `dataMode === "live"`, `liveReady === true`, `!status.ready`, `!status.repo.is_demo`, `!status.repo.dismissed`, and `status.needs_onboarding === true`. When the repo is ready/dismissed and only skills drifted, `WorkspaceRail` renders a compact dismissible 1-click sync chip (`OnboardingSkillsDriftChip`).

### 3. macOS Native CLI Install Bridge (`macos-shell`, `ui-desk`)

- `macos/Sources/VernierOnboardingBridge.swift` registers script message handler `vernierInstallCLI` on `VernierProjectWindowController` (guarded by `isTrustedLoopbackDeskMessage`, matching `vernierRebuildApp`).
- Action `"status"` inspects `~/.local/bin/vrn` and `~/.local/bin/vrn-agent` read-only and reports `{ ok, action, installed, cli_path, agent_path, bin_dir, can_install, from_dmg }` via `window.__vernierNativeCLIStatus` and `CustomEvent("vernierCLIStatus")`.
- Action `"install"` invokes `DeskProcessManager.installCLIToLocalBin()` to symlink bundled `vrn`, `vrn-agent`, and `vrn-desk` into `~/.local/bin` and returns the structured outcome back to the Web UI so onboarding refreshes status immediately.

### 4. CLI Support and Full Localization (`agent`, `skill-catalog`)

- `vrn init --local-only` and `vrn setup` mirror the exact shadow-exclude and skill-sync semantics for terminal-first workflows.
- All onboarding UI strings ship across all 9 locales (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) enforced by `web/test/i18n-parity.test.ts`.

## Considered Alternatives

| Area | Rejected Alternative | Reason for Rejection | Selected Approach |
| :--- | :--- | :--- | :--- |
| **Repo bootstrap timing** | Auto-run `vrn init` silently when opening an uninitialized repo | Dirties third-party or shared team repositories without consent; violates ADR-0025 honesty invariant. | Strictly read-only diagnostics on open; mandatory `--dry-run` preview before explicit `local_only` or `tracked` apply. |
| **Modal blocking** | Full-screen blocking wizard on every launch until all checks pass | Interrupts experienced operators on ready repositories like `vernier` and slows down daily workflow. | Never auto-show when `ready=true`, `is_demo=true`, or `dismissed=true`; compact dismissible chip for skills drift only. |
| **CLI installation from Web UI** | Execute shell installers from `vrn-desk` HTTP endpoints | Expands server privilege surface for PATH/symlink mutations inside macOS app bundles. | Delegate 1-click `~/.local/bin` symlinking to trusted loopback `Vernier.app` `WKWebView` bridge (`vernierInstallCLI`) and show copyable CLI command outside macOS. |

## Consequences

- **Positive:** First-time OSS users can configure language, theme, Control Level, CLI, skills, runners, and either a zero-diff local-only or tracked repo scaffold in minutes without surprise file mutations.
- **Positive:** Existing repositories like `vernier` see zero modal interruption while gaining 1-click remediation when skills drift after upgrades.
- **Trade-off:** Maintaining the mandatory dry-run preview signature adds one extra click before repository initialization, which is an intentional safety invariant.
