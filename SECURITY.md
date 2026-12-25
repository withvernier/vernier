# Security Policy

## Local-First and Remote Server Threat Model

**Vernier** supports two explicit `vrn-desk` deployment modes (`--mode=local` by default, or `--mode=remote` / `VRN_MODE=remote`):

- **Local mode (`--mode=local`, default):** single-operator local development tool where `vrn-desk` binds to loopback (`127.0.0.1`) and PostgreSQL 17 communicates over a local Unix socket inside the instance data directory (`~/.vernier` or `~/.vernier-demo`). **Do not expose a `--mode=local` server on a shared network** or reverse-proxy it externally without switching to `--mode=remote` (or placing an independent authentication gateway in front of it).
- **Remote server mode (`--mode=remote`, [`ADR-0050`](docs/adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md), [`ADR-0051`](docs/adr/ADR-0051-external-postgresql-and-headless-server-deployment.md)):** fail-closed multi-user deployment behind HTTPS with external PostgreSQL 17 (`DATABASE_URL` with TLS):
  - **No ambient local trust:** automatic local operator cookie issuance on `GET /`, unauthenticated `X-VRN-Actor: agent`, and open loopback `/mcp` are completely disabled. Browser callers authenticate through OAuth2/OIDC (PKCE `S256`, `state`, `nonce`) using DB-backed `vrn_user_session` cookies (`HttpOnly; Secure; SameSite=Lax`, stored as SHA-256 hashes in `user_session`); CLI, runners, connectors, and MCP clients must present verified `Authorization: Bearer` tokens (`vrn_pat_`, `vrn_agt_`, `vrn_con_`, or configured static tokens).
  - **RBAC and `private` isolation (`project-human-only`):** server-side roles (`admin`, `maintainer`, `member`, `viewer`, plus `agent`/`connector`) govern all routes. `private` items are visible strictly to authorized project humans (`admin`, `maintainer`) and are never disclosed to `agent`, `connector`, `viewer`, or unauthenticated callers.
  - **Host/RCE and proxy hardening:** host workspace launching (`POST /api/workspace`) is disabled, runner binaries (`--runner-allowed-binaries`) and RAG source roots (`--rag-allowed-roots`) require explicit server allowlists, `X-Forwarded-*` headers are accepted solely from configured `--trusted-proxies` CIDRs, and `Host`/`Origin` validation enforces `--public-url` HTTPS origin matching.
