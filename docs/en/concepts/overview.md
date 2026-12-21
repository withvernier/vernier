# How Vernier Works: Plan, Isolation, Independent Proof, and Clean Merge

**Vernier** is a local-first Spec-Driven Development workspace and decision cockpit for building software with AI coding agents on top of Git and PostgreSQL 17.

When an agent can write 500 lines of code in two minutes, typing stops being the bottleneck. The real bottleneck becomes **knowing what changed, whether it matches your intent, and whether it is safe to merge**. The typical "long chat -> massive Pull Request -> hurried review" loop creates an illusion of control: smooth summaries and made-up confidence scores nudge engineers into approving changes nobody thoroughly verified ([ADR-0012](../../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).

Vernier changes the workflow itself by separating **code execution**, **independent verification**, and **accountable human decisions**.

---

## Five Pillars of Vernier v0.6.1

Release **v0.6.1** brings quality assurance and parallel agent orchestration together around five pillars:

1. **Operator attention and earned trust.** The decision cockpit (`A0-A4`, [ADR-0012](../../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)) targets **10-18%** meaningful human stops -- zero synthetic confidence scores, explicit rollback cost, and a non-negotiable `A0` machine floor.
2. **A0-as-Oracle and honest verification.** Deterministic `A0` checks act as the oracle while LLMs stay advisors ([ADR-0033](../../adr/ADR-0033-a0-oracle-and-escape-hatch.md)). When a test genuinely conflicts with a spec, agents take the blameless `spec_test_conflict` escape hatch instead of working around it silently. Verification is reinforced by diff-scoped Go AST mutation testing `-mutate` (`l4_mutation_failed`, [ADR-0036](../../adr/ADR-0036-diff-scoped-mutation-gate.md)), **16 enforceable invariants `INV-001..INV-016`**, and frozen `holdout`/`canary` checks with fail-closed `ProtectedPaths` guards ([ADR-0044](../../adr/ADR-0044-openspec-invariants-and-holdout-checks.md)).
3. **Dual-contour erosion and architectural integrity.** Erosion analysis reports non-blocking `AgentRisk` and `HumanRisk` signals, prevents micro-fragmentation, and holds a strict cognitive complexity budget (`max CC 58 <= 60`), while `Reflexion` surfaces `hub_autonomy_risk` and `over_fragmentation` diagnostics ([ADR-0037](../../adr/ADR-0037-dual-contour-arch-antifragmentation.md), [ADR-0040](../../adr/ADR-0040-blob-oid-ast-cache.md)).
4. **Deterministic parallel waves and safe merging.** Before dispatching a wave, operators review **`Wave Plan Preview`** with overlap diagnostics (`exact`/`nested`/`glob`), DAG layers, and an immutable **`Shared Convention Block`** ([ADR-0035](../../adr/ADR-0035-wave-conventions-and-dag-scheduling.md), [ADR-0039](../../adr/ADR-0039-cache-aware-context-prefix.md)). Inside the live ACP runner, a write-time **`Gatekeeper`** enforces path bounds and `LoopDetector` ([ADR-0032](../../adr/ADR-0032-acp-transport-and-coordinator-client.md), [ADR-0042](../../adr/ADR-0042-acp-wave2-client-gatekeeper.md)), while integration into the target branch relies on **`BLRD`**, `O(log N)` **`BisectBatch`** bisection, and optional structural 3-way merging via **`mergiraf`** with fail-safe fallback to `git merge-tree` ([ADR-0038](../../adr/ADR-0038-speculative-batch-bisection-and-blrd.md), [ADR-0041](../../adr/ADR-0041-structural-threeway-merge-mergiraf.md)).
5. **Calibrated autonomy and cognitive ergonomics.** Stepwise **`Hedwig`** calibration (bounded to `+/-1` per cycle plus fail-closed `Anti-Rubber-Stamp Guard`, [ADR-0043](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)) pairs with **`Review Fatigue`** telemetry and **`TodayShiftFriction`** hotspot triage (with 1-click improvement task creation) inside the `Today` shift overlay (`S`, [ADR-0034](../../adr/ADR-0034-human-oversight-and-diff-flow.md)).

---

## The Four-Step Loop in Two Minutes

Every change in Vernier moves through four clear stages:

```mermaid
flowchart LR
    P["1. Plan (spec and allowed file scope)"] --> W["2. Isolated Work (dedicated worktree, unprivileged agent)"]
    W --> V["3. Independent Proof (tests, secrets, architecture)"]
    V --> M["4. Acceptance & Clean Merge (separate from git push)"]
```

1. **Plan before code.** Before an agent edits anything, you agree on a concise specification, acceptance criteria, and the exact files or folders each part may touch ([ADR-0005](../../adr/ADR-0005-versioned-contracts.md)). Agents cannot quietly "fix something nearby" outside scope.
2. **Isolated work.** Each coding agent runs in its own Git worktree through the unprivileged `vrn agent` CLI ([ADR-0006](../../adr/ADR-0006-hooks-and-cli-split.md)). It cannot approve its own plan, weaken checks, raise its own autonomy level, or merge into `main`.
3. **Independent proof.** After a commit, a separate read-only evaluator runs your verification scenarios against the exact commit snapshot, scans for leaked secrets, checks that tests were not deleted or weakened, and verifies that code imports still match your architecture map ([ADR-0008](../../adr/ADR-0008-isolated-eval-pbt-and-retrace.md)).
4. **Acceptance separate from merge.** Accepting a finished piece of work is decoupled from merging it into your target branch ([ADR-0001](../../adr/ADR-0001-git-and-decisions.md), [ADR-0002](../../adr/ADR-0002-part-review.md)). If a task has three parts and one needs rework, the two parts you already accepted stay valid. Local merges apply cleanly without disrupting your working directory ([ADR-0007](../../adr/ADR-0007-contactless-merge-and-sync.md)), and `git push` always stays manual.

---

## Control Levels A0-A4: Human Attention Where Risk Lives

Prompting engineers to approve every minor step destroys vigilance. Removing oversight altogether lets a single agent mistake slip into your main branch. Human-AI verification research shows that focusing human checkpoints on **10-18% of steps** dramatically improves defect detection ([verification research](../../research/human-ai-verification-and-criteria-drift.md)).

Vernier keeps two scales completely separate ([ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)):

- **`L0 / L1 / L2`** only control how much context an agent reads (summary, working slice, or full detail; see [ADR-0010](../../adr/ADR-0010-context-folding-and-bitemporal-memory.md)).
- **`A0-A4`** control who verifies and approves actions.

In the top bar or global **Settings**, you pick a single cumulative **Control Level** from five options -- **`A0 | A1 | A2 | A3 | A4`** (`A0` by default). At **`A0-A2`**, gate **`A3`** remains strictly operator-only; explicitly choosing **`A3`** delegates `A1 + A2 + A3` while keeping local `A4` merges operator-only, and **`A4`** cumulatively delegates `A1 + A2 + A3 + A4` with a veto window and 1-click Undo. Deterministic **`A0`** machine checks (`Evaluator`, `test-guard`, `spec validate`, `reflexion -strict`, `erosion`, `merge_checks`, and a clean target branch) stay enforced at every level, and changing `control_level` (`PUT /api/coordinator/autonomy`), `override`, `veto`, and `undo` remain strictly operator-only (`403 Forbidden` for agents):

| Gate | Who Acts | Everyday Examples | Why This Level Exists |
| :---: | :--- | :--- | :--- |
| **A0** | Automated checks (always mandatory) | File-boundary enforcement, secret scanning, `test-guard`, `spec validate`, `reflexion -strict`, `erosion`, isolated `Evaluator`, `merge_checks`, clean target branch. | Non-negotiable fail-closed machine floor enforced at every Control Level. |
| **A1** | Operator or Coordinator (at level `A1` or above) | Resolving a small ambiguity ("return 400 or 422 for empty input?") or triaging a low-risk local proposal. | Agents should not guess silently; every Coordinator decision stays visible and can be overridden in one click. |
| **A2** | Operator or Coordinator when `A0` is green (at level `A2` or above) | Approving a plan and file boundaries, or accepting finished parts (`R1`, `R2`, ...) with low/medium risk (`<= 350 LOC`, outside protected perimeter, no taint/quarantine). | Reworking one part never invalidates already accepted sibling parts. |
| **A3** | Operator-only by default at `A0-A2`; Coordinator only on explicit opt-in at `A3` or `A4` | Critical blockers, high-risk diffs, protected security perimeter, `diff > 350 LOC`, database migrations, IFC taint, or quarantined external signals. | Stops for the operator by default with risks and rollback cost; when explicitly opted in at `A3`/`A4`, still requires 100% passing `A0` checks. |
| **A4** | Operator or Coordinator (only at level `A4`) | Locally merging verified work into a clean target branch after `A0` and `merge_checks` pass, with a veto window and atomic 1-click Undo. | Worker agents have no merge command, and `git push` is always manual. |

Feedback you uncover during review does not vanish in comment threads: you can promote it straight into a specification requirement or an automated check for future runs.

### Repository Risk Policy (`.vernier/policy.yaml`)

Teams can declaratively tighten risk routing and fast-track `vrn pair` escalation in `.vernier/policy.yaml`:

- **Non-weakening safety floor.** Local policy rules can only add or tighten restrictions. They can never downgrade checks on specs, ADRs, security code, hooks, Git guards, or database migrations, nor raise thresholds above built-in ceilings.
- **Fail-safe parsing.** Unknown YAML keys, syntax errors, or invalid path globs are never silently ignored -- they immediately escalate the change to manual human review (**A3**) with a clear diagnostic message.

---

## Five Workspaces in One Local App

Your daily workflow lives inside one local application (`Vernier.app` on macOS per [ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md) or browser `vrn-desk`, localized in 9 UI languages per [ADR-0028](../../adr/ADR-0028-i18n-and-multilingual-docs.md)) with native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`) and the Stream filter (`/`):

1. **Sliding Desk** -- a horizontal chain of sheets (task stream, task details, diff with `Architectural Flow Order` and surviving-mutant highlights, plan, ADR, system component) that open left to right while keeping your scroll position and showing verified links beside your active sheet.
2. **Coordinator Chat (`M`)** -- live streaming conversation with the Coordinator, a day-grouped session rail with auto-titles and search, real mid-turn cancellation, a bottom collapsible live agents dock with **`Wave Plan Preview`**, and parallel wave launches; global **Settings** (Coordinator / Runners / Journal) open straight from the top bar.
3. **Today (`S`, `TodayShiftOverlay`)** -- live shift summary with KPI cards, concurrent-agents and commit-pace chart, cognitive oversight (**`Review Fatigue`** and **`Hedwig`** calibration), and **`TodayShiftFriction`** hotspot cards with 1-click task creation ([ADR-0034](../../adr/ADR-0034-human-oversight-and-diff-flow.md), [ADR-0043](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)).
4. **Knowledge (`B`)** -- OpenSpec specifications with live **16 invariants `INV-001..INV-016`**, the ADR registry, the interactive system component map, and context zones (`confirmed`, `derived`, `private`). Fast search via native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`), Stream filter (`/`), and `vrn agent search` spans tasks, docs, and code using built-in PostgreSQL 17 search.
5. **Graph (`G`)** -- a zoomed-out map of how everything connects, powered by **`Working-Set` Dual Projection** ([ADR-0045](../../adr/ADR-0045-working-set-dual-projection-graph.md)), a `340 px` right-hand Node Inspector with pinned code excerpts, an architecture decision coverage indicator, and an honest collision radar across active tasks ([ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md)).

