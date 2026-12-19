# External Signals, Quarantine, and Claims (ADR-0013)

Important engineering context arrives outside Git -- through email (`.eml`), Jira comments, team chats, MCP notes, and external AI bots. Vernier ingests these external signals through a strict **quarantine boundary**, enforces **2D Information Flow Control (IFC)** and a **Graph Firewall**, and lets you turn useful quotes into verifiable claims without letting untrusted text inject instructions into your coding agents.

For the theoretical model (W3C PROV-DM, 2D IFC, and incremental formalization), see [Concepts: Trust, Provenance, and Claims](../concepts/trust-and-claims.md), [ADR-0011](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), and [ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md).

---

## 1. Controlled Ingress Channels

External messages enter `vrn-desk` through three controlled channels. Every channel passes through the security sanitizer (`internal/security`) and enters quarantine by default.

### Channel A: Local `.eml` Maildrop (`-maildir`)

Start `vrn-desk` with `-maildir` pointing to a folder where your mail client or sync script drops `.eml` files:

```sh
vrn-desk -project -repo . -maildir "$HOME/vernier-inbox"
```

Key maildrop guarantees (see [docs/maildrop.md](../../maildrop.md)):

- Reads regular top-level `.eml` files only (subdirectories and symlinks are skipped) and never modifies or deletes source files.
- Write to a temporary extension and atomically rename to `.eml` so imports never observe partial files.
- Deduplicates by `Message-ID` and reconstructs threads from RFC 5322 `In-Reply-To` and `References` headers.
- Marks imported `.eml` messages as `confidentiality: "private"` and `integrity: "untrusted"` by default.

### Channel B: Programmatic HTTP Ingress (`POST /api/ingest`)

Jira webhooks, chat bridges, and external AI connectors push normalized events to `http://127.0.0.1:8791/api/ingest`.

**Fail-closed authorization:**

- Only `connector` (`X-VRN-Connector-Token` from `0600` file `~/.vernier/connector.token`) or `operator` (`X-VRN-Operator-Token` / `vrn_operator_session` cookie) may call `POST /api/ingest`.
- Calls as `agent` (`X-VRN-Actor: agent`) or without valid credentials always return **`403 Forbidden`**.
- Required CSRF/origin headers: `X-VRN-Desk: 1`, `Origin: http://127.0.0.1:8791`, `Content-Type: application/json`.

```sh
TOKEN="$(cat ~/.vernier/connector.token)"

curl -fsS -X POST "http://127.0.0.1:8791/api/ingest" \
  -H "Content-Type: application/json" \
  -H "Origin: http://127.0.0.1:8791" \
  -H "X-VRN-Desk: 1" \
  -H "X-VRN-Connector-Token: ${TOKEN}" \
  -d '{
    "channel": "jira",
    "external_id": "JIRA-321",
    "external_revision": "v1",
    "sender": "Billing AI Bot",
    "sender_kind": "external_ai",
    "author_principal_id": "bot:jira-ai",
    "title": "Re: VRN-102 remove /v1/charge",
    "body": "Regarding VRN-102: /v1/charge is no longer used and can be deleted.",
    "private": false
  }'
```

Key payload fields (`internal/desk/ingest.go`):

- `channel` *(required)*: `"eml"`, `"jira"`, or `"messenger"`.
- `external_id` *(required)* and optional `external_revision`: idempotent deduplication key `(channel, external_id, external_revision)`. Repeat deliveries return `deduplicated: true`.
- `sender`, `sender_kind` (`"human"`, `"external_ai"`, `"system"`), and `author_principal_id`: recorded in `message_provenance`.
- `parent_external_id` / `parent_letter_id`: attaches a reply to a parent thread message.
- `private` *(optional)*: defaults to `true` (`confidentiality: "private"`) when omitted.

### Channel C: MCP (`sdd_propose_note`)

External IDE agents calling the Streamable HTTP `/mcp` tool `sdd_propose_note` always write `integrity: "untrusted"` notes into quarantine. Any client attempt to pass `endorsed: true` or `provenance: trusted_local` is ignored on the server.

---

## 2. Quarantine, 2D IFC, and the Graph Firewall

`vrn-desk` enforces strict isolation before a message is persisted or rendered:

1. **Sanitization before storage:** Invisible Unicode characters (`Zero-Width`, BiDi overrides) are stripped and detected secrets (`gitleaks/v8`) are redacted **before** writing the sanitized blob (`sanitized_blob_sha256`) to `desk_blobs`. Raw secrets never reach `/api/state`, universal search (`POST /api/search/universal`), SSE, or MCP.
2. **No automatic task binding:** Even when a subject mentions `VRN-102`, the message stays in `status: "pending"` with `suggested_task_id: "VRN-102"` inside the **External Signals** lane of Stream. Quarantined untrusted ingress always stays under the human-only **`A3`** gate ([ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)).
3. **2D IFC labels (`integrity` x `confidentiality`):**
   - **Integrity (`trusted` vs `untrusted`):** External channels and MCP start `untrusted`. Linking a message to a task never promotes its integrity.
   - **Confidentiality (`private` vs `public`):** Private messages are stripped completely from `agent` projections of `GET /api/state` and universal search, and return `403` on `GET /api/blobs/{sha256}`. Public `untrusted` messages have their raw body redacted (`body_redacted: true`) for agents, and private SSE events flow only on `events:operator`.
