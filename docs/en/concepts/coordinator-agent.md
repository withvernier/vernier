# Three-Loop Coordinator Agent (Chief of Staff)

The **Chief Coordinator (Chief of Staff)** is Vernier's event-driven proactive orchestration architecture ([ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)). It handles semantic triage of incoming signals, incident deduplication, and structured decision drafting (**Action Cards**) without ever mixing untrusted data into the privileged control flow or replacing the deterministic MWIS scheduler.

Instead of a single long-lived LLM daemon with broad permissions, Vernier splits coordination into **three isolated loops** separated by one-way data contracts and server-enforced security barriers. In v0.4.0, operators interact with the Coordinator through a **Chat-First** overlay (`M` / `S`) featuring live SSE turn streaming with cancellation, an embedded collapsible `ChatLiveAgentsDock`, and `ChatSettingsDrawer`.

---

## Three-Loop Architecture and Trust Boundaries

```mermaid
flowchart TB
    subgraph K1["Loop 1 - Quarantined Intake"]
        EXT["External Inputs (.eml, Jira, MCP)"] --> SEC["Server Sanitizer + redact"]
        SEC --> C1["Map-Reduce <= 8 KiB (0 tools)"]
        C1 --> GATE["Schema + Audit Gate (2D IFC)"]
    end

    subgraph K2["Loop 2 - Chief Coordinator"]
        SSE["Desk SSE Broker"] --> COAL["Event Coalescer (P0..P3)"]
        COAL --> SYNTH["TurnPacket <= 16 KiB"]
        SYNTH --> C2["Chief CLI (--resume, SSE stream, cancel)"]
        C2 --> CARDS["Action Cards (foil, digest, gate_decision)"]
    end

    subgraph K3["Loop 3 - MWIS + Supervisor + Control Gate"]
        OP["Operator (Chat-First / Override / Veto / Undo)"] --> EVAL["EvaluateControlGate (A0/A1/A2/A4; A3 locked)"]
        EVAL --> MWIS["MWIS + Supervisor"]
        MWIS --> W["CLI Workers (worktree, -pgid)"]
    end

    GATE -->|"IntakeBrief (public)"| SYNTH
    CARDS --> EVAL
```

### Why a Monolithic Orchestrator Agent Fails

A naive "single persistent chat daemon with access to email, Git, and worker spawning" breaks down in four predictable ways:

