# Vernier Concepts: SDD, A0–A4 Approval Gates, RealityGraph, and 2D IFC

**Vernier** is a local-first Spec-Driven Development (SDD) harness and Decision Cockpit for working with AI coding agents. Rather than relying on a chat transcript followed by a massive Pull Request and superficial review, Vernier separates **execution**, **independent verification**, and **accountable human decisions** inside one local Git and PostgreSQL 17 loop.

## Why a Spec-Driven harness

When AI agents generate code quickly, the bottleneck shifts from typing code to **calibrating trust and keeping a coherent model of reality**:

1. **Rubber-stamping (automation bias):** Polished LLM summaries and synthetic confidence scores nudge engineers toward approving subtly broken patches ([ADR-0012](../../adr/ADR-0012-risk-proportional-decision-cockpit.md)).
2. **Intent-to-code drift:** Specifications, ADRs, and C4 diagrams decay rapidly unless they are checked mechanically against real commits, code paths, and tests.
3. **Untrusted external noise:** Emails, Jira comments, and third-party AI bots contain vital context, but feeding them directly into an agent prompt opens an indirect prompt-injection vector and silently overwrites agreements ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)).

Vernier rests on three core architectural invariants:

- **Privilege split (`vrn` vs `vrn agent`):** An agent cannot approve its own plans, waive checks, or merge into `main`. Operator commands and the unprivileged JSON agent CLI are strictly separated ([ADR-0006](../../adr/ADR-0006-hooks-and-cli-split.md)).
- **Frozen contracts before code:** Plans, OpenSpec deltas, affected ADRs, and allowed write paths are snapshotted before implementation and verified cryptographically against Git commits ([ADR-0005](../../adr/ADR-0005-versioned-contracts.md)).
- **Independent verification and separated merge:** Accepting individual parts (**A2**) is decoupled from merging into the target branch (**A4**), and checks run in an isolated read-only Evaluator pinned to the exact `tree_sha` ([ADR-0001](../../adr/ADR-0001-git-and-decisions.md), [ADR-0008](../../adr/ADR-0008-isolated-eval-pbt-and-retrace.md)).

## Approval gates (A0–A4) and Control Level

Per [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md), Vernier enforces a strict two-scale separation: **`L0 / L1 / L2`** exclusively denote Context Disclosure Tiers (`--tier l0|l1|l2`), while **`A0–A4`** denote Approval Gates.

Human-AI verification research shows that prompting humans on >25% of steps causes alert fatigue, whereas focused semantic checkpoints (target **Intervention Budget: 10–18%**) substantially improve defect detection ([ADR-0012](../../adr/ADR-0012-risk-proportional-decision-cockpit.md)). Operators choose a single cumulative `control_level` (`A0 | A1 | A2 | A4`); **`A3` is intentionally omitted from the selector and permanently locked to the human Operator**:

| Gate | Actor | What is verified or decided | Rationale |
| :---: | :--- | :--- | :--- |
| **A0** | Automated (Git, hooks, Evaluator) | Write scope (`check-write`), secret scanning (`gitleaks/v8`), AST test protection (`test-guard`), OpenSpec/C4 validation, isolated `evaluate` by exact `tree_sha`, target-branch ancestry (`git_proof`). | Deterministic invariants should never consume human attention. |
| **A1** | Operator or Chief Coordinator (`control_level >= a1`) | Resolving a specification ambiguity (`ask` with 2–8 options and optional `-recommend`) and triaging low-risk local proposals. | Agents should not guess silently; delegated decisions are visible Action Cards with 1-click Override. |
| **A2** | Operator or delegated when `A0` is green (`control_level >= a2`) | Approving a versioned OpenSpec plan and `allowed_paths`; independently accepting individual work parts (`R1`, `R2`, ...) with recorded scenario evidence. | Reworking one part never invalidates already accepted sibling parts ([ADR-0002](../../adr/ADR-0002-part-review.md)). |
| **A3** | **Always Operator-only (never delegated)** | Critical contract changes, high-risk diffs, protected perimeter, active IFC taint, quarantined untrusted intake, and destructive actions — always shown with consequences and rollback *foil*. | Constructive friction protects irreversible decisions even when `control_level = a4`. |
| **A4** | Operator or delegated local merge (`control_level == a4`) | Updating the target branch locally via fast-forward or contactless 3-way `git merge-tree` ([ADR-0007](../../adr/ADR-0007-contactless-merge-and-sync.md)), guarded by a veto window and 1-click atomic Undo. | Worker agents physically have no merge command, and `git push` is always manual. |

### Declarative risk profiles (`.vernier/policy.yaml`)

