# How Vernier Works: Plan, Isolation, Independent Proof, and Clean Merge

**Vernier** is a local-first Spec-Driven Development workspace and decision cockpit for building software with AI coding agents on top of Git and PostgreSQL 17.

When an agent can write 500 lines of code in two minutes, typing stops being the bottleneck. The real bottleneck becomes **knowing what changed, whether it matches your intent, and whether it is safe to merge**. The typical "long chat -> massive Pull Request -> hurried review" loop creates an illusion of control: smooth summaries and made-up confidence scores nudge engineers into approving changes nobody thoroughly verified ([ADR-0012](../../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).

Vernier changes the workflow itself by separating **code execution**, **independent verification**, and **accountable human decisions**.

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

## Four Workspaces in One Local App

Your daily workflow lives inside one local application (`Vernier.app` on macOS per [ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md) or browser `vrn-desk`, localized in 9 UI languages per [ADR-0028](../../adr/ADR-0028-i18n-and-multilingual-docs.md)) with native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`) and the Stream filter (`/`):

1. **Sliding Desk** -- a horizontal chain of sheets (task stream, task details, diff, plan, ADR, system component) that open left to right while keeping your scroll position and showing verified links beside your active sheet.
2. **Coordinator Chat (`M` / `S`)** -- live streaming conversation with the Coordinator, a day-grouped session rail with auto-titles and search, real mid-turn cancellation, a bottom collapsible live agents dock (including runs started manually in your terminal), and parallel wave launches; global **Settings** (Coordinator / Runners / Journal) open straight from the top bar.
3. **Knowledge (`B`)** -- OpenSpec specifications, the ADR registry, the interactive system component map, and context zones (`confirmed`, `derived`, `private`). Fast search via native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`), Stream filter (`/`), and `vrn agent search` spans tasks, docs, and code using built-in PostgreSQL 17 search.
4. **Graph (`G`)** -- a zoomed-out map of how everything connects, with two clean lenses, an architecture decision coverage indicator, and an honest collision radar across active tasks ([ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md)).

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
- Key ADRs: [Full ADR Registry](../../adr/README.md), [ADR-0001 (Acceptance and Git)](../../adr/ADR-0001-git-and-decisions.md), [ADR-0005 (Versioned Contracts)](../../adr/ADR-0005-versioned-contracts.md), [ADR-0008 (Isolated Evaluator)](../../adr/ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0012 (Decision Cockpit)](../../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0021 (Coordinator)](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0025 (Calm Craft Philosophy)](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0029 (A0-A4 Gates and Control Level)](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)
- Research: [Vernier Research Library](../../research/README.md), [Harness Foundations](../../research/harness-eval-memory-and-ifc-foundations.md), [Coordinator Security](../../research/coordinator-security-and-proactive-agents.md)
