# Vernier Documentation

Welcome to the central documentation map for **Vernier** -- a local-first Spec-Driven Development (SDD) harness, Sliding Desk workspace, and Decision Cockpit.

Documentation is structured using the **Diataxis** framework (tutorials, how-to guides, conceptual explanations, and engineering references), paired with a research library and indexed both **by role** and **by quadrant**.

---

## Navigation by Role

Choose your role to jump straight to the right reading path:

| Role | Start Here | Daily Reference |
| :--- | :--- | :--- |
| **Developer** | [Getting Started](en/guide/getting-started.md) | [Sliding Desk Guide](en/guide/sliding-desk.md), [`vrn agent` CLI Reference](agent.md), [External Signals](en/guide/external-signals.md), [Workflow Scenarios](scenarios.md) |
| **Architect** | [Overview & 5 Context Layers](en/concepts/overview.md) | [C4 Architecture](architecture/c4.md), [RealityGraph](concepts/reality-graph.md), [Spatial Navigation](concepts/spatial-navigation.md), [ADR Registry (0001-0029)](adr/README.md), [C4 Manifest](../openspec/architecture.yaml), [OpenSpec](../openspec/README.md) |
| **Reviewer** | [Sliding Desk Guide](en/guide/sliding-desk.md) | [External Signals & `!=`](en/guide/external-signals.md), [Trust & Claims](concepts/trust-and-claims.md), [Control Level A0-A4 (ADR-0029)](adr/ADR-0029-control-level-and-a0-a4-gates.md), [Merge Checks](dev/merge-checks.md) |
| **Agent Integrator** | [`vrn agent` CLI Reference](agent.md) | [HTTP API, SSE & MCP](dev/api-and-mcp.md), [Security & 5-Event Hooks](dev/security-and-hooks.md), [External Signals (`POST /api/ingest`)](en/guide/external-signals.md), [`.eml` Mail Import](maildrop.md), [Jira Integration](jira.md), [Vernier Skill (`SKILL.md`)](../skills/vernier/SKILL.md) |
| **Contributor** | [Engineering Portal](dev/index.md) | [Codebase Map](dev/codebase.md), [Local Development](dev/development.md), [Sliding Desk Web UI](dev/web-ui.md), [PG17 Data Model](data-model.md), [Contributing](../CONTRIBUTING.md), [Security Policy](../SECURITY.md) |

---

## Diataxis Quadrants and Research Map

### 1. Tutorials and How-To Guides (`en/guide/`, `guide/`)

Step-by-step instructions and recipes for concrete workflows (canonical English guides under `en/guide/`, Russian counterparts under `guide/`):

| Document | Diataxis Type | Summary |
| :--- | :---: | :--- |
| **[Getting Started](en/guide/getting-started.md)** ([RU](guide/getting-started.md)) | Tutorial | Build (`make build`), `vrn setup`, `vrn init`, `vrn doctor`, launching `vrn-desk`, and your first full A1 -> A2 -> A4 cycle. |
| **[Working in Sliding Desk](en/guide/sliding-desk.md)** ([RU](guide/sliding-desk.md)) | How-to | Stream workflow, persistent task trails, spines and drag-and-reorder, Links column (`Work / Architecture`), C4, Graph (`G`), 9 UI locales (`ADR-0028`), sheet scroll preservation, wider default cards (`ADR-0025`), keyboard shortcuts, and `?open=...` deep links. |
| **[Chief Coordinator](en/guide/coordinator.md)** ([RU](guide/coordinator.md)) | How-to | Running parallel non-overlapping tasks with the Chief Coordinator, live SSE streaming & turn cancel, quarantined intake, Control Level `A0-A4`, and visible `gate_decision` Action Cards (`ADR-0029`). |
| **[macOS Desktop App (`Vernier.app`)](en/guide/macos-app.md)** ([RU](guide/macos-app.md)) | How-to | Standalone `.dmg` packaging with portable PostgreSQL 17, `make macos-install`, and 5-second `make macos-sync`. |
| **[External Signals & Quarantine](en/guide/external-signals.md)** ([RU](guide/external-signals.md)) | How-to | `.eml` import and `POST /api/ingest`, quarantine rules, contradiction markers, and 3 actions without manual wikis (**Verify / Use / Dispute**). |
| **[Release & GitHub Pages](guide/release.md)** | How-to | Building cross-platform release artifacts, SHA-256 checksums, and deploying the VitePress docs portal. |
| [Local `.eml` Mail Import](maildrop.md) | How-to | Running `-maildir`, RFC 5322 parsing, MIME handling, and import boundaries. |
| [Local Projects](local-projects.md), [Docker](docker.md), [Jira](jira.md) | How-to | Connecting local repositories, running in containers, and publishing approved comments to Jira. |

