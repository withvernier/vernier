# Vernier Documentation

Welcome to the central documentation map for **Vernier** -- a local-first workspace and decision cockpit for building software with AI coding agents.

Documentation follows the **Diataxis** structure (tutorials, how-to guides, conceptual explanations, and engineering references), paired with a research library and indexed both **by role** and **by section**.

## First 5 Minutes

1. **Launch locally:** open `Vernier.app` on macOS or run `vrn demo --open` to explore Sliding Desk in an isolated sandbox with zero manual PostgreSQL setup.
2. **Walk through 4-tab onboarding:** check Appearance (theme and `A0-A4` Control Level), Environment (CLI, skills, runners), Repository (`--dry-run` preview, local-only or tracked mode), and Quick Start.
3. **Follow the walkthrough:** continue with [Getting Started](en/guide/getting-started.md) ([RU](guide/getting-started.md)) for your first proposal-to-acceptance cycle.

---

## Navigation by Role

Choose your role to jump straight to the right reading path:

| Role | Start Here | Daily Reference |
| :--- | :--- | :--- |
| **Developer** | [Getting Started](en/guide/getting-started.md) | [Sliding Desk Guide](en/guide/sliding-desk.md), [`vrn agent` CLI Reference](agent.md), [External Signals](en/guide/external-signals.md), [Workflow Scenarios](scenarios.md) |
| **Architect** | [Overview & 5 Context Layers](en/concepts/overview.md) | [C4 Architecture](architecture/c4.md), [RealityGraph](en/concepts/reality-graph.md), [Spatial Navigation](en/concepts/spatial-navigation.md), [UI Design System](en/concepts/ui-design-system.md), [ADR Registry (0001-0045)](adr/README.md), [C4 Manifest](../openspec/architecture.yaml), [OpenSpec](../openspec/README.md) |
| **Reviewer** | [Sliding Desk Guide](en/guide/sliding-desk.md) | [External Signals & `!=`](en/guide/external-signals.md), [Trust & Claims](en/concepts/trust-and-claims.md), [Control Level A0-A4 (ADR-0029)](adr/ADR-0029-control-level-and-a0-a4-gates.md), [Merge Checks](dev/merge-checks.md) |
| **Agent Integrator** | [`vrn agent` CLI Reference](agent.md) | [HTTP API, Live Streams & MCP](dev/api-and-mcp.md), [Security & Lifecycle Hooks](dev/security-and-hooks.md), [External Signals](en/guide/external-signals.md), [`.eml` Mail Import](maildrop.md), [Jira Integration](jira.md), [Vernier Skill (`SKILL.md`)](../skills/vernier/SKILL.md) |
| **Contributor** | [Engineering Portal](dev/index.md) | [Codebase Map](dev/codebase.md), [Local Development](dev/development.md), [Sliding Desk Web UI](dev/web-ui.md), [PG17 Data Model](data-model.md), [Contributing](../CONTRIBUTING.md), [Security Policy](../SECURITY.md) |

---

## Diataxis Quadrants and Research Map

### 1. Tutorials and How-To Guides (`en/guide/`, `guide/`)

Step-by-step instructions and practical workflows (English guides under `en/guide/`, Russian counterparts under `guide/`):