1. **Indirect Prompt Injection:** Malicious instructions embedded inside `.eml` bodies, Jira tickets, or third-party diffs hijack the control flow of a privileged orchestrator (*CaMeL*, *AgentDojo*).
2. **Context Rot and SSE Storms:** A continuous session accumulates hundreds of stale events, burns token budget, and loses coherence after `vrn-desk` restarts (*NoLiMa*, *Chroma Context Rot*).
3. **Approval Fatigue:** Streams of repetitive suggestions and prose summaries carrying synthetic "94% LLM confidence" erode operator vigilance and induce rubber-stamping (*Proactive Agent*, [ADR-0012](../../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).
4. **Non-Deterministic Execution:** Letting an LLM compute `paths` overlaps, concurrency ceilings, or retries leads to `worktree` races and cascading token burn.

---

## Loop 1: Quarantined Intake Spoke (`0 tools`, Map-Reduce)

Implements the **Dual LLM** pattern (Willison), **CaMeL** structural separation of data and control flows, and **FIDES** deterministic 2D information flow control ([ADR-0011](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)):

- **Statically zero tools (`0 tools`):** The intake process runs with zero shell, filesystem, Git, network, or MCP access inside a scrubbed `BuildAgentEnv` without secrets or tokens, bound to its own process group (`Setpgid = true`) and a strict timeout.
- **Server-side sanitization before LLM invocation:** `vrn-desk` pre-scans raw inputs via `internal/security` (stripping hidden BiDi/zero-width Unicode and redacting secrets before writing to `desk_blobs`), records `input_digest`, and assigns `integrity = untrusted` plus `confidentiality` (`public` or `private`).
- **Map-Reduce for long documents:**
  - **Map:** Long emails or threads are deterministically split into chunks `<= 8 KiB` preserving header metadata; each chunk produces a strictly typed `ChunkExtract` (`suggested_task_key`, `intent`, candidate `claims` with `quote_span`, `risk_signals`, `entities`) against a closed JSON Schema.
  - **Reduce:** The server deterministically merges chunks, validates quote spans against the sanitized `desk_blob`, and folds multi-chunk extracts into an `IntakeBrief <= 4 KiB`.
- **Fail-closed quarantine gate:** The server validates the closed JSON Schema (`additionalProperties: false`), enforces length ceilings, and re-audits every string field with `internal/security.AuditText`. Any failure moves the job to `failed_validation` -- it **never** enters Loop 2.
- **2D IFC invariance:** An `IntakeBrief` never receives `integrity = trusted` automatically, never binds a message to a task without operator action, and is excluded entirely from agent projections when `confidentiality = private`.

---

## Loop 2: Event Coalescer, Live SSE Streaming, Per-Turn Resume, and Action Cards

Implements **Proactive Agent** silence and intervention budgeting, **Context-Folding** ([ADR-0010](../../adr/ADR-0010-context-folding-and-bitemporal-memory.md)), **Progent** monotonic capability restriction, and **Magentic-UI** co-planning via editable Action Cards.

### 1. Event Coalescer and Priority Classes (`P0..P3`)

Instead of waking the Chief on every SSE event, `internal/coordinator/coalescer.go` merges bursts into one batch deduplicated by `(kind, entity_key, rev)`:

| Priority | Events | Flush Window | Behavior |
| :---: | :--- | :---: | :--- |
| **`P0`** | `operator_message`, `taint`, `breaker_tripped` | `0 ms` | Immediate flush bypassing cooldown. |
| **`P1`** | `critical`, `dispatch_stalled`, `dispatch_failed` | `<= 1000 ms` | Shortened window for rapid failure recovery. |
| **`P2`** | `decision`, `intake_ready`, `oob_git`, `pair_finish`, `pair_abort` | `coalesce_window_ms` (default `3000 ms`, `max_wait: 15000 ms`) | Standard batching of normal workflow transitions. |
| **`P3`** | `mail`, `git`, `coordinator`, `revision` | on `state_digest` change | Included only when the canonical `state_digest` actually changes. |

**Quiet Rules and Intervention Budget (`10-18%`):** The Coalescer tracks escalation share (`intervention_budget_pct`, default `15%`), enforces per-`dedupe_key` cooldowns, and suppresses idle Chief wakes whenever `state_digest` matches the last processed turn and no direct operator message arrived.

### 2. Ephemeral Synthesis, Live SSE Streaming, and Turn Cancellation

```mermaid
sequenceDiagram
    participant SSE as Desk SSE Broker
    participant Coal as Event Coalescer
    participant Synth as Ephemeral Synthesizer
    participant Chief as Chief Coordinator (CLI --resume)
    participant UI as Chat-First UI (after_seq)
    participant Store as Action Cards Store

    SSE->>Coal: Event burst (mail, decision, oob_git)
    Coal->>Coal: Deduplicate + check Quiet Rules and state_digest
    Coal->>Synth: Flush batch (P0..P3)
    Synth->>Synth: Build CoordinatorTurnPacket <= 16 KiB (no raw .eml or private)
    Synth->>Chief: Turn (Setpgid, X-VRN-Actor: agent, --resume cli_session_id)
    Chief-->>UI: Live steps, tool strip, and Markdown (GET /api/coordinator/chief/stream?after_seq=N)
    UI-->>Chief: Optional stop (POST /api/coordinator/chief/turns/{id}/cancel)
    Chief-->>Store: JSON: turn_summary + Action Cards (dedupe_key, foil, rationale)
    Note over Chief,Store: At max_turns_per_session (20) -> session compaction
```

- **Bounded packet (`CoordinatorTurnPacket <= 16 KiB`):** Before each turn, the server deterministically assembles the Coalescer batch, fresh `schedule.Report` (`compatible`, `waiting`, `active`), open `pending` Action Cards, bounded `pending_decisions` (for `A1`/`A2`/`A4`, strictly excluding `private` rows and raw `untrusted` bodies), public `IntakeBrief` summaries, `safety.control_level`, `taint`/`breaker` flags, and any prior `compaction_summary`.
- **Live SSE streaming with `after_seq` reconnect:** The operator stream (`GET /api/coordinator/chief/stream`) emits incremental reasoning steps, read-only tool calls, and clean unescaped Markdown text into a single live response bubble (`ChiefLiveTurnBubble`) with a collapsible step/tool strip -- no raw JSON framing and no static `Turn #N (running)` placeholder. Reconnecting or refreshing resumes cleanly from `after_seq` without dropping partial output.
- **Real turn cancellation (`POST /api/coordinator/chief/turns/{id}/cancel`):** Clicking **Stop** terminates the active turn's `-pgid` process group cleanly and preserves the partial reply in the conversation history.
- **Durability via Per-Turn CLI Resume:** Every turn runs as a bounded short-lived process (`claude --resume`, `codex exec resume`, `agy --resume`) storing `cli_session_id` in `coordinator_session`. Upon hitting `max_turns_per_session` (default `20`), token limits, or resume errors, the server runs deterministic **session compaction** and starts a clean session from the summary.
- **Progent privilege boundary:** Chief executes strictly under `X-VRN-Actor: agent` without operator tokens and may invoke only read-only `vrn agent` commands (`brief`, `show`, `context`, `next`, `spec`, `adr`, `arch`, `worktree audit`). Any Git write or operator API call fails closed with `403 Forbidden`.

### 3. Seven Closed Action Card Kinds (`ADR-0021`, `ADR-0029`)

| Kind | What Chief Proposes | Execution / `accept` Route |
| :--- | :--- | :--- |
| **`dispatch_batch`** | Launching a batch of MWIS-compatible parts with chosen runner profiles | Loop 3 (`approveDispatches`, re-checking MWIS, wave budget, and `breaker`) |
| **`plan_proposal`** | Draft of a new proposal or tightened plan scope | Opens/creates an A1/A2 draft (never auto-approves) |
| **`triage_intake`** | Review of a validated `IntakeBrief` (including `!=` divergences) | Operator actions: Verify / To Plan / Dispute ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)) |
| **`unblock_conflict`** | Resolution of a `waiting` blocker, path overlap, or `oob_git` drift | Navigates to task, `check-drift`, or narrow A2 path suggestion |
| **`recovery_action`** | Retrying a `stalled`/`failed` dispatch, `handoff`, or resetting the breaker | Loop 3 (`retryDispatch` / `ResetBreaker` / `handoff`) |
| **`gate_decision`** | Delegated decision for an open A1/A2/A4 gate (`answer_question`, `accept_proposal`, `approve_plan`, `approve_submit`, `merge_result`) | Always persisted first and verified by server-side `EvaluateControlGate`; when `control_level` (`a1`/`a2`/`a4`) allows, executes as `coordinator:chief` with 1-click Override/Veto/Undo |
| **`escalation_a3`** | Critical A3 blocker or active `taint` | Always Operator-only: constructive friction, mandatory `foil`, and primary source links |