### Launching CLI Agents Safely

You can start and stop supported CLI coding agents (`codex`, `claude`, `agy`) on a single task or in parallel waves directly from Coordinator Chat:

- **Operator-only control:** starting and stopping agents is restricted strictly to the human operator; agents and connectors receive `403 Forbidden`.
- **Dedicated worktree and overlap checks:** before launching a process, Vernier prepares a separate checkout under `.worktrees/` and verifies the plan, dependencies, and non-overlapping file paths. Manual terminal runs (`vrn agent start`) show up live in the same active-agents strip.
- **Scrubbed environment and automatic stops:** worker processes start directly in their own process group without operator or connector tokens. A watchdog tracks stalled runs, repeated failures automatically pause dispatching, and closing the app cleanly stops all child workers.

---

## The Five Layers of Project Reality

So developers, architects, and reviewers share one coherent picture without drift, Vernier organizes every project artifact into five layers ([ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)):

| # | Layer | What Lives Here | Role |
| :---: | :--- | :--- | :--- |
| 1 | **Boundary (`boundary`)** | C4 components (`openspec/architecture.yaml`), their owned code paths, and contracts | Shows the structural skeleton of the system: where one module ends and another begins. |
| 2 | **Intent (`intent`)** | Architecture Decision Records (ADRs) and OpenSpec specifications (requirements and scenarios) | Records design agreements, constraints, and expected behavior. |
| 3 | **Work (`work`)** | Tasks (`VRN-N`), versioned plans with parts (`R1..Rn`), and allowed file scopes | The active stream of changes moving the codebase forward. |
| 4 | **Proof (`proof`)** | Diffs, isolated verification evidence, Git merge proofs, and risk profiles | Verifiable facts proving whether work is ready. |
| 5 | **Signal (`signal`)** | Quarantined emails, Jira/chat/external-AI messages, and extracted claims | External context kept behind a trust boundary until verified by a human. |

