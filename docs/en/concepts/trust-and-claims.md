# Trust, Provenance, and the Claim Lifecycle (ADR-0013)

As long as a local coding agent interacts only with Git and the developer's own notes, the trust boundary stays simple. The moment you connect colleague emails (`.eml`), Jira tickets, team chats, and third-party AI bots, two opposing risks appear: **poisoning agent context with untrusted text** or **burying engineers under manual knowledge-base bureaucracy**.

This document explains why [ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md) is built on **W3C PROV-DM**, **2D Information Flow Control (2D-IFC)**, and Shipman & Marshall's **incremental formalization**.

> [!NOTE]
> For step-by-step setup of `-maildir`, `POST /api/ingest`, and UI triage workflows, see the [External Signals and Quarantine Guide](../guide/external-signals.md).

---

## Why a Flat "Facts Table" Breaks Down

When integrating external messages, it is tempting to store a flat knowledge table keyed by `UNIQUE(topic_key)` with "Real / Noise" buttons on every message. Auditing `vrn-desk` and HCI/database research shows why that design inevitably degrades:

1. **Silent conflict overwrites:** `ON CONFLICT DO UPDATE` erases an earlier truth with the most recent message. If an external AI bot mistakenly writes that `/v1/charge` is unused, it overwrites verified knowledge from source code.
2. **Conflating distinct claim types:** A technical observation (*"there are two live calls to `/v1/charge` in `main`"*), a colleague's opinion, and a business agreement (*"deprecate after May 1"*) have completely different verification methods and lifetimes.
3. **Click-fatigue rubber-stamping:** Mandatory manual classification on every incoming email taxes attention; within a week, users stop reading and click approve mechanically.
4. **A single `tainted` boolean is insufficient:** A coarse run-level taint flag (cleared by a global `endorse_run`) fails to separate **text trustworthiness (integrity)** from **message confidentiality (privacy)**.

---

## 2D Information Flow Control (2D-IFC) and Default-Deny

Drawing on classic information-flow models (Bell-LaPadula, Biba, Denning, DLM; see [RealityGraph and Provenance Dossier](../../research/reality-graph-reflexion-and-provenance.md) and [ADR-0011](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)), Vernier enforces principal identity alongside two orthogonal server-owned labels on every message:

1. **Server-verified principals (`ResolvePrincipal`, fail-closed):** The server establishes caller identity (`operator`, `agent`, `connector`, `unknown`) cryptographically via `vrn_operator_session` cookie, `operator.token`, or `connector.token`. Client self-assertions such as `endorsed: true` or `provenance: trusted_local` over MCP are ignored.
2. **Integrity axis (`integrity: trusted | untrusted`):** All external channels (`eml`, `jira`, `messenger`) and MCP calls default to `untrusted`. External messages never auto-attach to a task thread via `VRN-N` regex matching (only `suggested_task_id` is stored) and never enter agent prompts raw. Even linking a message to a task as an operator **does not promote** its text integrity, and quarantined external ingress remains under the human-only **`A3`** gate ([ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)).
3. **Confidentiality axis (`confidentiality: public | private`):** Personal emails, `.eml` imports, and private notes are isolated across server projections (`/api/state`, `/api/blobs/{sha256}`, `/api/claims`, `/api/search/universal`, and operator-only SSE `events:operator`). Confidentiality is **inherited** by all derived claims and evidence records.

> [!IMPORTANT]
> **Principal-scoped `claim_state`:** Claim state (`verified`, `stale_input`, `contradicted`, `unverified`) is computed **separately per principal** after filtering the evidence visible to that principal. If the operator records a `private` contradiction, an agent never sees even an indirect flip to `contradicted` (`!=`).

---

## W3C PROV-DM and Bi-Temporality: Who Said It and What Proves It

Instead of a binary "Real" checkbox, [ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md) implements the canonical **W3C PROV-DM** triad (*Entity - Activity - Agent*) through three append-only PostgreSQL 17 tables:

1. **`message_provenance`** *(ingress passport)* -- records channel, `external_id`, `external_revision`, `sender_kind` (`human` / `external_ai` / `system`), `original_sha256`, `sanitized_blob_sha256` (after stripping zero-width Unicode and redacting secrets), and server-assigned `integrity` and `confidentiality`.
2. **`claim`** *(statement, no `UNIQUE` topic key)* -- concrete assertion tied to `origin_message_id`, exact quote locator (`source_locator`), and `scope`.
3. **`claim_evidence`** *(evidence ledger)* -- immutable records across three kinds (technical observation, human attestation, authorized decision) with explicit relations:
   - `supports` -- corroborates the claim;
   - `contradicts` -- disputes the claim (both records stay side by side, lighting the **`!=`** marker);
   - `supersedes` -- replaces an older rule without erasing history.