Teams can tighten risk routing and `vrn pair` escalation via `.vernier/policy.yaml` (`profile: standard | strict`, numeric thresholds, and path glob rules):
- **Non-weakening security floor:** Local policies may only tighten rules. Critical zones (`openspec/**`, `docs/adr/**`, `**/security/**`, `internal/hook/**`, `internal/gitcheck/**`, `*.sql`, `**/migrations/**`, `openspec/architecture.yaml`, `.vernier/policy.yaml`) can never be downgraded below **A2–A4**.
- **Fail-closed parsing:** Unknown YAML keys, syntax errors, or invalid globs immediately escalate risk to `high` / `strict` (**A3**) with diagnostics instead of failing open.

## RealityGraph and the five context layers

To keep developers, architects, and reviewers looking at one source of truth, Vernier structures every project artifact into **five orthogonal layers** connected by a single bidirectional **RealityGraph** ([ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)):

| # | Layer (`ContextLayer`) | Contents | Role |
| :---: | :--- | :--- | :--- |
| 1 | **`boundary`** | C4 components (`openspec/architecture.yaml`), `code[]` paths, contracts, and code-to-test traces | Structural skeleton of the system. |
| 2 | **`intent`** | Architecture Decision Records (`ADR`) and baseline `OpenSpec` specs (`REQ-*`, `SCN-*`) | Recorded design intent and observable behavior. |
| 3 | **`work`** | Tasks `VRN-N`, plan versions with parts `R1..Rn`, and disjoint `paths[]` scopes | Active stream of changes moving the codebase forward. |
| 4 | **`proof`** | Diffs, `git_proof`, `scenario_evidence`, `test-guard`, `Reflexion`, and `RiskProfile` | Verifiable facts from Git and isolated evaluation. |
| 5 | **`signal`** | Quarantined `.eml`, Jira, messenger, external AI notes, and extracted `claims` | External reality separated by a trust boundary until verified. |

Every edge in `RealityGraph` carries one of four **epistemic levels** — **`≠`** (contradicted / divergence), **`✓`** (verified), **`◇`** (inferred / structural), or **`?`** (unverified hypothesis) — plus temporal drift and `concurrent_touch` collision detection ([ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md)).

```mermaid
flowchart LR
    subgraph Layers["Five Context Layers (RealityGraph)"]
        L1["1. boundary (C4 Components & Code)"]
        L2["2. intent (ADR & OpenSpec)"]
        L3["3. work (Tasks VRN-N & Plans)"]
        L4["4. proof (Diff, git_proof, Tests)"]
        L5["5. signal (External Signals & Claims)"]
    end

    subgraph Gates["Decision Loop A0-A4"]
        G0["A0: Hooks, AST-guard, Evaluator, Reflexion"]
        G12["A1-A2: Clarification, Plan & Part Acceptance"]
        G34["A3-A4: Critical Decisions & Merge to main"]
    end

    L1 --> L2
    L2 --> L3
    L3 --> L4
    L5 -.->|"ADR-0013 Quarantine (only via verification)"| L3
    L4 -->|"A0 verification & Reflexion"| G0
    G0 --> G12
    G12 --> G34
    G34 -->|"git_proof updates reality"| L1
```

## 2D Information Flow Control (IFC) and trust boundaries

Vernier protects both **integrity** and **confidentiality** as two independent axes ([ADR-0011](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)):

- **Integrity (`trusted` vs `untrusted`):** Local operator decisions, Git proofs, and isolated Evaluator results are `trusted`. External mail, Jira webhooks, and MCP notes enter as `untrusted`, trigger lineage-scoped taint protection (`ErrTaintBlocked`) if crossed improperly, and cannot elevate to `verified` without an explicit human check or `trusted` observation.
- **Confidentiality (`private` vs `public`):** Private context zones and `.eml` messages are excluded from agent state projections, search responses, SSE agent streams, and `/api/blobs` downloads. Derived drafts inherit `private` confidentiality so private discussions never leak into public Git files.
- **Three-loop Chief Coordinator isolation:** Untrusted external inputs are summarized by a **0-tool Quarantined Intake Spoke** before the Chief Coordinator can draft Action Cards for deterministic execution ([ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)).

## Related reading

- [Getting Started with Vernier](../guide/getting-started.md)
- [Sliding Desk and Four Spaces](../guide/sliding-desk.md)
- [Built-in Coordinator and HQ](../guide/coordinator.md)
- [External Signals and Quarantine](../guide/external-signals.md)
- [ADR-0001: Separating Acceptance from Git Proof](../../adr/ADR-0001-git-and-decisions.md)
- [ADR-0012: Risk-Proportional Decision Cockpit](../../adr/ADR-0012-risk-proportional-decision-cockpit.md)
- [ADR-0014: Bidirectional RealityGraph and Epistemic Edges](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)
- [ADR-0015: Entry-Agnostic Sliding Desk and Dual-Lens Graph](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md)
- [ADR-0029: Approval Gates (A0-A4), Unified Control Level, and Coordinator-Delegated Decisions](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)
- [Research Library](../../research/README.md)