### 2. Concepts and Explanations (`en/concepts/`, `concepts/`)

Design rationale explaining *why* Vernier is structured the way it is, architectural trade-offs, and mental models:

| Document | ADR Scope | Summary |
| :--- | :---: | :--- |
| **[Vernier Overview & Philosophy](en/concepts/overview.md)** ([RU](concepts/overview.md)) | ADR-0001..0029 | Why an SDD harness exists, the **A0-A4** approval gates & Control Level (`a0/a1/a2/a4`, `A3` human-only invariant, separate from `--tier l0/l1/l2`), Intervention Budget, and the 5 world-model layers (`ContextLayer`). |
| **[Trust, Provenance & Claims](concepts/trust-and-claims.md)** | ADR-0011, ADR-0013 | 2D-IFC trust boundary, W3C PROV-DM (`message_provenance -> claim -> claim_evidence`), bi-temporal `input_digest`, and incremental formalization. |
| **[Unified RealityGraph](concepts/reality-graph.md)** | ADR-0014 | 8 node types / 5 layers, 4 epistemic levels, ADR-mediated Software Reflexion Models, Graph Firewall, and Adamic-Adar anti-hub pruning. |
| **[Spatial Navigation & Dual-Lens Graph](concepts/spatial-navigation.md)** | ADR-0015 | Entry from any graph vertex (Architect / Developer / Reviewer), sticky `Anchor Pin`, `C4NodeSheet`, and dual-lens Graph (`G` + `V`). |
| **[Coordinator Agent Architecture](concepts/coordinator-agent.md)** | ADR-0021, ADR-0029 | Three-loop Chief of Staff design, zero-tool Quarantined Intake Spoke, live SSE streaming & turn cancel, Event Coalescer, and `gate_decision` Action Cards. |
| [Post-Merge Knowledge Reconciliation](knowledge-reconciliation.md), [Comparison with Classic CTX](comparison.md) | -- | Keeping OpenSpec/ADR/C4 fresh after merges and how Vernier differs from its predecessor. |

### 3. Engineering Reference (`dev/`)

Exact specifications of the codebase, protocols, APIs, hooks, and verification checks:

| Document | Purpose |
| :--- | :--- |
| **[Engineering Index (`dev/index.md`)](dev/index.md)** | Central entry point for contributors and end-to-end task lifecycle diagram. |
| **[Codebase Map](dev/codebase.md)** | Layout of `cmd/`, `internal/` (including `rag`, `coordinator`, `i18n`, `langast`, `research`, `schedule`), `scripts/pagesgen/`, `skills/vernier/`, `web/`, `macos/`, and `docs-site/`. |
| **[Local Development](dev/development.md)** | PostgreSQL 17 setup, `Makefile` targets, Go `-race` tests, Web UI build, `arch check -reflexion -strict`, erosion ratchet, and VitePress workflow. |
| **[HTTP API, SSE & MCP](dev/api-and-mcp.md)** | Huma v2 + Chi routes (`/api/*`, `/api/coordinator/autonomy*`, `/api/coordinator/chief/stream`, `/api/coordinator/chief/turns/{id}/cancel`, `/api/rag/*`, `/api/ingest`, `/api/claims`), fail-closed principals, `command_id`, SSE streams, and 6 `/mcp` tools. |
| **[Security & Hooks](dev/security-and-hooks.md)** | 5-event `vrn hook` protocol, shell tokenizer, harness perimeter, AST `test-guard`, and read-only Evaluator. |
| **[Sliding Panes Desk Web UI](dev/web-ui.md)** | React 19, Vite 6, Tailwind v4 OKLCH, `//go:embed ui`, 9 locales + parity gate, `use-sheet-scroll.ts`, `vernier-insights/` honest collisions, `use-chief-stream.ts`, and headless Chrome verification. |
| **[Pre-Merge Checks](dev/merge-checks.md)** | A0-A4 contracts, per-task `updated_rev` + live Git pins (`merge_rev_check.go`), and local merge check policy. |
| **[CLI Reference (`docs/agent.md`)](agent.md)** | `vrn agent` commands, `inbox`/`watch` cursors, targeted subscriptions, and JSON payload examples. |
| **[Data Model](data-model.md)**, **[Libraries](libraries.md)**, **[Go Conventions](go.md)** | PostgreSQL 17 schema (`goose/v3`), embedded PostgreSQL 17 hybrid RAG + BM25 fallback, dependency stack, and Go engineering rules. |