- The HTTP layer (`internal/desk/http.go`, `internal/desk/routes/security.go`) enforces defensive headers (`Cache-Control: no-store`, strict `Content-Security-Policy`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`), validates `Host`, `Origin`, and `Sec-Fetch-Site`, requires `X-VRN-Desk: 1` (or a Bearer token) on `/api/*`, derives the caller principal through `ResolvePrincipal`, and caps request bodies at `128 KiB`.
- External integration credentials (for example, Jira) are read solely from server-side environment variables and are never sent to the browser.

### Reporting a Vulnerability (Responsible Disclosure)

If you discover a security vulnerability in Vernier (hook perimeter bypass, secret leak, `ResolvePrincipal` bypass, command injection, or zone isolation breach):

1. **Do not disclose** vulnerability details, proof-of-concept exploits, or live credentials in public GitHub Issues or Pull Requests.
2. Use `Security -> Advisories -> Report a vulnerability` on `withvernier/vernier` when available, or contact the repository maintainers through a private channel.
3. Include the affected component (`vrn`, `vrn hook`, `vrn-desk`, `internal/security`, `internal/eval`, etc.), exact commit SHA (`git rev-parse HEAD`), reproduction steps, and impact assessment.
4. Fixes are developed on an isolated branch with a regression test (verified under `go test -race`) before public disclosure.

## Privilege Separation (`ADR-0006`)

Full rationale is documented in [`docs/adr/ADR-0006-hooks-and-cli-split.md`](docs/adr/ADR-0006-hooks-and-cli-split.md):

- **Operator plane (`vrn`):** top-level human commands (`vrn setup`, `vrn init`, `vrn doctor`, `vrn status`, `vrn open`, `vrn desk`, `vrn backup`, `vrn worktree prune`, `vrn close`) require explicit developer intent and are off-limits to agents.
- **Agent plane (`vrn agent`):** unprivileged, non-interactive JSON interface (and compatible `vrn-agent` binary). Sends `X-VRN-Actor: agent` to `vrn-desk`.
- **Codex / AGY rules (`.codex/rules/vrn.rules`):** installed by `vrn setup` to restrict automatic execution of operator `vrn` commands and protect harness configuration.
- **Server-side allowlist (`internal/desk/api.go`):** for the `agent` principal, `POST /api/action` operates **fail-closed** and permits only an explicit allowlist of agent actions (`receive`, `ask`, `critical`, `plan`, `start`, `stop`, `submit`, `taint_run`, `consult`, `handoff_*`, `record_input_check`, `sync_input_checks`). All human decisions (`approve`, `return`, `decide`, `decide_critical`, `answer`, `take`, `link`, `dismiss`, `endorse_run`, `verify`, `request_sync`, `close_task`, `create`, `note`) and merges (`POST /api/git/merge`) return **`403 Forbidden`**.

## External Ingress and Claims Trust Boundary (`ADR-0013`)

Full model is documented in [`docs/adr/ADR-0013-external-ingress-provenance-and-claims.md`](docs/adr/ADR-0013-external-ingress-provenance-and-claims.md):

- **Fail-closed authentication (`ResolvePrincipal`, `internal/desk/auth/principal.go`):** the server derives the caller role (`operator`, `agent`, `connector`, `unknown`) strictly from verifiable transport credentials. A client-supplied `X-VRN-Actor` header **never** grants `operator` or `connector` privileges:
  - **`operator`:** in `--mode=local`, browser `HttpOnly; SameSite=Strict` cookie (HMAC-SHA256 bound to `host`, paired with `Sec-Fetch-Site: same-origin` and `X-VRN-Desk: 1`) or `Authorization: Bearer <token>` matching the `0600` file `$DATA_DIR/operator.token`; in `--mode=remote`, OAuth2/OIDC DB-backed `vrn_user_session` cookie or scoped Bearer token (`vrn_pat_`) subject to project RBAC (`ADR-0050`);
  - **`connector`:** `Authorization: Bearer <token>` matching the `0600` file `$DATA_DIR/connector.token` (or a scoped `vrn_con_` token) -- authorized **only** for `POST /api/ingest`;
  - **`agent`:** in `--mode=local`, local `vrn agent` / hooks (`X-VRN-Actor: agent` + `X-VRN-Desk: 1`) and loopback `/mcp`; in `--mode=remote`, strictly a verified Bearer token (`vrn_agt_` or configured agent token) -- restricted to the agent route allowlist and public projection;
  - **`unknown`:** any unauthenticated request (including `X-VRN-Actor: operator` without a valid token/cookie, an invalid Bearer token, or unauthenticated `X-VRN-Actor: agent` / `/mcp` in `--mode=remote`) receives **`401`/`403`**.
- **Quarantine on `POST /api/ingest` (`internal/desk/orchestration/intake/ingest.go`):** inbound messages from `eml`, `jira`, and `messenger` channels pass through fail-closed `security.AuditText`, unconditional stripping of invisible characters (`StripIngressUnicode`: BiDi, Unicode Tags, Zero-Width), and secret redaction (`security.Redact`) **before** storing the sanitized copy (`sanitized_blob_sha256`) in `desk_blobs` and `letter`. External messages always receive `integrity = 'untrusted'`, remain `pending`, and are **never auto-linked** to tasks (only a hint `suggested_task_id` is recorded in the immutable `message_provenance` table).
- **Server-side projection and `body_redacted` (`internal/desk/projection/state_projection.go`):** when serving `/api/state` to `agent`, the server excludes all `private` messages (`private = true` or `provenance.confidentiality = 'private'`), clears raw bodies (`body = ""`) on public `untrusted` messages, and sets `body_redacted: true`. Likewise, `GET /api/blobs/{sha256}` enforces ACLs, and SSE `/api/events` separates `events:operator` from `events:agent`.
- **Principal-scoped `claim_state` (`internal/desk/knowledge/claims.go`):** `claim` and `claim_evidence` records are immutable (`reject_edit()` triggers). `claim_state` (`verified`, `stale_input`, `contradicted`, `unverified`) is computed server-side **after** filtering evidence visible to the requesting principal -- a private operator refutation never leaks into an agent's `claim_state` projection, even indirectly.
- **MCP quarantine (`sdd_propose_note`):** the server ignores client-asserted trust fields (`endorsed: true`, `provenance: trusted_local`), always records `channel = 'mcp'` and `integrity = 'untrusted'` in `message_provenance`, scans content for secrets, and creates a `pending` letter (`auto_approved: false`) with zero direct writes to Git or Jira.

## Graph Firewall for External and AI Signals (`ADR-0014`)

See [`docs/adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md`](docs/adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md):

- Every node and edge in the bidirectional `RealityGraph` (`web/src/lib/reality-graph.ts`) inherits 2D IFC labels: `integrity: "trusted" | "untrusted"` and `confidentiality: "public" | "private"`.
- **Zero 2-hop leak:** transitive 2-hop bridges **never** traverse nodes with `integrity = "untrusted"` or `inferred` edges (`mentions`, `suggested_for`). An external email or AI bot cannot join two C4 components or alter task constraints simply by mentioning identifiers in text.
- **Single elevation path into architecture:** an external `signal`/`claim` transitions to `verified`/`conflict` only via explicit operator actions **Verify / Dispute** (`claim_evidence` with `input_digest`), and enters `declared` only via a **Use** draft (`POST /api/claims/{id}/draft`) followed by standard L2/L4 acceptance.

## 5-Event Lifecycle Hooks (`vrn hook`)

The `internal/hook` package implements a unified 5-event protocol for `agy` and `codex`:

| Event | Security Functions |
| :--- | :--- |
| `session_start` | Injects non-private Desk queue signals (without advancing the `ack` cursor) and detects co-edit drift. |
| `before_turn` | Delivers fresh decision signals and checks for concurrent manual edits by the human developer in the working tree. |
| `pre_tool` | Fail-closed validation of shell commands, write paths, embedded secrets, harness perimeter, co-edit conflicts, and active run write scope. |
| `post_tool` | Updates SHA-256 file fingerprints in `CoEditTracker` and records events in `TrajectoryTracker` (detecting `edit-thrashing` and `denied-loop`). |
| `stop` | Authoritative stop gate (`.vrn/checks.json` + OpenSpec/C4 checks) reporting outcomes to `POST /api/check-outcome`. |

### Shell Tokenizer, Read-Only Git, and Harness Perimeter

- **Shell tokenization and wrapper unwrapping (`internal/hook/shell_*.go`):** parses pipelines, redirections, and substitutions, iteratively unwrapping `env`, `sudo`, `command`, `builtin`, `nohup`, `nice`, `time`, `timeout`, `stdbuf`, `xargs`, and nested `sh`/`bash`/`zsh`/`dash -c`. Excessive depth, unrecognized constructs, dynamic command names (`$`, `` ` ``), and `eval`/`exec`/`source`/`.` are rejected **fail-closed**.
- **Read-only Git policy (`internal/hook/policy_git.go`):** in `spec` and `review` phases, only an explicit allowlist of read-only `git` subcommands (`status`, `log`, `diff`, `show`, `worktree list`, etc.) is permitted. Dangerous `git -c` options (`core.fsmonitor`, `core.pager`, `core.sshcommand`, `core.editor`, `core.hookspath`, `diff.external`, `credential.helper`, `protocol.ext.allow`) and dangerous environment variables (`LD_PRELOAD`, `DYLD_INSERT_LIBRARIES`, `BASH_ENV`, `GIT_SSH_COMMAND`, `NODE_OPTIONS`, `PYTHONPATH`, etc.) are blocked.
- **Harness perimeter protection (`CheckHarnessPerimeterPath`):** in all phases, agents are blocked from modifying `.agents/hooks.json`, `.codex/hooks.json`, `.codex/rules/vrn.rules`, `.codex/skills/vernier`, and `.gemini/config/skills/vernier`, as well as running operator commands `vrn setup|init|hook|backup|desk` and `vrn worktree prune`.
- **Co-edit guard (`internal/hook/coedit.go`):** stores SHA-256 fingerprints of agent-written files outside the Git tree (`$XDG_STATE_HOME/vrn-agent/coedit` or `~/.local/state/vrn-agent/coedit`) and blocks overwrites if the human edited a file on disk between turns.

## 2D IFC, Zone Isolation, and Secret Scanning (`ADR-0011`)

Full model is described in [`docs/adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md`](docs/adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md):

- **Context zones (`/api/zones`):** entries are partitioned into `confirmed`, `private`, and `derived`.
  - Strict fail-closed isolation applies to `agent`:
    - `GET /api/zones?zone=private` returns **`403 Forbidden`** (and private entries are omitted from unfiltered `GET /api/zones`);
    - `POST /api/zones` with `zone: "confirmed"` returns **`403 Forbidden`** (only the operator can confirm entries);
    - Team Hub snapshot export `GET /api/sync/snapshot` returns **`403 Forbidden`** for agents (for the operator, it exports strictly the `confirmed` zone).
- **Taint tracking (`internal/security/taint.go`, `internal/desk/transaction/taint.go`):** reading content labeled `untrusted_external` (or an unknown trust level -- fail-closed) marks the active `work_run` as tainted (`taint_run`). Side-effecting actions (`check-write`, `submit`, publish, etc.) remain blocked until explicit operator `endorse_run`.
- **Secret scanning and content audit (`internal/security`):**
  - A `gitleaks/v8`-based detector scans hook commands and payloads, inbound data, MCP/search queries, and repository files (`vrn agent audit`).
  - Raw secret values are never emitted in reports or logs -- they are replaced with deterministic `[REDACTED:<rule_id>]` markers.
  - `AuditText` additionally detects invisible Unicode BiDi characters (Trojan Source, `unicode-bidi`), the Unicode Tags block (`U+E0000..U+E007F`, `unicode-tag`), zero-width characters (`unicode-zero-width`), and prompt-injection directives (including hidden HTML comments).

## Independent Verification (`ADR-0008`)

Details are in [`docs/adr/ADR-0008-isolated-eval-pbt-and-retrace.md`](docs/adr/ADR-0008-isolated-eval-pbt-and-retrace.md):

- **Isolated read-only Evaluator (`internal/eval`, `vrn agent evaluate`):**
  - Resolves the supplied Git ref to exact `commit_sha` and `tree_sha`.
  - Creates a temporary detached worktree (`git worktree add --detach`) with a sanitized Git environment (`core.hooksPath=/dev/null`, `GIT_CONFIG_GLOBAL=/dev/null`, stripped inherited `GIT_DIR`/`GIT_WORK_TREE`).
  - After running check commands, verifies immutability (`git status --porcelain --untracked-files=all` is empty and `HEAD^{tree} == tree_sha`). Any write marks the report `dirty_after_eval: true` and `passed: false`.
  - Computes a cryptographic `evidence_sha256` digest over the canonical JSON report (`commit_sha`, `tree_sha`, `passed`, `dirty_after_eval`, `checks`).
- **AST test guard (`internal/gitcheck/testguard*.go`, `vrn agent test-guard`):**
  - Parses ASTs of modified test files across **Go** (`go/ast`), **TypeScript/TSX/JavaScript**, and **Python** (`gotreesitter`).
  - Detects and blocks deleted tests (`test_deleted`), newly skipped tests (`test_skipped`: `t.Skip*`, `.skip`, `pytest.mark.skip`, etc.), and major assertion drops (`assertions_reduced`: reduced to 0 or by more than half), returning structured `remediation` guidance.

See also the deep engineering reference in [`docs/dev/security-and-hooks.md`](docs/dev/security-and-hooks.md).