**Hard card invariants:**

- Raw LLM confidence percentages are forbidden -- only verifiable references (`VRN-N`, `dispatch_id`, `intake_job_id`, `claim_id`, `sha`) are allowed.
- For `risk_level = high` and `escalation_a3`, the server enforces a non-empty **`foil`** (contrastive alternative and rollback cost).
- A partial unique index on `dedupe_key WHERE status = 'pending'` prevents duplicate cards.
- Accepting or editing a card validates `expected_state_digest`: stale cards return `409 Conflict` (`expired`), and the exact server reason is surfaced directly on the card.
- For `gate_decision`, LLM self-reported risk is never trusted: `EvaluateControlGate` validates DB truth, `riskpath`, taint state, `diff_loc <= 350`, `audit_sample_pct`, `A0` evidence, and `merge_checks`. Any blocker holds the card in `pending` with explicit reasons.

---

## Loop 3: Deterministic Execution Plane (MWIS + Supervisor + Control Gate)

Loop 3 (`internal/schedule` + `internal/desk/coordinator.go` + `internal/desk/coordinator_supervisor.go` + `internal/desk/autonomy.go`) remains the **sole** layer permitted to create `git worktree` checkouts, spawn CLI worker processes, and apply delegated gate outcomes after `EvaluateControlGate`. No Action Card can bypass path disjointness, `max_parallel`, `wave_budget`, taint checks, `FailFastBreaker`, or the human-only **`A3`** invariant.

---

## Related Reading

- [Guide: Chat-First Coordinator and Agent Management](../guide/coordinator.md)
- [Research: Coordinator Security and Proactive Agents](../../research/coordinator-security-and-proactive-agents.md)
- [Trust, Provenance, and Claims (2D IFC)](trust-and-claims.md)
- [ADR-0021: Three-Loop Coordinator Agent (Chief of Staff)](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)
- [ADR-0029: Approval Gates (A0-A4) and Unified Control Level](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)
- [HTTP API `/api/coordinator/*` and Security Policy](../../dev/api-and-mcp.md)
