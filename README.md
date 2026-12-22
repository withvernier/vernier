# Vernier

**English** | [Russian](README.ru.md) | [Docs Portal](https://withvernier.github.io/vernier/) | [Releases](https://github.com/withvernier/vernier/releases)

[![CI](https://github.com/withvernier/vernier/actions/workflows/ci.yml/badge.svg)](https://github.com/withvernier/vernier/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/withvernier/vernier)](https://github.com/withvernier/vernier/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Docs](https://github.com/withvernier/vernier/actions/workflows/pages.yml/badge.svg)](https://withvernier.github.io/vernier/)

**Vernier `v0.6.2`** is a local-first workspace and decision cockpit for building software with AI coding agents on local PostgreSQL 17 (`127.0.0.1`). Code generation is cheap; the real scarcity is operator attention, cognitive clarity, and justified trust when coordinating parallel AI agents. Vernier grounds that trust in five architectural pillars:

- **A0-as-Oracle, LLM-as-Advisor ([ADR-0033](docs/adr/ADR-0033-a0-oracle-and-escape-hatch.md), [ADR-0036](docs/adr/ADR-0036-diff-scoped-mutation-gate.md), [ADR-0044](docs/adr/ADR-0044-openspec-invariants-and-holdout-checks.md)):** independent read-only `Evaluator` pinned to exact `tree_sha` with canonical `EvidenceSHA256`, anti-cheat `test-guard` and `prod_diff` verification, a fail-closed diff-scoped Go AST mutation gate (`-mutate`) with surviving-mutant highlights in `DiffSheet`, the blameless `spec_test_conflict` escape hatch, 16 verified system invariants (`INV-001..INV-016`), and frozen `holdout`/`canary`/`ProtectedPaths` enforcement.
- **Dual-contour architecture & Agent-First Observability ([ADR-0034](docs/adr/ADR-0034-human-oversight-and-diff-flow.md), [ADR-0037](docs/adr/ADR-0037-dual-contour-arch-antifragmentation.md), [ADR-0045](docs/adr/ADR-0045-working-set-dual-projection-graph.md), [ADR-0048](docs/adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md), [ADR-0049](docs/adr/ADR-0049-deterministic-episode-trace-and-guided-exit-interview.md)):** stable, budget-governed code (`4` containers, `23` C4 components, `49` ADRs, `8` OpenSpec specs / `172` requirements / `328` scenarios / `16` `INV-*`, `116` traces; erosion caps `<=600L/file`, `<=120L/func`, `max_nesting<=7`, `max_cognitive_complexity<=60`) paired with immutable `Commit Fact Sheet`, `run_telemetry` Run Ledger, deterministic `EpisodeTrace` + process grounding + `Guided Exit Interview`, and live projections: `DiffSheet` (Architectural Flow Order, Intent Drift, fact pill, `[` / `]` filters, surviving mutants), `GraphOverlay` (Working-Set + 340 px Node Inspector + Code Pin), and `KnowledgeOverlay` / `C4NodeSheet` (live `INV-*`).
- **Deterministic parallel waves ([ADR-0035](docs/adr/ADR-0035-wave-conventions-and-dag-scheduling.md), [ADR-0039](docs/adr/ADR-0039-cache-aware-context-prefix.md), [ADR-0040](docs/adr/ADR-0040-blob-oid-ast-cache.md), [ADR-0042](docs/adr/ADR-0042-acp-wave2-client-gatekeeper.md)):** isolated Git worktrees + server-enforced `check-write`, visual `Wave Plan Preview` (`POST /api/waves/plan`, conflict-free DAG layers + immutable `Shared Convention Block` placed in a cache-aware stable prompt KV-prefix with `L0` chronicle index in `dynamic_tail`), content-addressed `BlobOutlineCache`, and live **ACP Runner + write-time Gatekeeper + LoopDetector + read-only MCP**.
- **Safe merging, backup and self-healing ([ADR-0038](docs/adr/ADR-0038-speculative-batch-bisection-and-blrd.md), [ADR-0041](docs/adr/ADR-0041-structural-threeway-merge-mergiraf.md)):** contactless `git merge-tree`, optional structural 3-way merge (`mergiraf`, `VRN_STRUCTURAL_MERGE=1`) with fail-safe fallback, BLRD safe sub-batch previews (`BatchMergeDialog`, `POST /api/git/merge-batch/plan`), proof-carrying binary bisection `BisectBatch` (`O(log N)` with the `probe(Passed) == true` invariant), and single-file `.vrnbak` backup & restore (`vrn-desk backup -file` and `/api/backup/{export,verify,restore}`).
- **Orthogonal 2D autonomy and Quiet Precision ([ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md), [ADR-0046](docs/adr/ADR-0046-orthogonal-autonomy-axes.md), [ADR-0047](docs/adr/ADR-0047-product-boundaries-and-non-goals.md), [ADR-0048](docs/adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md)):** independent two-axis controls (`auto_stage` x `max_auto_risk`, `merge_target_mode`, `waveBudget` `0..500`), objective `Hedwig` agent-reliability calibration without human surveillance, `TodayShiftOverlay` (`S` -- `TodayShiftAgentHealth` + shift top-friction analytics with 1-click task creation), configurable `project.task_prefix`, 12 adaptive OKLCH themes (WCAG AA+), 9 UI locales (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`), and native macOS Spotlight (`.hudWindow`).

[Documentation Map](docs/README.md) | [CLI Reference](docs/agent.md) | [Changelog](CHANGELOG.md) | [Release Guide](docs/en/guide/release.md) | [Presentation (PDF)](output/pdf/vernier-presentation.pdf)

## Quick Start

### 1. Install the macOS app or verified CLI binaries

**macOS desktop app:** download `Vernier-<version>-<arch>.dmg` from the latest [GitHub Release](https://github.com/withvernier/vernier/releases), open it, and drag `Vernier.app` into **Applications**. It bundles the desktop UI, CLI tools, and portable PostgreSQL 17 with zero extra setup.

**CLI installer (macOS / Linux):** download the installer from the latest [GitHub Release](https://github.com/withvernier/vernier/releases), inspect it, and run it. It verifies SHA-256 checksums against `checksums.txt` and installs `vrn` and `vrn-desk` into `~/.local/bin`:

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
```

### 2. Try the interactive demo workspace

Explore Sliding Desk in a clean sandbox repository with zero manual PostgreSQL setup (Vernier uses a local PostgreSQL 17 if installed, or downloads a SHA-256-verified portable runtime on demand):

```sh
vrn demo --open
```

### 3. Build from source or connect your repository

Building from source requires Go 1.26.10+, Bun 1.2+, Git 2.38+, and Make:

```sh
git clone https://github.com/withvernier/vernier.git
cd vernier

# Build CLI and local server (bin/vrn, bin/vrn-agent, bin/vrn-desk)
make build
./bin/vrn setup --install-bin

# Optional (macOS): build self-contained Vernier.app (UI + binaries + PG17) into /Applications
make macos-install
```

To connect an existing repository:

```sh
vrn setup
vrn init --git-hooks
vrn doctor
```

See the full walkthrough in [Getting Started](docs/en/guide/getting-started.md) and [macOS Desktop App](docs/en/guide/macos-app.md).

## How It Works

1. **Plan and schedule deterministic waves.** Define the task, split work into verifiable parts (`R1..Rk`), declare exact allowed write paths (`-path`), and list required checks (`-check`). The [Chief Coordinator](docs/en/guide/coordinator.md) previews conflict-free DAG layers and builds an immutable `Shared Convention Block` (`POST /api/waves/plan`, [ADR-0035](docs/adr/ADR-0035-wave-conventions-and-dag-scheduling.md)) placed in a cache-aware stable prompt prefix ([ADR-0039](docs/adr/ADR-0039-cache-aware-context-prefix.md)), while `BlobOutlineCache` ([ADR-0040](docs/adr/ADR-0040-blob-oid-ast-cache.md)) accelerates AST outlines. Autonomy is governed along two orthogonal axes (`auto_stage` x `max_auto_risk`, [ADR-0046](docs/adr/ADR-0046-orthogonal-autonomy-axes.md)) with objective `Hedwig` agent-reliability calibration ([ADR-0048](docs/adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md)), keeping deterministic `A0` checks mandatory on every level.
2. **Isolate execution and keep architecture aligned.** Each agent runs inside its own Git worktree under server-enforced write scopes (`check-write`), lifecycle [hooks and access policies](SECURITY.md) (`SessionLedger`), or the live ACP Runner with write-time `Gatekeeper`, `LoopDetector`, and read-only MCP enforcement ([ADR-0032](docs/adr/ADR-0032-acp-transport-and-coordinator-client.md), [ADR-0042](docs/adr/ADR-0042-acp-wave2-client-gatekeeper.md)). Context depth (`--tier l0|l1|l2`) stays separate from autonomy controls (`auto_stage` x `max_auto_risk`). Local search runs inside PostgreSQL 17 ([ADR-0026](docs/adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)), while the [C4 architecture map](docs/architecture/c4.md), dual-contour erosion/reflexion checks ([ADR-0037](docs/adr/ADR-0037-dual-contour-arch-antifragmentation.md)), and Working-Set `RealityGraph` projections ([ADR-0045](docs/adr/ADR-0045-working-set-dual-projection-graph.md)) keep code within declared boundaries.
3. **Verify independently, review clearly, and merge safely.** Under A0-as-Oracle ([ADR-0033](docs/adr/ADR-0033-a0-oracle-and-escape-hatch.md)), `vrn agent evaluate` runs required checks, frozen `holdout`/`canary`/`ProtectedPaths` checks ([ADR-0044](docs/adr/ADR-0044-openspec-invariants-and-holdout-checks.md)), anti-cheat `test-guard`/`prod_diff`, and optional diff-scoped Go AST mutation testing (`-mutate`, [ADR-0036](docs/adr/ADR-0036-diff-scoped-mutation-gate.md)) in a clean read-only checkout pinned to `tree_sha` with `EvidenceSHA256`, while `spec_test_conflict` provides a blameless escape hatch. Each run records an immutable `Commit Fact Sheet` and `run_telemetry` Run Ledger ([ADR-0048](docs/adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md)) plus a deterministic `EpisodeTrace` and optional `Guided Exit Interview` ([ADR-0049](docs/adr/ADR-0049-deterministic-episode-trace-and-guided-exit-interview.md)). In [Sliding Desk](docs/en/guide/sliding-desk.md) ([ADR-0025](docs/adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md), [ADR-0034](docs/adr/ADR-0034-human-oversight-and-diff-flow.md)), review Architectural Flow diffs, Intent Drift banners, Commit Fact Sheet pills, surviving-mutant badges, and `TodayShiftAgentHealth` without losing scroll position, approve parts independently, and merge via contactless `git merge-tree`, optional `mergiraf` structural 3-way merge ([ADR-0041](docs/adr/ADR-0041-structural-threeway-merge-mergiraf.md)), BLRD safe sub-batch previews, and `O(log N)` `BisectBatch` isolation ([ADR-0038](docs/adr/ADR-0038-speculative-batch-bisection-and-blrd.md)).

Vernier `v0.6.2` contracts live in [OpenSpec](openspec/README.md) (8 capability specs, 172 requirements, 328 scenarios, 16 verified `INV-001..INV-016` invariants), the [C4 architecture manifest](openspec/architecture.yaml) (4 containers, 23 components, 116 code-to-test traces), and the [ADR registry](docs/adr/README.md) (49 accepted architecture decision records through `ADR-0049` -- including [ADR-0033](docs/adr/ADR-0033-a0-oracle-and-escape-hatch.md) for A0-as-Oracle and `spec_test_conflict`, [ADR-0034](docs/adr/ADR-0034-human-oversight-and-diff-flow.md) for diff flow and intent drift, [ADR-0035](docs/adr/ADR-0035-wave-conventions-and-dag-scheduling.md) for wave DAG scheduling, [ADR-0036](docs/adr/ADR-0036-diff-scoped-mutation-gate.md) for diff-scoped mutation gating, [ADR-0037](docs/adr/ADR-0037-dual-contour-arch-antifragmentation.md) for dual-contour risk and anti-fragmentation, [ADR-0038](docs/adr/ADR-0038-speculative-batch-bisection-and-blrd.md) for `BisectBatch` and BLRD, [ADR-0039](docs/adr/ADR-0039-cache-aware-context-prefix.md) and [ADR-0040](docs/adr/ADR-0040-blob-oid-ast-cache.md) for prompt-prefix and Blob-OID caching, [ADR-0041](docs/adr/ADR-0041-structural-threeway-merge-mergiraf.md) for `mergiraf` structural merge, [ADR-0042](docs/adr/ADR-0042-acp-wave2-client-gatekeeper.md) for the ACP Gatekeeper, [ADR-0044](docs/adr/ADR-0044-openspec-invariants-and-holdout-checks.md) for `INV-*` invariants and holdout checks, [ADR-0045](docs/adr/ADR-0045-working-set-dual-projection-graph.md) for the Working-Set dual-projection graph, [ADR-0046](docs/adr/ADR-0046-orthogonal-autonomy-axes.md) for 2D orthogonal autonomy, [ADR-0047](docs/adr/ADR-0047-product-boundaries-and-non-goals.md) for product boundaries, [ADR-0048](docs/adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md) for Agent-First Observability and Commit Fact Sheet, and [ADR-0049](docs/adr/ADR-0049-deterministic-episode-trace-and-guided-exit-interview.md) for `EpisodeTrace` and `Guided Exit Interview`).

## Documentation Map (Diataxis)

| Section | Purpose | Links |
| :--- | :--- | :--- |
| **Navigator** | Single entry point by role and workflow | [Documentation Map (`docs/README.md`)](docs/README.md), [Docs Portal](https://withvernier.github.io/vernier/) |
| **Guides (`docs/en/guide/`, `docs/guide/`)** | Step-by-step quick start, Sliding Desk, Coordinator, macOS app, external signals, Jira, `.eml` import | [Getting Started](docs/en/guide/getting-started.md), [Sliding Desk](docs/en/guide/sliding-desk.md), [Coordinator](docs/en/guide/coordinator.md), [External Signals](docs/en/guide/external-signals.md), [CLI Reference (`vrn` / `vrn agent`)](docs/agent.md), [Agent Skill (`vernier`)](skills/vernier/SKILL.md) |
| **Concepts (`docs/en/concepts/`, `docs/concepts/`)** | A0-A4 approval gates, Control Level, independent acceptance, untrusted data protection, `RealityGraph`, spatial navigation | [Overview (EN)](docs/en/concepts/overview.md), [Concepts (`docs/concepts/`)](docs/concepts/), [C4 Architecture](docs/architecture/c4.md), [Data Model](docs/data-model.md) |
| **Research (`docs/research/`)** | Peer-reviewed foundations, SDD analysis, comparison, and architecture evolution | [Research (`docs/research/`)](docs/research/), [Comparison](docs/comparison.md), [Knowledge Reconciliation](docs/knowledge-reconciliation.md) |
| **Print Guides & PDFs (`output/pdf/`)** | Printable references and 16:9 architecture deck | [Presentation (16:9, 12 slides)](output/pdf/vernier-presentation.pdf), [Work Context & Graph (6 pages)](output/pdf/vernier-work-context.pdf), [Atlas (18 pages)](output/pdf/vernier-atlas.pdf), [Data Model (14 pages)](output/pdf/vernier-data-model.pdf) |
| **Reference & Contributing (`docs/dev/`)** | Codebase map, `Makefile`, API/live streams/MCP, Web UI internals, hooks, and merge checks | [Engineering Portal (`docs/dev/`)](docs/dev/index.md), [Contributing (`CONTRIBUTING`)](CONTRIBUTING.md), [Security (`SECURITY`)](SECURITY.md) |

## Build and Test

```sh
make build           # build bin/vrn, bin/vrn-agent, and bin/vrn-desk (with embedded Web UI)
make sqlc            # generate typed database queries from SQL definitions
make dogfood         # build, install vrn/skills, run vrn init --git-hooks, vrn doctor, and sync Vernier.app (macOS)
make macos-install   # build standalone Vernier.app (UI + vrn* + PG17) and install into /Applications
make macos-sync      # fast in-place update of /Applications/Vernier.app (~5s, skips re-copying PG17)
make macos-dmg       # package dist/Vernier-<version>-<arch>.dmg (bundles PostgreSQL 17 by default)
make test            # run Go vet and race tests, docs generator tests, and Web UI checks
make spec-validate   # validate OpenSpec specs, architecture manifest, and ADRs
make arch-check      # verify C4 component boundaries and architecture drift checks
make pages           # build the documentation portal and verify there are no broken links
```

For contributor guidelines, worktree conventions, API code generation, and visual checks, see [`CONTRIBUTING.md`](CONTRIBUTING.md) and [`docs/dev/development.md`](docs/dev/development.md).

## License

[MIT](LICENSE). Copyright (c) 2026 Vernier Authors.
