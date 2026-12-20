# Trust, Quarantine, and the Claim Lifecycle

As long as a local coding agent only reads your Git repository and your own notes, trust is straightforward. The moment you bring in colleague emails (`.eml`), Jira tickets, team chats, and notes from other AI tools, two opposing traps appear: **poisoning agent context with untrusted text** or **burying engineers under manual knowledge-base bureaucracy**.

Vernier's external ingress model ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)) solves both: external messages always start in quarantine, verified facts stay strictly separated from untrusted text, and private notes remain invisible to agents.

> [!NOTE]
> For step-by-step setup of mail import (`-maildir`), the ingest API, and UI triage workflows, see the [External Signals and Quarantine Guide](../guide/external-signals.md).

---

## Why a Simple "Facts Table" Breaks Down

When connecting email and issue trackers, it is tempting to build a flat "topic -> current fact" table and put "Real / Noise" buttons on every message. In practice, that design breaks down in four ways:

1. **Silent overwrites.** If newer messages simply overwrite older rows for the same topic, a mistaken comment from an external bot (*"`/v1/charge` is no longer used"*) silently erases verified truth from your source code.
2. **Mixing different kinds of statements.** A verifiable code observation (*"`main` has two live calls to `/v1/charge`"*), a colleague's opinion, and a business decision (*"deprecate after May 1"*) require completely different proof and lifetimes.
3. **Manual tagging fatigue.** Forcing engineers to classify every incoming email creates a constant attention tax; within a week, people stop reading and click approve on autopilot.
4. **A single "tainted" switch is not enough.** One coarse flag on an agent run conflates two completely different questions: *Can we trust what this text claims?* versus *Are agents allowed to see this message at all?*

---

## Quarantine by Default: Separating Trust from Privacy

To keep those two concerns separate, the Vernier server stamps every message with two independent labels (two-dimensional information flow control; see [ADR-0011](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)) and verifies caller identity cryptographically:

1. **Server-verified identity.** The server establishes whether a caller is the human operator, a coding agent, or an external connector using session cookies and tokens. Self-reported claims from an external tool ("trust me, this is local") are ignored.
2. **Trust axis (`trusted` vs. `untrusted`).** Every email, Jira ticket, chat message, and external connector payload starts in **quarantine (`untrusted`)**. Before storage, the server strips hidden invisible Unicode characters and redacts detected secrets. External messages never auto-attach to a task thread just because they mention `VRN-123` (only a hint is saved) and never enter an agent prompt raw. Even if you manually link an email to a task, its text remains untrusted: by default (at Control Levels **`A0-A2`**) acting on quarantined ingress stays under the operator-only **`A3`** gate and is delegable only when the operator explicitly selects **`A3`** or **`A4`**, with mandatory **`A0`** checks enforced at every level ([ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)).
3. **Privacy axis (`public` vs. `private`).** Personal emails and private operator notes are stripped by the server across every agent-facing view, search index, and event stream. Privacy is **inherited automatically**: any claim or evidence derived from a private message stays private too.

> [!IMPORTANT]
> **Zero indirect leaks:** claim status (`verified`, `stale`, `contradicted`, `unverified`) is computed by the server **separately for you and for agents**. If you record a private note contradicting a claim, an agent never even sees the claim flip to contradicted (`!=`).

---

## Source, Quote, and Proof: Three Append-Only Layers

Instead of a mutable "Real" checkbox, Vernier keeps an auditable provenance chain (*where it came from -> what was quoted -> what proves or disputes it*):

1. **Message record (source passport).** An immutable record of the channel, sender kind (`human`, `external AI`, or `system`), hash of the original message, sanitized copy with secrets removed, and server-assigned trust and privacy labels.
2. **Claim (an exact quote, never overwritten).** A concrete statement anchored to the source message, exact quote location, and scope. Multiple claims about the same topic can coexist openly.
3. **Evidence ledger (append-only proof).** Immutable records across three kinds -- technical observation, human attestation, or authorized decision -- with an explicit relation:
   - **supports** -- corroborates the claim;
   - **contradicts** -- disputes the claim (both sides remain visible side by side and light up a **`!=`** conflict marker so disagreements are never buried);
   - **supersedes** -- replaces an older rule without erasing history.

