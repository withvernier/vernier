# Vernier Philosophy: SDD, A0-A4 Approval Gates, and 5 Context Layers

**Vernier** is a local-first Spec-Driven Development (SDD) harness and Decision Cockpit for working with AI coding agents. Rather than relying on a chat transcript followed by a massive Pull Request and superficial review, Vernier separates **execution**, **independent verification**, and **accountable human decisions** inside one local Git and PostgreSQL 17 loop.

---

## Why a Spec-Driven Harness

When AI agents generate code quickly, the bottleneck shifts from typing lines to **calibrating trust and keeping a coherent model of reality**:

1. **Rubber-stamping (automation bias):** Polished LLM summaries and synthetic confidence percentages nudge engineers toward approving subtly broken patches ([ADR-0012](../../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).
2. **Intent-to-code drift:** Specifications, ADRs, and C4 diagrams decay rapidly unless they are checked mechanically against real commits, code paths, and tests.
3. **Untrusted external noise:** Emails, Jira comments, and third-party AI bots contain vital context, but feeding them directly into an agent prompt opens an indirect prompt-injection vector and silently overwrites agreements ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)).

Vernier rests on three core architectural invariants:

- **Privilege split (`vrn` vs `vrn agent`):** An agent cannot approve its own plans, waive checks, raise control levels, or merge into `main`. Operator commands and the unprivileged JSON agent CLI are strictly separated ([ADR-0006](../../adr/ADR-0006-hooks-and-cli-split.md)).
- **Frozen contracts before code:** Plans, OpenSpec deltas, affected ADRs, and allowed write paths are snapshotted before implementation and verified cryptographically against Git commits ([ADR-0005](../../adr/ADR-0005-versioned-contracts.md)).
- **Independent verification and separated merge:** Accepting individual parts (**A2**) is decoupled from local merging into the target branch (**A4**), and checks run in an isolated read-only Evaluator pinned to the exact `tree_sha` ([ADR-0001](../../adr/ADR-0001-git-and-decisions.md), [ADR-0008](../../adr/ADR-0008-isolated-eval-pbt-and-retrace.md)).

---

## Approval Gates (A0-A4) and Unified Control Level

Per [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md), Vernier enforces a strict two-scale separation:

- **`L0 / L1 / L2`** exclusively denote **Context Disclosure Tiers** (`--tier l0|l1|l2`) in `vrn agent context` and OpenSpec ([ADR-0010](../../adr/ADR-0010-context-folding-and-bitemporal-memory.md)).
- **`A0-A4`** exclusively denote **Approval Gates**.

Human-AI verification research shows that prompting humans on >25% of steps causes alert fatigue, whereas focused semantic checkpoints (target **Intervention Budget: 10-18%**) substantially improve defect detection ([ADR-0012](../../adr/ADR-0012-risk-proportional-decision-cockpit.md), see [Human-AI Verification research](../../research/human-ai-verification-and-criteria-drift.md)).

Operators select a single cumulative **`control_level`** from four positions -- **`A0 | A1 | A2 | A4`** -- in the Sliding Desk top bar or inside `ChatSettingsDrawer`. **`A3` is intentionally omitted from the selector and permanently locked to the human Operator**:

| Gate | Actor | What is verified or decided | Rationale |
| :---: | :--- | :--- | :--- |
| **A0** | Automated (Git, hooks, Evaluator) | Write scope (`check-write`), secret scanning (`gitleaks/v8`), AST test protection (`test-guard`), OpenSpec/C4 validation and ADR mediation, isolated `evaluate` by exact `tree_sha`, target-branch ancestry (`git_proof`). | Deterministic invariants should never consume human attention. |
| **A1** | Operator or Chief Coordinator (`control_level >= a1`) | Resolving specification ambiguity (`ask` with 2-8 options and optional `-recommend`) and triaging low-risk local proposals. | Agents should not guess silently; delegated decisions are visible `gate_decision` Action Cards with 1-click Override. |
| **A2** | Operator or delegated when `A0` is green (`control_level >= a2`) | Approving a versioned OpenSpec plan and `allowed_paths`; independently accepting individual work parts (`R1`, `R2`, ...) backed by scenario evidence. | Reworking one part never invalidates already accepted sibling parts ([ADR-0002](../../adr/ADR-0002-part-review.md)). |
| **A3** | **Always Operator-only (never delegated)** | Critical contract changes, high-risk diffs, protected security perimeter, active IFC taint, quarantined untrusted intake, and destructive actions -- always shown with consequences and rollback *foil*. | Even at `control_level = a4`, every `A3` condition fails closed to the human Operator. |
| **A4** | Operator or delegated local merge (`control_level == a4`) | Updating the target branch locally via fast-forward or contactless 3-way `git merge-tree` ([ADR-0007](../../adr/ADR-0007-contactless-merge-and-sync.md)), validated by per-task `updated_rev` and live Git pins, guarded by a veto window (`veto_pending`) and 1-click atomic Undo. | Worker agents physically have no merge command, and `git push` is always manual. |