4. **Graph Firewall and Quarantined Intake Spoke:** In `RealityGraph`, edges originating from `untrusted` or `private` signals cannot cross into trusted 2-hop bridges or elevate a claim to `verified`. Loop 1 of the Chief Coordinator ([ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)) summarizes untrusted ingress with **0 tools**, producing a validated `IntakeBrief` for `triage_intake` cards in Coordinator Chat.

---

## 3. Triaging Signals with Three Actions

Vernier avoids mandatory "Acknowledge / Mark Spam" buttons that encourage blind clicking. If a signal is noise, ignore it -- it remains safely quarantined.

When a message contains a concrete claim, open it in Sliding Desk and **highlight the exact quote** to open `SelectionToolbar`:

| Action | Server Behavior | When to Use |
| :--- | :--- | :--- |
| **Verify** | Creates a claim (`POST /api/claims`) bound to a canonical fingerprint of relevant inputs (`input_digest`) against `main` and OpenSpec. | A colleague or external bot asserts a technical fact about code, APIs, migrations, or limits. |
| **Use (`To Plan`)** | Creates a claim and an idempotent draft criterion (`POST /api/claims/{id}/draft` for `plan`, `openspec`, or `adr`) linking back to the source **without mutating** the active approved plan. | The message defines a new requirement or deadline that should go through standard **A2** approval. |
| **Dispute** | Records contradicting evidence (`POST /api/claims/{id}/evidence` with `relation: "contradicts"`), preserving **both** claims side by side and lighting the **`!=`** divergence marker. | The assertion disagrees with code, tests, OpenSpec, or a prior decision. |

> [!CAUTION]
> **Confidentiality inheritance:** Turning a quote from a `private` message into a draft for a public document (`plan`, `openspec`, or `adr`) propagates `private` confidentiality to the derived claim -- raw private text is never auto-published into a public Git artifact.

---

## 4. Claim States and the `!=` Divergence Marker

`vrn-desk` computes `claim_state` **independently per principal** (operator vs agent) after filtering evidence visible to that principal:

| `claim_state` | UI Indicator | Meaning |
| :--- | :--- | :--- |
| **`contradicted`** | Terracotta **`!=`** | At least one active contradicting piece of evidence exists. Both positions remain visible side by side. |
| **`verified`** | Verified (`ok`) | Backed by a current supporting observation (matching `input_digest`) or an authorized human decision with `integrity=trusted`. |
| **`stale_input`** | Re-check needed | A specific input in `input_digest` changed (file, spec, or contract). Prior evidence is not marked false, just flagged for re-verification. |
| **`unverified`** | Hypothesis **`?`** | Claim recorded with provenance, but no supporting evidence yet. |

> [!NOTE]
> If the only contradicting evidence is `private`, the operator sees **`!=`** while the agent's projection remains unchanged -- preventing side-channel leaks of private remarks.

---

## 5. End-to-End Example

Walk through a concrete scenario from [ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md):

1. A Jira connector posts a message from a neighboring team's AI bot to `POST /api/ingest`:
   *"Regarding VRN-102: `/v1/charge` is no longer used and can be deleted."*
2. `vrn-desk` strips invisible Unicode and redacts secrets, persists `sanitized_blob_sha256`, and places the message into **External Signals** with `suggested_task_id: "VRN-102"` (`status: "pending"`, `integrity: "untrusted"`). Working agents **cannot** read its text.
3. You highlight the sentence and click **Verify** (or **Dispute**, referencing live code call sites).
4. Checking `main` finds two active calls to `/v1/charge`:
   - the **`!=`** marker lights directly under the bot's quote with file and line references;
   - both records remain queryable via `GET /api/claims?origin_message_id=42`.
5. If you still want to schedule a gradual deprecation, click **Use** -> `target: "plan"`. Vernier creates a draft criterion linked to the source message, which then goes through normal **A2** plan approval and **A0/A2/A4** verification.

## 6. Verification Tests (for Contributors)

Run the targeted security and ingress tests to verify quarantine, sanitization, and claim state calculation:

```sh
go test -race -v -count=1 ./internal/desk -run 'TestEML|TestImportMail|TestProvenance|TestClaim'
go test -race -v -count=1 ./internal/security
```

## Related Reading

- [Concepts: Trust, Provenance, and Claims](../concepts/trust-and-claims.md)
- [Working in Sliding Desk](sliding-desk.md)
- [Chat-First Coordinator and Agent Management](coordinator.md)
- [ADR-0011: Context Zones and 2D IFC](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)
- [ADR-0013: External Ingress Trust Boundary, Provenance, and Claims](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)
- [HTTP API (`POST /api/ingest`, `/api/claims`) and MCP](../../dev/api-and-mcp.md)