### Smart Staleness Instead of Noisy Re-Checks

So technical checks do not churn on every unrelated commit in another folder, each observation fingerprints **only the specific files, specs, and contracts it inspected**:

- Commits to unrelated files **never** invalidate the check.
- Editing one of the inspected files **never** declares the earlier check "false" -- it transitions honestly to **stale (needs re-check)**.
- Vernier also stores *when a rule applies* separately from *when it was recorded*, so you can reconstruct what the team knew at any date in the past.

```mermaid
flowchart LR
    subgraph Ingress["Ingress & Sanitization"]
        RAW["External Signal (.eml / Jira / Chat / AI)"]
        CLEAN["Strip hidden chars & redact secrets"]
        PASS["Message Passport (quarantine)"]
    end

    subgraph Claims["Append-Only Provenance Chain"]
        CL["Claim (exact quote + scope)"]
        EV1["Evidence: supports (file fingerprint)"]
        EV2["Evidence: contradicts (private or public)"]
        DR["Draft criterion (plan / OpenSpec / ADR)"]
    end

    subgraph Projection["Separate Server Views"]
        OP["Operator: sees private & conflict (!=)"]
        AG["Agent: public & verified summaries only"]
    end

    RAW --> CLEAN --> PASS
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

## Zero-Bureaucracy Triage: Formalize Only What Matters

Why does Vernier avoid heavy "Fill 10 fields to add a fact" forms? Team experience (and classic incremental formalization research; see the [spatial hypertext dossier](../../research/spatial-hypertext-trails-and-sensemaking.md)) shows that forcing people to file knowledge *before* it proves useful breeds abandoned wikis.

Instead, you triage in three lightweight steps right inside your workflow:

1. **Stage 0 -- leave noise in quarantine.** Incoming messages sit quietly in External Signals. If a message is irrelevant, you click nothing: zero wasted attention and zero exposure to agents.
2. **Stage 1 -- act only on useful quotes.** When a specific sentence matters to your work, highlight the quote and choose one of three natural actions:
   - **Verify** -- check the quote against code or OpenSpec and record a fingerprinted observation;
   - **Use** -- turn the quote into a draft criterion for a plan, spec, or ADR (without altering any active approved plan);
   - **Dispute** -- record contradicting evidence and light up a `!=` conflict marker.
3. **Stage 2 -- promote through normal gates.** Any change to an active plan, spec, or source code still goes through your normal **A2** and **A4** review gates -- an external quote never bypasses tests or acceptance.

> [!TIP]
> **Core rule:** any external message can trigger *a check*, but only verifiable evidence or an authorized human decision can change project truth.

---

## Related Reading

- Guide: [External Signals and Quarantine](../guide/external-signals.md)
- Concepts: [Three-Layer Coordinator Agent](coordinator-agent.md), [Unified Reality Graph and Decision Coverage](reality-graph.md)
- Architecture decisions: [ADR-0013 (External Ingress Trust Boundary and Claims)](../../adr/ADR-0013-external-ingress-provenance-and-claims.md), [ADR-0011 (2D Information Flow Control and Tool Guards)](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0010 (Context Folding and Bi-Temporal Memory)](../../adr/ADR-0010-context-folding-and-bitemporal-memory.md), [ADR-0029 (A0-A4 Gates and Control Level)](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)
- Research: [Reality Graph and Provenance](../../research/reality-graph-reflexion-and-provenance.md), [Human-AI Verification](../../research/human-ai-verification-and-criteria-drift.md), [Spatial Hypertext and Trails](../../research/spatial-hypertext-trails-and-sensemaking.md)