Review feedback discovered during inspection (*criteria drift*) does not get lost in comments: it can be promoted into OpenSpec requirements or deterministic checks for future runs.

### Declarative Risk Profiles (`.vernier/policy.yaml`)

Teams can tighten risk routing and `vrn pair` escalation via `.vernier/policy.yaml` (`profile: standard | strict`, numeric `thresholds`, and glob `rules`):

- **Non-weakening security floor:** Local policies may only add or tighten rules. Critical zones (`openspec/**`, `docs/adr/**`, `**/security/**`, `internal/security/**`, `internal/hook/**`, `internal/gitcheck/**`, `*.sql`, `**/migrations/**`, `migrations.go`, `openspec/architecture.yaml`, `.vernier/policy.yaml`) can never be downgraded below **A2-A4**, and thresholds cannot exceed built-in ceilings.
- **Fail-closed parsing:** Unknown YAML keys, syntax errors, or invalid globs immediately escalate risk to `high` / `strict` (**A3**) with diagnostic context instead of failing open.

### Four Spaces and Chat-First Coordinator

In v0.4.0, the daily engineering loop spans **four spaces** plus **One Universal Search (`Cmd+K`)** inside one local application (`Vernier.app` on macOS per [ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md) or browser `vrn-desk`, localized in 9 UI locales per [ADR-0028](../../adr/ADR-0028-i18n-and-multilingual-docs.md)):