### Canonical `input_digest` and Bi-Temporality

So observations do not churn on every unrelated commit, technical checks record a **canonical fingerprint of relevant inputs (`input_digest`)** (specific files, specs, and contracts -- as in `internal/desk/recheck_eval.go`):

- Advancing `HEAD` in unrelated files **never** invalidates an observation.
- Modifying a tracked input **never** declares a prior observation false -- it transitions honestly to **`stale_input`** ("re-check needed").
- Valid time (`valid_from` / `valid_until`) and transaction time (`recorded_at`) are stored separately, allowing exact historical reconstruction.

```mermaid
flowchart LR
    subgraph Ingress["Ingress & Sanitization (Fail-Closed)"]
        RAW["External Signal (.eml / Jira / Chat / AI)"]
        AUDIT["Strip Zero-Width & Redact Secrets"]
        PASS["message_provenance Passport (untrusted)"]
    end

    subgraph Claims["Append-Only W3C PROV-DM Triad"]
        CL["claim (statement + scope)"]
        EV1["claim_evidence: supports / observation (input_digest)"]
        EV2["claim_evidence: contradicts (private or public)"]
        DR["Draft criterion (plan / openspec / adr)"]
    end

    subgraph Projection["Principal-Scoped Server Projection"]
        OP["Operator: sees private and conflict (!=)"]
        AG["Agent: public and trusted summaries only"]
    end

    RAW --> AUDIT --> PASS
    PASS -.->|"Action: Verify"| CL
    PASS -.->|"Action: Use"| DR
    CL --> EV1
    CL --> EV2
    EV1 --> OP
    EV2 --> OP
    EV1 --> AG
    EV2 -.->|"private filtered by server"| AG
```

---

## Incremental Formalization (Shipman & Marshall)

Why does Vernier avoid rigid "Add Fact to Knowledge Base" forms? Shipman and Marshall's classic study (*Formality Considered Harmful*, CSCW 1999; see [Spatial Hypertext Dossier](../../research/spatial-hypertext-trails-and-sensemaking.md)) showed that forcing upfront formalization before usefulness is clear drives users away and breeds abandoned wikis.

Instead, Vernier applies **incremental formalization directly inside the workflow**:

1. **Stage 0 (raw signal in quarantine):** The message sits quietly in the External Signals lane. If it is noise, you click nothing -- zero cognitive tax, zero exposure to agents.
2. **Stage 1 (just-in-time action):** Only when a specific sentence matters do you highlight the quote and choose one of three natural actions:
   - **Verify** -- check against code/OpenSpec and record an observation pinned by `input_digest`;
   - **Use** -- turn the quote into a draft criterion for a plan, OpenSpec spec, or ADR (without mutating the active approved plan);
   - **Dispute** -- record contradicting evidence and light the `!=` marker.
3. **Stage 2 (approved contract):** Any update to an active plan, OpenSpec spec, or source code passes through standard **A2** and **A4** gates -- an external claim never substitutes for `git_proof` and acceptance.

> [!TIP]
> **Core rule of ADR-0013:** Any message may trigger *verification*, but only verifiable evidence or an authorized human decision within scope can change project truth.

---

## Related ADRs and Reading

- [ADR-0013: External Ingress Trust Boundary, Provenance, and Claims](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)
- [ADR-0011: 2D IFC and Monotonic PreToolUse](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)
- [ADR-0010: Context-Folding and Bi-Temporal Memory](../../adr/ADR-0010-context-folding-and-bitemporal-memory.md)
- [ADR-0029: Approval Gates (A0-A4) and Human-Only A3 Invariant](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)
- [Dossier: RealityGraph, Reflexion, and Provenance](../../research/reality-graph-reflexion-and-provenance.md)
- [Dossier: Human-AI Verification and Criteria Drift](../../research/human-ai-verification-and-criteria-drift.md)
- [Dossier: Spatial Hypertext, Trails, and Sensemaking](../../research/spatial-hypertext-trails-and-sensemaking.md)
- Practical guide: [External Signals and Quarantine](../guide/external-signals.md)