### 4. C4 Architecture, OpenSpec Contracts & ADR Registry (`architecture/`, `adr/`, `../openspec/`)

Normative architectural artifacts validated automatically by `vrn agent spec validate` and `vrn agent arch check -reflexion -strict`:

- **[C4 Architecture (`architecture/c4.md`)](architecture/c4.md)** -- C1-C4 overview, container and component diagrams, and merge sequence. Also see [C4 method notes](c4.md), [interactive map](c4.html), [diagram atlas](diagrams/README.md), [16:9 presentation (PDF)](../output/pdf/vernier-presentation.pdf), and [source specs](specs/README.md).
- **[ADR Registry (`adr/README.md`)](adr/README.md)** -- all 29 architectural decision records: 13 accepted (`ADR-0001..ADR-0007`, `ADR-0015`, `ADR-0017`, `ADR-0018`, `ADR-0020`, `ADR-0028`, `ADR-0029`) and 16 proposed (`ADR-0008..ADR-0014`, `ADR-0016`, `ADR-0019`, `ADR-0021..ADR-0027`).
- **[OpenSpec Catalog (`../openspec/README.md`)](../openspec/README.md)** -- 6 core capability specs and the [`openspec/architecture.yaml`](../openspec/architecture.yaml) manifest (4 containers, 19 components -- 19/19 ADR-mediated -- and 44 code-to-test traces).

### 5. Research Library (`research/`)

Peer-reviewed literature, W3C standards, and empirical benchmarks underlying `ADR-0008..ADR-0029`:

- **[Research Library Index (`research/README.md`)](research/README.md)** -- dossier map and evidence grading scale.
- **[RealityGraph, Reflexion & Provenance](research/reality-graph-reflexion-and-provenance.md)** -- Murphy/Notkin/Sullivan, W3C PROV-DM, bi-temporality, 2D-IFC, Adamic-Adar (ADR-0013, ADR-0014).
- **[Ego-Centric & Stratified Graph Visualization](research/ego-centric-and-stratified-graph-viz.md)** -- van Ham & Perer, Furnas DOI, Sugiyama, MMR, Cowan (ADR-0014, ADR-0015).
- **[Spatial Hypertext, Trails & Sensemaking](research/spatial-hypertext-trails-and-sensemaking.md)** -- Shipman & Marshall, Bush trails, Pirolli & Card, spatial hypertext (ADR-0015).
- **[Human-AI Verification & Criteria Drift](research/human-ai-verification-and-criteria-drift.md)** -- trust calibration, rubber-stamping, Intervention Budget, criteria drift (ADR-0012, ADR-0013).
- **[Harness Foundations: Eval, Memory & IFC](research/harness-eval-memory-and-ifc-foundations.md)** -- isolated Evaluator, PBT, context folding, and 2D-IFC (ADR-0008..ADR-0011).
- **[Coordinator Security & Proactive Agents](research/coordinator-security-and-proactive-agents.md)** -- quarantined intake, event coalescing, and bounded delegation (ADR-0021).
- **[Workflow Benchmark](research/workflow-benchmark.md)** -- empirical evaluation of agent workflow latency and harness overhead.
- Early empirical measurements of classic CTX at the repository root: [openspec-adr-c4.md](../research/openspec-adr-c4.md), [findings.md](../research/findings.md), [workflow.md](../research/workflow.md), [threads.md](../research/threads.md).