1. **Desk (Sliding Desk)** -- horizontal chain of sliding sheets (Stream, Task, Diff, Plan, ADR, C4) with a pinned Anchor, the **Links** rail, comfortable default reading widths (`760px` reading sheets, `860px` diff), and systemic scroll preservation across live updates ([ADR-0015](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).
2. **Coordinator Chat (`M` / `S`)** -- the **Chat-First** live workspace (replacing the separate HQ dashboard): live SSE streaming of Chief Coordinator turns with real cancellation, an embedded collapsible **`ChatLiveAgentsDock`** (MWIS dispatches + external `manual_runs` + inline logs + 1-click wave launch), and **`ChatSettingsDrawer`** (Control Level `A0/A1/A2/A4`, `paused` / `suggest` / `armed` modes, runner dry-run checks, and coordinator journal) ([ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)).
3. **Knowledge (`B`)** -- versioned OpenSpec specifications (6 baseline specs), the `ADR-0001..ADR-0029` registry, the interactive C4 map (19/19 ADR-mediated components), and context zones (`confirmed` / `derived` / `private`). Search across tasks, docs, code, and commands is unified in **`Cmd+K`** backed by embedded PostgreSQL 17 hybrid RAG + local BM25 fallback ([ADR-0026](../../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)).
4. **Graph (`G`)** -- the bidirectional `RealityGraph` with **Desk Horizon** and **Layer Map** lenses, an ADR architecture coverage quality badge, and an honest collision radar ([ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md)).

### Launching CLI Agents from Sliding Desk and Coordinator Chat

Operators can launch and stop approved CLI workers (`codex`, `claude`, `agy`) either on a single task (`/api/runners/*`) or in parallel waves via the Coordinator (`/api/coordinator/*`) directly from `ChatLiveAgentsDock` without manual worktree setup or weakened isolation:

- **Strictly operator-only:** All `/api/runners/*` and `/api/coordinator/*` routes return `403 Forbidden` for `agent`, `connector`, and unauthenticated callers.
- **Standard `work_run` and isolated worktree:** Before spawning a worker, Desk creates an isolated `.worktrees/` checkout and registers a standard `work_run` with plan, dependency, and MWIS disjoint-path verification. Terminal runs started manually via `vrn agent start` also appear live inside `ChatLiveAgentsDock` via `manual_runs` and `total_active_runs`.
- **Scrubbed environment and process-group control:** Child processes launch via `exec.CommandContext` (no `sh -c`) inside their own process group (`Setpgid`), receiving only allowlisted environment variables and agent run markers (`VRN_AGENT_MODE=1`, `VRN_TASK`, `VRN_PART`, `VRN_RUN`, `VRN_HOLDER`, `VRN_PORT`) -- never operator or connector tokens. A watchdog tracks stalls, `FailFastBreaker` halts cascading failures, and shutting down Desk terminates all child workers.

---

## Five Context Layers (`ContextLayer`)

To keep developers, architects, and reviewers looking at one coherent picture, Vernier structures every project artifact into **five orthogonal layers** connected by `RealityGraph` ([ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)):

| # | Layer (`ContextLayer`) | Contents | Role |
| :---: | :--- | :--- | :--- |
| 1 | **`boundary`** | C4 components (`openspec/architecture.yaml`), `code[]` paths, contracts, and code-to-test traces | Structural skeleton of the system. |
| 2 | **`intent`** | Architecture Decision Records (`ADR`) and baseline `OpenSpec` specs (`REQ-*`, `SCN-*`) | Recorded design intent and observable behavior. |
| 3 | **`work`** | Tasks `VRN-N`, plan versions with parts `R1..Rn`, and disjoint `paths[]` scopes | Active stream of changes moving the codebase forward. |
| 4 | **`proof`** | Diffs, `git_proof`, `scenario_evidence`, `test-guard`, `Reflexion`, and `RiskProfile` | Verifiable facts from Git and isolated evaluation. |
| 5 | **`signal`** | Quarantined `.eml`, Jira, messenger, external AI notes, and extracted `claims` | External reality separated by a trust boundary until verified. |

```mermaid
flowchart LR
    subgraph Layers["Five Context Layers (RealityGraph)"]
        C1["1. boundary (C4 Components & Code)"]
        C2["2. intent (ADR & OpenSpec)"]
        C3["3. work (Tasks VRN-N & Plans)"]
        C4["4. proof (Diff, git_proof, Tests)"]
        C5["5. signal (External Signals & Claims)"]
    end

    subgraph Gates["Decision Loop A0-A4"]
        G0["A0: Hooks, AST-guard, Evaluator, Reflexion"]
        G12["A1-A2: Clarification, Plan & Part Acceptance"]
        G34["A3 (Human-only) & A4: Merge to main"]
    end

    C1 --> C2
    C2 --> C3
    C3 --> C4
    C5 -.->|"ADR-0013 Quarantine (only via verification)"| C3
    C4 -->|"A0 verification & Reflexion"| G0
    G0 --> G12
    G12 --> G34
    G34 -->|"git_proof updates reality"| C1
```

Four conceptual pillars build directly on this foundation:

1. **[Trust, Provenance, and Claims](trust-and-claims.md)** -- how the `signal` layer interacts with the system without poisoning agent context ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)).
2. **[Unified Bidirectional RealityGraph](reality-graph.md)** -- how all 5 layers join into an ADR-mediated graph with epistemic tiers, Graph Firewall, and anti-hub pruning ([ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)).
3. **[Spatial Navigation and Dual-Lens Graph](spatial-navigation.md)** -- how engineers enter from any vertex across any layer and keep orientation in Sliding Desk ([ADR-0015](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).
4. **[Three-Loop Coordinator Agent (Chief of Staff)](coordinator-agent.md)** -- how the 0-tool Quarantined Intake Spoke, Event Coalescer, live SSE streaming, and Action Cards orchestrate work without bypassing IFC or MWIS ([ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)).

---

## Related ADRs and Reading

- [ADR-0001: Separating Acceptance from Git Proof](../../adr/ADR-0001-git-and-decisions.md)
- [ADR-0005: Versioned OpenSpec Contracts](../../adr/ADR-0005-versioned-contracts.md)
- [ADR-0008: Isolated Evaluator, PBT, and RETRACE](../../adr/ADR-0008-isolated-eval-pbt-and-retrace.md)
- [ADR-0012: Risk-Proportional Decision Cockpit](../../adr/ADR-0012-risk-proportional-decision-cockpit.md)
- [ADR-0020: Native macOS App (`Vernier.app`) and `.dmg`](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)
- [ADR-0021: Three-Loop Coordinator Agent (Chief of Staff)](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)
- [ADR-0025: Vernier Craft Philosophy -- No Illusions and Honest Form](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)
- [ADR-0026: Embedded PostgreSQL 17 Hybrid RAG](../../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)
- [ADR-0028: UI Internationalization (9 Locales) and Multilingual Docs](../../adr/ADR-0028-i18n-and-multilingual-docs.md)
- [ADR-0029: Approval Gates (A0-A4), Unified Control Level, and Coordinator-Delegated Decisions](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)
- [Research Library](../../research/README.md), [Harness Foundations](../../research/harness-eval-memory-and-ifc-foundations.md), and [Coordinator Security and Proactive Agents](../../research/coordinator-security-and-proactive-agents.md)
- Guides: [Getting Started](../guide/getting-started.md), [Sliding Desk](../guide/sliding-desk.md), [Native macOS App](../guide/macos-app.md), and [Chat-First Coordinator](../guide/coordinator.md)