---

## Four Core Concepts -- Where to Read Next

1. **[Trust, Quarantine, and Claims](trust-and-claims.md)** -- why external messages start in quarantine, how verified facts stay separate from untrusted text, and how private notes remain invisible to agents.
2. **[Unified Reality Graph and Decision Coverage](reality-graph.md)** -- how tasks, specs, ADRs, and real code connect in one map that checks itself against actual code dependencies.
3. **[Spatial Navigation and Sliding Desk](spatial-navigation.md)** -- how to read sheets left to right without losing context and switch smoothly between the desk and the dual-lens graph.
4. **[Three-Layer Coordinator Agent](coordinator-agent.md)** -- how three isolated safety layers summarize external signals, prepare structured decisions, and run parallel waves safely.

---

## Guides and Architecture Decisions

- Guides: [Getting Started](../guide/getting-started.md), [Sliding Desk](../guide/sliding-desk.md), [Native macOS App](../guide/macos-app.md), [Coordinator Chat](../guide/coordinator.md)
- Key ADRs: [Full ADR Registry (45 accepted)](../../adr/README.md), [ADR-0001 (Acceptance and Git)](../../adr/ADR-0001-git-and-decisions.md), [ADR-0005 (Versioned Contracts)](../../adr/ADR-0005-versioned-contracts.md), [ADR-0008 (Isolated Evaluator)](../../adr/ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0012 (Decision Cockpit)](../../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0021 (Coordinator)](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0025 (Calm Craft Philosophy)](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0029 (A0-A4 Gates and Control Level)](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)
- New `v0.6.1` ADRs: [ADR-0033 (A0-as-Oracle & `spec_test_conflict`)](../../adr/ADR-0033-a0-oracle-and-escape-hatch.md), [ADR-0034 (Review Fatigue & Diff Flow)](../../adr/ADR-0034-human-oversight-and-diff-flow.md), [ADR-0035 (Shared Convention Block & DAG Waves)](../../adr/ADR-0035-wave-conventions-and-dag-scheduling.md), [ADR-0036 (Diff-Scoped Mutation Gate)](../../adr/ADR-0036-diff-scoped-mutation-gate.md), [ADR-0037 (Dual-Contour Erosion & Anti-Fragmentation)](../../adr/ADR-0037-dual-contour-arch-antifragmentation.md), [ADR-0038 (`BisectBatch` & BLRD)](../../adr/ADR-0038-speculative-batch-bisection-and-blrd.md), [ADR-0039 (Cache-Aware Context Prefix)](../../adr/ADR-0039-cache-aware-context-prefix.md), [ADR-0040 (Blob-OID AST Cache)](../../adr/ADR-0040-blob-oid-ast-cache.md), [ADR-0041 (`mergiraf` 3-Way Merge)](../../adr/ADR-0041-structural-threeway-merge-mergiraf.md), [ADR-0042 (ACP Gatekeeper)](../../adr/ADR-0042-acp-wave2-client-gatekeeper.md), [ADR-0043 (Hedwig & Anti-Rubber-Stamp)](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md), [ADR-0044 (`INV-*` Invariants & Holdout)](../../adr/ADR-0044-openspec-invariants-and-holdout-checks.md), [ADR-0045 (Working-Set Dual Projection)](../../adr/ADR-0045-working-set-dual-projection-graph.md)
- Research: [Vernier Research Library](../../research/README.md), [Harness Foundations](../../research/harness-eval-memory-and-ifc-foundations.md), [Coordinator Security](../../research/coordinator-security-and-proactive-agents.md)
