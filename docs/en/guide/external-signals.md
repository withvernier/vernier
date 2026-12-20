# External Signals, Quarantine, and Claims

Important engineering context arrives outside Git -- through email (`.eml`), Jira comments, team chats, IDE notes, and external AI bots. Vernier brings these messages through a strict **quarantine** with built-in **untrusted data protection**, so you can turn useful quotes into verified facts without letting external text sneak instructions into your coding agents.

For the underlying design (source provenance, trust boundaries, and incremental formalization), see [Concepts: Trust, Provenance, and Claims](../concepts/trust-and-claims.md), [ADR-0011](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), and [ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md).

---

## 1. How External Messages Enter Vernier

Vernier supports three controlled entry channels. Every incoming message passes through automated safety sanitization and lands in quarantine by default.

### Channel A: Local `.eml` Mail Folder (`-maildir`)

Start `vrn-desk` with `-maildir` pointing to a folder where your mail client or sync script saves `.eml` files:

```sh
vrn-desk -project -repo . -maildir "$HOME/vernier-inbox"
```

Key import rules (see [Local `.eml` Mail Import](../../maildrop.md)):

- Reads regular top-level `.eml` files only (subdirectories and symlinks are skipped) and never alters or deletes source files.
- Write to a temporary extension and rename atomically to `.eml` so Vernier never reads a half-written file.
- Deduplicates repeat messages by `Message-ID` and rebuilds reply threads from standard email headers.
- Marks imported emails as **private** and **untrusted** by default.

### Channel B: Webhooks and Bridges (Jira, Team Chat, External Bots)

External connectors -- Jira webhooks, chat bridges, or third-party AI bots -- can push messages into your local `vrn-desk` over an authenticated endpoint:

- Only an authorized connector or operator can submit messages; calls from coding agents or without valid credentials are always rejected.
- Repeated deliveries of the same event are deduplicated automatically.
- Each message records its sender kind (human, external AI, or system) and defaults to private visibility.

For exact endpoint paths, auth headers, payload fields, and `curl` examples, see the [HTTP API & MCP Reference](../../dev/api-and-mcp.md).

### Channel C: External IDE Notes via MCP (`sdd_propose_note`)

Notes submitted by external IDE agents through the `sdd_propose_note` MCP tool always enter quarantine as untrusted -- clients cannot self-endorse or override trust labels.

---

## 2. How Quarantine and Untrusted Data Protection Work

`vrn-desk` enforces strict isolation before saving or displaying any incoming message:

1. **Sanitized before storage:** Invisible Unicode characters are stripped and detected secrets are redacted before anything is stored or indexed in search. Raw secrets never reach the UI, local search, live streams, or coding agents.
2. **Never auto-bound to a task:** Even if a subject line mentions `VRN-102`, the message stays in the **External Signals** lane of Stream with a suggested task. By default (at Control Levels **`A0-A2`**), quarantined signals stay under the operator-only **`A3`** gate and are delegable only when the operator explicitly selects **`A3`** or **`A4`**, with mandatory **`A0`** machine checks enforced at every level ([ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)).
3. **Separate trust and privacy controls:**
   - **Trust:** Every external channel starts untrusted. Linking a message to a task never promotes it to trusted or removes privacy.
   - **Privacy:** Private messages are completely hidden from coding agents in state views, search, and live events; public untrusted signals have their raw text masked for agents.
4. **Graph protection and zero-tool summaries:** Untrusted or private signals cannot silently reshape architecture links or verify claims. The Chief Coordinator summarizes incoming messages in an isolated zero-tool mode ([ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)).

---

## 3. Triaging Signals in Three Actions

Vernier skips mandatory "Acknowledge" or "Mark Spam" buttons that encourage blind clicking. If a message is noise, simply ignore it -- it stays safely in quarantine and never reaches your agents.

When a signal contains a concrete claim or requirement, open it in Sliding Desk and **highlight the exact quote** to open the **selection menu**:

| Action | What Happens | When to Use |
| :--- | :--- | :--- |
| **Verify** | Records a claim and checks it against `main` and OpenSpec while tracking the specific files involved. | A colleague or external bot asserts a technical fact about code, APIs, migrations, or limits. |
| **Use (`To Plan`)** | Creates a draft criterion (for a plan, OpenSpec, or ADR) linked back to the message **without modifying** the approved plan. | The message introduces a new business rule, deadline, or requirement that should go through normal **A2** approval. |
| **Dispute** | Records contradicting evidence alongside the original claim and lights the **`!=`** marker. | The statement disagrees with real code, tests, OpenSpec, or a prior decision. |

> [!CAUTION]
> **Privacy inheritance:** Turning a quote from a private message into a draft for a public document keeps its private protection -- raw private text is never auto-published into a public Git file.

---

## 4. Claim States and the `!=` Contradiction Marker

Vernier computes each claim's status independently for the operator and for agents based on what each is allowed to see:

| State | UI Indicator | Meaning |
| :--- | :--- | :--- |
| **Contradicted** | Terracotta **`!=`** | At least one active piece of contradicting evidence exists. Both views stay visible side by side. |
| **Verified** | Verified (`ok`) | Backed by a current check against code or an explicit trusted human decision. |
| **Needs re-check** | Re-check needed | One of the specific files or contracts behind the check has changed. Prior evidence is not marked false -- just flagged for another look. |
| **Unverified** | Hypothesis **`?`** | Claim recorded with its source, but no supporting evidence yet. |

> [!NOTE]
> If the only contradicting note is private, you see **`!=`** while the agent's view stays unchanged -- keeping private remarks from leaking indirectly.

---

## 5. End-to-End Example

1. A Jira connector delivers a message from a neighboring team's AI bot: *"Regarding VRN-102: `/v1/charge` is no longer used and can be deleted."*
2. `vrn-desk` strips invisible Unicode, redacts any secrets, and places the message in **External Signals** with `VRN-102` suggested. Working agents **cannot** read its text.
3. You open the signal, highlight the sentence, and click **Verify** (or **Dispute**, pointing to live code call sites).
4. Checking `main` finds two active calls to `/v1/charge`: the **`!=`** marker lights up right under the bot's quote with file and line references.
5. If you still want to schedule a gradual deprecation, click **Use -> To Plan**. Vernier creates a draft criterion linked to the message, ready for standard **A2** plan approval and **A0 / A2 / A4** verification.

## 6. Verification Tests (for Contributors)

Run the security and ingress test suites to verify quarantine, sanitization, and claim state calculation:

```sh
go test -race -v -count=1 ./internal/desk -run 'TestEML|TestImportMail|TestProvenance|TestClaim'
go test -race -v -count=1 ./internal/security
```

## Related Reading

- [Concepts: Trust, Provenance, and Claims](../concepts/trust-and-claims.md)
- [Working in Sliding Desk](sliding-desk.md)
- [Chat-First Coordinator and Agent Management](coordinator.md)
- [ADR-0011: Context Zones and Trust Boundaries](../../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)
- [ADR-0013: External Ingress Trust Boundary, Provenance, and Claims](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)
- [HTTP API & MCP Reference](../../dev/api-and-mcp.md)
