# Three-Layer Coordinator Agent

The **Coordinator Agent** helps you steer active development in Vernier: it triages incoming signals, batches routine project events, drafts structured **Action Cards**, and helps launch parallel waves of workers -- without mixing untrusted external text into privileged controls or letting a language model eyeball file conflicts ([ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)).

In the app, you talk to it in **Coordinator Chat (`M`)**, where responses stream live, all running agents stay visible, and `Wave Plan Preview` prepares parallel launches. Shift telemetry, `Review Fatigue`, `Hedwig` calibration, and `TodayShiftFriction` live separately in the **Today (`S`, `TodayShiftOverlay`)** overlay.

---

## Why One All-Powerful Agent Breaks Down

It is tempting to run one persistent chat agent, hand it access to your inbox, Git, and worker processes, and tell it to "manage the repo." In real engineering work, that monolithic setup fails in four predictable ways:

1. **Hidden instructions in untrusted text.** A single cleverly phrased sentence inside an email, Jira ticket, or third-party patch can hijack a privileged orchestrator (indirect prompt injection).
2. **Context overload and event storms.** A long-lived chat session fills up with hundreds of minor status updates, burns tokens, and loses coherence after a restart.
3. **Approval fatigue.** Streams of chatty prose and made-up "94% confident" labels train engineers to click Approve without reading ([ADR-0012](../../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).
4. **Parallel collisions.** Asking an LLM to guess whether two tasks touch overlapping files or how many times to retry a failing worker leads to Git races and runaway spend.

Vernier avoids all four failure modes by splitting coordination into **three isolated safety layers** separated by server-enforced boundaries:

```mermaid
flowchart TB
    subgraph L1["Layer 1: Quarantined Reader (0 tools)"]
        EXT["External Messages (.eml, Jira, Chat)"] --> CLEAN["Strip hidden chars & redact secrets"]
        CLEAN --> BOX["Chunked reader inside a tool-free box"]
        BOX --> VAL["Strict schema check & re-audit"]
    end

    subgraph L2["Layer 2: Coordinator (read-only)"]
        EV["Project Event Stream"] --> BATCH["Event batching & quiet rules"]
        BATCH --> CHIEF["Coordinator (live stream, stop, compact sessions)"]
        CHIEF --> CARDS["Structured Action Cards"]
    end

    subgraph L3["Layer 3: Deterministic Executor"]
        OP["Human Operator (A0..A4; mandatory A0 floor)"] --> GATE["Server gate & risk verification"]
        GATE --> SCHED["Non-overlapping scheduler + auto-pause breaker"]
        SCHED --> WORK["Isolated CLI workers in dedicated worktrees"]
    end

    VAL -->|"Short public summary"| CHIEF
    CARDS --> GATE
```

---

## Layer 1: Reading External Messages in a Tool-Free Quarantine Box

Suppose a colleague forwards a long email thread or a Jira bug arrives with attached logs. To extract useful context safely (following a dual-model separation between untrusted data and control flow -- see [ADR-0011](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md) and [ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)):

- **Zero tools.** The reader model runs inside an empty box with no shell, no filesystem, no Git, no network, no MCP tools, and no credentials, under a strict timeout. Even if an email contains a hostile prompt, there is literally nothing to invoke.
- **Sanitized before the model sees it.** The server first strips invisible Unicode characters, redacts detected secrets, and fingerprints the original content.
- **Chunked summaries for long threads.** Long messages are deterministically split into small chunks. Each chunk extracts structured notes, exact quote spans, and risk signals; the server verifies every quote against the sanitized text and folds the result into a concise summary.
- **Strict fail-closed output gate.** Any summary that violates the strict schema, exceeds length caps, or fails a second text audit is rejected and **never reaches the Coordinator**.
- **Never trusted automatically.** A quarantined summary is never upgraded to trusted fact and never attaches itself to a task without your action. Private messages are excluded from every agent-facing view.

---

## Layer 2: The Coordinator -- Calm Summaries and Decision Cards

The second layer reasons about project state and talks with you, **but it has no write access to code, Git, or merges**. It runs under the standard unprivileged agent role and can only call read-only `vrn agent` commands (`brief`, `show`, `context`, `next`, `spec`, `adr`, `arch`, `worktree audit`). Any attempt to write files or hit an operator endpoint fails closed with `403 Forbidden`.

### Quiet by Default: Event Batching

Instead of waking up on every file save or minor background event, the server batches bursts into a single turn across four urgency tiers:

| Urgency | Trigger Events | Behavior |
| :---: | :--- | :--- |
| **Immediate (`P0`)** | Your chat message, a security hold, or an automatic safety pause after failures | Wakes immediately with zero delay. |
| **Fast (`P1`)** | Critical blocker, stalled worker, or failed worker run | Short window (under 1 second) for quick recovery. |
| **Standard (`P2`)** | New decision, ready intake summary, external branch commits, completed `vrn pair` session | Batched over a few seconds into one coherent turn. |
| **Background (`P3`)** | Routine mail or revision updates | Included only when meaningful project state actually changed. |

When nothing meaningful has changed and you have not sent a message, the Coordinator stays silent. A built-in **10-18% intervention budget** and per-topic cooldowns keep routine noise out of your way.

### Live Streaming, Real Stop, and Fresh Context

- **Bounded snapshot instead of endless history.** Before each turn, the server builds a compact packet: the current event batch, ready/waiting/active tasks, open Action Cards, safety status, and any previous session summary -- strictly excluding private records and raw external messages.
- **Live streaming with seamless reconnect.** Chat displays reasoning steps, read-only lookups, and clean Markdown as they arrive. Refreshing the window or reconnecting picks up right where the stream paused without losing partial output.
- **Real Stop button.** Clicking Stop terminates the active turn's process group cleanly and preserves the partial reply in chat history.
- **Automatic session compaction.** Each turn runs as a short resumable CLI call; once a session reaches its turn or token limit, the server compacts the history into a concise summary and starts a fresh session before context degrades.

### Action Cards Instead of Vague Advice

Whenever the Coordinator recommends action, it creates one of **seven structured Action Card types**:

| Card | What the Coordinator Proposes | What Happens Next |
| :--- | :--- | :--- |
| **Wave Dispatch** | Launch a batch of tasks whose file paths do not overlap | Routed to Layer 3, which re-checks path isolation, budgets, and safety pauses. |
| **Plan Draft** | Create a new proposal or tighten an existing plan's file boundaries | Opens an `A1`/`A2` draft for review (never auto-approves). |
| **Intake Triage** | Review a validated summary from quarantine (including `!=` conflicts) | Offers operator actions: Verify, Use in Plan, or Dispute ([details](trust-and-claims.md)). |
| **Unblock Conflict** | Resolve a waiting dependency, path overlap, or unexpected branch drift | Navigates to the task, drift check, or narrower file scope suggestion. |
| **Recovery** | Retry a stalled/failed worker, hand off work, or reset a safety pause | Executed by Layer 3 after re-verifying constraints. |
| **Gate Decision** | Apply a delegated decision on an open `A1`, `A2`, `A3` (when opted in at `A3`/`A4`), or `A4` gate | The server independently verifies risk and `A0` evidence; if your Control Level allows it, applies the outcome with 1-click Override/Undo. |
| **A3 Escalation** | Critical blocker, high-risk diff, protected perimeter, `diff > 350 LOC`, IFC taint, or quarantined intake | Held for the operator by default at `A0-A2` with alternative and rollback cost; delegable only on explicit opt-in at `A3`/`A4` with green `A0`. |

**Hard card guarantees:**

- No synthetic "AI confidence %" badges -- only verifiable links to tasks, runs, claims, and commits.
- High-risk cards and `A3` escalations must explicitly explain the **alternative and rollback cost** before you decide.
- Duplicate pending cards for the same issue are blocked automatically.
- If the repository changes while you are thinking, the server rejects the stale card (`409 Conflict`) and explains what changed right on the card instead of applying an outdated action.

---

## Control Levels A0-A4 in Everyday Practice

Your cumulative Control Level (**`A0 | A1 | A2 | A3 | A4`**, see the canonical matrix in [How Vernier Works](overview.md)) sets the exact boundary between Coordinator advice and server-verified delegation ([ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)):

- **`A0` (Default -- Suggest Only):** The Coordinator summarizes events and prepares cards while you manually answer questions, approve plans, accept parts, and merge branches. Only deterministic `A0` machine checks run automatically.
- **`A1` (Routine Clarifications):** The Coordinator answers routine `A1` clarifications on your behalf as visible decision cards that you can override in one click.
- **`A2` (Low-Risk Plans and Part Acceptance):** With 100% green `A0` checks, the Coordinator approves low/medium-risk plans and submissions (`<= 350 LOC`, outside protected perimeter, no IFC taint or quarantine), leaving `A3` and `A4` merges operator-only.
- **`A3` (Explicit Operator Opt-In -- `A1 + A2 + A3`):** Lifts the operator hold on `A3` gates (critical blockers, high-risk diffs, protected perimeter, `diff > 350 LOC`, IFC taint, quarantined intake) while keeping `A4` local merges operator-only. The server still computes risk from DB and Git truth (never trusting LLM self-reports) and enforces 100% passing `A0` checks.
- **`A4` (Cumulative `A1 + A2 + A3 + A4`):** Adds local Git merging for verified branches into a clean target branch after a brief veto window -- with atomic 1-click Undo. Changing `control_level` (`PUT /api/coordinator/autonomy`), `override`, `veto`, `undo`, and `git push` remain strictly operator-only at every level.

### Dynamic `Hedwig` Calibration and `Anti-Rubber-Stamp Guard` ([ADR-0043](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md))

On top of the static `A0..A4` selector, Vernier runs the **Hedwig** calibrator (`internal/desk/coord/hedwig.go`, `EvaluateAutonomyGateWithHedwig`):

- **Bounded `+/-1` step size.** Using observed outcomes in `autonomy_audit_log` (override/veto rates, escalation history, and check stability), Hedwig recommends raising or lowering the control level by at most one step per cycle. Recommendations and audit context appear in `TodayShiftOverlay` (`S`) and `GlobalSettingsDialog`, keeping the top-bar `ControlLevelSwitcher` uncluttered.
- **Fail-closed `Anti-Rubber-Stamp Guard`.** Whenever shift telemetry detects stamping risk (`rubber_stamp_risk`), a diff is high-risk, touches protected paths, or hits an `A3` gate, the guard unconditionally blocks auto-delegation and routes the decision back to the operator (`anti_rubber_stamp_guard`).

---

## Live ACP Transport and Write-Time `Gatekeeper` ([ADR-0032](../../adr/ADR-0032-acp-transport-and-coordinator-client.md), [ADR-0042](../../adr/ADR-0042-acp-wave2-client-gatekeeper.md))

The Coordinator and workers support live **Agent Client Protocol (ACP)** transport in the leaf stdlib package `internal/coordinator/acp/` with zero external dependencies:

- **Fail-closed write-time `Gatekeeper`.** Every tool permission request is validated at write time: `AllowedPaths` for the active run are enforced, writes to `.git` and `openspec/specs` are blocked, and shell commands pass through a read-only filter. Without an attached permission handler, the client denies requests by default.
- **Sliding-window `LoopDetector`.** Detects repetitive no-progress tool loops and halts stalled workers before budgets burn out.
- **Loopback read-only MCP validation (`ValidateReadOnlyMCPServers`).** Permits only local loopback read-only MCP servers; secrets are scrubbed from the child environment, and cancellation terminates the entire process group (`-pgid`).

---

## Layer 3: Deterministic Execution -- Waves, `Wave Plan Preview`, and Safe Merging

The third layer is plain deterministic server code with no language model involved. **Only this layer** may create Git worktrees, start CLI workers, schedule waves, or apply approved outcomes.

- **`Wave Plan Preview`, `Shared Convention Block`, and DAG layers ([ADR-0035](../../adr/ADR-0035-wave-conventions-and-dag-scheduling.md), [ADR-0039](../../adr/ADR-0039-cache-aware-context-prefix.md)).** Before dispatching a wave, `POST /api/waves/plan` (rendered by **`WavePlanPreview`** in the live agents dock) produces deterministic overlap diagnostics (`exact`, `nested`, `glob`), schedules conflicting parts into sequential **DAG layers (`SuggestedLayers`)**, and freezes an immutable **`Shared Convention Block`** (`work_run.convention_block`) so every worker in the wave shares the same `stable_prefix_sha` for prompt KV-cache hits.
- **Safe batch merging: `BLRD`, `BisectBatch`, and `mergiraf` ([ADR-0038](../../adr/ADR-0038-speculative-batch-bisection-and-blrd.md), [ADR-0041](../../adr/ADR-0041-structural-threeway-merge-mergiraf.md)).** Before batch integration, **`BLRD`** (`EvaluateBatchRisk`, `PartitionSafeBatches` / `SelectSafeBatches`) deterministically partitions risky batches into safe sub-batches. If a combined check fails, speculative binary bisection **`BisectBatch`** isolates the culprit or `InteractionConflict` in `O(log N)` probes while enforcing `probe(Passed) == true` (`INV-015`). For 3-way merge conflicts, the optional **`mergiraf`** adapter (`VRN_STRUCTURAL_MERGE=1`) performs structural merging with a strict timeout and conflict-marker verification, falling back fail-safely to contactless `git merge-tree`.
- **Automatic brakes on repeated failures.** The server enforces concurrency caps, per-wave budgets, and stall watchdogs. If consecutive worker runs fail, a circuit breaker automatically pauses new dispatches until you inspect what went wrong.
- **Non-negotiable `A0` fail-closed floor.** No Action Card or Control Level can bypass file-boundary isolation, deterministic `A0` machine checks (`Evaluator`, `-mutate`, `test-guard`, `spec validate`, `reflexion -strict`, `erosion`, `holdout`/`ProtectedPaths`, `merge_checks`), clean target branch enforcement, operator-only level mutation (`403 Forbidden` for agents), or the operator-only `A3` gate below level `A3`.

---

## Related Reading

- Guide: [Coordinator Chat and Agent Management](../guide/coordinator.md)
- Concepts: [Trust, Quarantine, and Claims](trust-and-claims.md), [How Vernier Works](overview.md)
- Architecture decisions: [ADR-0021 (Three-Layer Coordinator Agent)](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0029 (A0-A4 Gates and Control Level)](../../adr/ADR-0029-control-level-and-a0-a4-gates.md), [ADR-0032 (ACP Transport)](../../adr/ADR-0032-acp-transport-and-coordinator-client.md), [ADR-0035 (Shared Convention Block & DAG Waves)](../../adr/ADR-0035-wave-conventions-and-dag-scheduling.md), [ADR-0038 (`BisectBatch` & BLRD)](../../adr/ADR-0038-speculative-batch-bisection-and-blrd.md), [ADR-0041 (`mergiraf` 3-Way Merge)](../../adr/ADR-0041-structural-threeway-merge-mergiraf.md), [ADR-0042 (ACP Gatekeeper)](../../adr/ADR-0042-acp-wave2-client-gatekeeper.md), [ADR-0043 (Hedwig & Anti-Rubber-Stamp)](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)
- Research: [Coordinator Security and Proactive Agents](../../research/coordinator-security-and-proactive-agents.md)
- Protocol details: [HTTP API `/api/coordinator/*` and Security Policy](../../dev/api-and-mcp.md)