| Document | Diataxis Type | Summary |
| :--- | :---: | :--- |
| **[Getting Started](en/guide/getting-started.md)** ([RU](guide/getting-started.md)) | Tutorial | Installing via `.dmg`, CLI installer, or source, read-only first run, `vrn demo --open`, and your first end-to-end review cycle. |
| **[Working in Sliding Desk](en/guide/sliding-desk.md)** ([RU](guide/sliding-desk.md)) | How-to | Stream lanes, 5 collapsible task cards, clean Diff sheet, live flow connectors, persistent task trails, interactive C4 map (24 components), live Graph (`G`), 9 UI languages (`ADR-0028`), native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`) + Stream filter (`/`), and deep links. |
| **[Chief Coordinator](en/guide/coordinator.md)** ([RU](guide/coordinator.md)) | How-to | Running non-overlapping work in parallel, day-grouped session rail, bottom live agents dock, global Settings dialog, live streaming chat and cancellation, cumulative Control Level `A0-A4`, and decision cards (`ADR-0029`). |
| **[macOS Desktop App (`Vernier.app`)](en/guide/macos-app.md)** ([RU](guide/macos-app.md)) | How-to | Standalone `.dmg` with portable PostgreSQL 17, 4-tab guided onboarding, `make macos-install`, 5-second `make macos-sync`, plus [macOS Search, Deep Links & Shortcuts](macos-automation.md) and [Widget & Share Extension](macos-extensions.md). |
| **[External Signals & Quarantine](en/guide/external-signals.md)** ([RU](guide/external-signals.md)) | How-to | Importing `.eml` mail and external webhooks safely into quarantine, spotting contradictions (`!=`), and triaging claims in three actions (**Verify / Use / Dispute**). |
| **[Release & GitHub Pages](en/guide/release.md)** ([RU](guide/release.md)) | How-to | Building cross-platform CLI archives and macOS `.dmg` installers, verifying SHA-256 checksums, and deploying the docs portal. |
| [Local `.eml` Mail Import](maildrop.md) | How-to | Running `-maildir`, RFC 5322 email parsing, attachments, and import safety rules. |
| [Local Projects](local-projects.md), [Worktrees in Desk](workspace.md), [Docker](docker.md), [Jira](jira.md) | How-to | Connecting local repositories, opening part worktrees in your editor, running in containers, and publishing approved comments to Jira. |

### 2. Concepts and Explanations (`en/concepts/`, `concepts/`)

Design rationale explaining *why* Vernier works the way it does, architectural trade-offs, and core mental models:

| Document | ADR Scope | Summary |
| :--- | :---: | :--- |
| **[Vernier Overview & Philosophy](en/concepts/overview.md)** ([RU](concepts/overview.md)) | ADR-0001..0045 | Why structured specs matter for AI agents, cumulative **A0-A4** Control Level (`A3` operator-only by default at `A0-A2`, opt-in at `A3`/`A4`, mandatory `A0` machine checks, separate from `--tier l0/l1/l2`), Intervention Budget, and the 5 context layers. |
| **[Trust, Provenance & Claims](en/concepts/trust-and-claims.md)** ([RU](concepts/trust-and-claims.md)) | ADR-0011, ADR-0013 | Untrusted data protection, source provenance for external claims, change-aware verification, and incremental formalization. |
| **[Unified RealityGraph](en/concepts/reality-graph.md)** ([RU](concepts/reality-graph.md)) | ADR-0014 | 8 node types across 5 layers, 4 evidence levels, ADR-linked architecture drift checks, Graph Firewall, and anti-hub pruning. |
| **[Spatial Navigation & Dual-Lens Graph](en/concepts/spatial-navigation.md)** ([RU](concepts/spatial-navigation.md)) | ADR-0015 | Starting from any node (Architect / Developer / Reviewer), pinned Anchor sheet, component cards, and dual-lens Graph (`G` + `V`). |
| **[UI Concepts & Design System](en/concepts/ui-design-system.md)** ([RU](concepts/ui-design-system.md)) | ADR-0025, ADR-0028, ADR-0029 | Quiet Precision OKLCH surface depth, 12 theme-adaptive palettes, Warm Graphite `--primary`, semantic `A1-A4`/`C4` coding, 5 overlays, and native macOS Spotlight. |
| **[Coordinator Agent Architecture](en/concepts/coordinator-agent.md)** ([RU](concepts/coordinator-agent.md)) | ADR-0021, ADR-0029, ADR-0032 | Three-loop Chief of Staff design, zero-tool quarantined intake, ACP runner transport, live streaming and cancellation, event coalescing, and inline decision cards. |
| [Post-Merge Knowledge Reconciliation](knowledge-reconciliation.md), [Comparison with Classic CTX](comparison.md), [Simplification Notes](simplification.md) | -- | Keeping OpenSpec, ADRs, and C4 fresh after merges, how Vernier differs from its predecessor, and design simplification notes. |

### 3. Engineering Reference (`dev/`)

Technical specifications of the codebase, protocols, HTTP API, hooks, and verification checks for engineers and contributors:

| Document | Purpose |
| :--- | :--- |
| **[Engineering Index (`dev/index.md`)](dev/index.md)** | Central entry point for contributors and end-to-end task lifecycle diagram. |
| **[Codebase Map](dev/codebase.md)** | Layout of Go packages, docs generator, agent skills, Web UI, macOS shell, and docs portal. |
| **[Local Development](dev/development.md)** | PostgreSQL 17 setup, `Makefile` targets, race tests, Web UI build, architecture drift checks, and VitePress workflow. |
| **[HTTP API, Live Streams & MCP](dev/api-and-mcp.md)** | REST endpoints, operator/agent/connector auth boundaries, live event streams, and `/mcp` tools. |
| **[Security & Hooks](dev/security-and-hooks.md)** | 5-event `vrn hook` protocol, shell command checks, harness perimeter, test protection, and read-only verification. |
| **[Sliding Panes Desk Web UI](dev/web-ui.md)** | Frontend architecture, styling, embedded assets, 9-language localization gate, scroll stability, collision indicators, and visual testing. |
| **[Pre-Merge Checks](dev/merge-checks.md)** | A0-A4 approval contracts, per-task freshness and live Git validation, and local merge check policy. |
| **[CLI Reference (`docs/agent.md`)](agent.md)** | `vrn agent` commands, `inbox`/`watch` cursors, targeted subscriptions, and JSON payload examples. |
| **[Data Model](data-model.md)**, **[Libraries](libraries.md)**, **[Go Conventions](go.md)** | PostgreSQL 17 schema, built-in local search engine, dependency stack, and Go engineering rules. |

**Configuration Reference:**
- [Coordinator Configuration (`config-coordinator.md`)](config-coordinator.md) -- `~/.vernier/coordinator.yaml`, per-project overrides, and `VRN_COORDINATOR_*`.
- [Integrations & Indexing (`config-integrations.md`)](config-integrations.md) -- `integrations` settings in `~/.vernier/runtime.yaml`.
- [Check Policy (`config-policy.md`)](config-policy.md) -- `.vernier/policy.yaml` erosion and risk-routing rules.
- [Runtime Configuration (`config-runtime.md`)](config-runtime.md) -- `~/.vernier/runtime.yaml` schedules, backups, and owner-only permissions.
- [Build, Release & Installation Settings (`config-release.md`)](config-release.md) -- CI tool pins, release platforms, and macOS signing configuration.

### 4. C4 Architecture, OpenSpec Contracts & ADR Registry (`architecture/`, `adr/`, `../openspec/`)

Normative architectural artifacts validated automatically by `make spec-validate` and `make arch-check`:

- **[C4 Architecture (`architecture/c4.md`)](architecture/c4.md)** -- C1-C4 overview, container and component diagrams, and merge sequence. Also see [C4 method notes](c4.md), [interactive map](c4.html), [diagram atlas](diagrams/README.md), [16:9 presentation (PDF)](../output/pdf/vernier-presentation.pdf), and [source specs](specs/README.md).
- **[ADR Registry (`adr/README.md`)](adr/README.md)** -- all 45 accepted architectural decision records (`ADR-0001..ADR-0045`, including calm craft `ADR-0025`, guided onboarding `ADR-0030`, package boundaries `ADR-0031`, and ACP transport `ADR-0032`).
- **[OpenSpec Catalog (`../openspec/README.md`)](../openspec/README.md)** -- 8 core capability specs (173 requirements, 330 scenarios, 16 verified `INV-*` invariants) and the [`openspec/architecture.yaml`](../openspec/architecture.yaml) manifest (4 containers, 24 components -- `24/24` backed by ADRs -- and 119 code-to-test traces).

### 5. Research Library (`research/`)

Peer-reviewed literature, W3C standards, and empirical benchmarks underlying `ADR-0008..ADR-0032`:

- **[Research Library Index (`research/README.md`)](research/README.md)** -- dossier map and evidence grading scale.
- **[Modularity, Context Rot & Agent Codebases](research/modularity-context-rot-and-agent-codebases.md)** -- package decomposition, context rot, and boundaries for humans and AI coding agents (`ADR-0025`, `ADR-0031`).
- **[RealityGraph, Architecture Alignment & Provenance](research/reality-graph-reflexion-and-provenance.md)** -- Murphy/Notkin/Sullivan, W3C PROV-DM, bi-temporality, information flow control, and Adamic-Adar (ADR-0013, ADR-0014).
- **[Ego-Centric & Stratified Graph Visualization](research/ego-centric-and-stratified-graph-viz.md)** -- van Ham & Perer, Furnas DOI, Sugiyama, MMR, and Cowan (ADR-0014, ADR-0015).
- **[Spatial Hypertext, Trails & Sensemaking](research/spatial-hypertext-trails-and-sensemaking.md)** -- Shipman & Marshall, Bush trails, Pirolli & Card, and spatial hypertext (ADR-0015).
- **[Human-AI Verification & Criteria Drift](research/human-ai-verification-and-criteria-drift.md)** -- trust calibration, rubber-stamping, Intervention Budget, and criteria drift (ADR-0012, ADR-0013).
- **[Harness Foundations: Eval, Memory & Trust Boundaries](research/harness-eval-memory-and-ifc-foundations.md)** -- isolated verification, property-based testing, context folding, and trust boundaries (ADR-0008..ADR-0011).
- **[Coordinator Security & Proactive Agents](research/coordinator-security-and-proactive-agents.md)** -- quarantined intake, event coalescing, and bounded delegation (ADR-0021).
- **[Workflow Benchmark](research/workflow-benchmark.md)** -- empirical evaluation of agent workflow latency and harness overhead.
- Early empirical measurements at the repository root: [openspec-adr-c4.md](../research/openspec-adr-c4.md), [findings.md](../research/findings.md), [workflow.md](../research/workflow.md), [threads.md](../research/threads.md).
