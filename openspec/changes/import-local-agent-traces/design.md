# Local agent trace import design

## Operator entry point

`vrn trace import --source codex|agy|claude|cursor|opencode|auto` runs on explicit request from a Git checkout. It is an operator root command with help and completion. Agent aliases cannot invoke it. Bind the checkout to the authenticated local Desk using the existing resolver before touching harness logs. `auto` runs the fixture-backed adapters in a fixed order. The CLI reports imported, duplicate and skipped results with bounded English diagnostics and safe retry guidance after partial failures. Report aggregate counts and reason codes without session identifiers, paths, or input excerpts.

## Metadata-first repository admission

Resolve the invocation checkout and candidate worktree metadata with the existing `projectid` rules. Require verified local Git membership and the same canonical Git common directory. A linked worktree shares that directory. A nested Git repository, sibling repository or clone has its own directory even if the origin URL or path prefix matches. Resolve path aliases and reject candidates escaping the adapter's allowed source roots. Reject missing, malformed, conflicting or oversized ownership metadata and ambiguous local paths. Failed admission must leave the session payload opener or tool row query untouched.

Use a bounded metadata pass followed by a session-scoped payload pass. For JSONL, inspect the ownership fields without decoding tool bodies and stop at the admission boundary when ownership cannot be proven. For SQLite, select only index and ownership metadata first, then query allowlisted tool rows by admitted session IDs. Bind admission to the same file or consistent database snapshot used for payload reads. Discovery, metadata, event and batch reads have finite bounds. SQLite sources and sidecars are read-only and remain byte-identical. Skip active or incompatible layouts when a consistent snapshot requires source writes.

## Fixture-backed source layouts

| Source | Supported local layout | Ownership proof before payload reads |
| --- | --- | --- |
| `codex` | Rollout JSONL under `~/.codex/sessions` and supported projections of `thread_history_1.sqlite` | Valid rollout session metadata or an independently verified thread-to-project association for the SQLite thread. A thread ID alone is insufficient. Use one identity across representations, prefer a supported admitted rollout when they overlap, and use the admitted SQLite projection when no such rollout is available. |
| `agy` | Tool-event JSONL under `~/.gemini/antigravity-cli` | An unambiguous workspace-to-conversation mapping established separately from the transcript. User history does not prove ownership or produce tool events. |
| `claude` | Claude Code JSONL under `~/.claude/projects` | A verified local session `cwd` before event-body decoding. The encoded directory name only guides discovery. Keep linked tool calls and results. |
| `cursor` | Supported `state.vscdb` workspace index and global data layouts | Session IDs indexed by verified local workspace file metadata. Remote URIs, ambiguous roots and global entries without project membership are skipped. |
| `opencode` | Supported `opencode.db` session, project and tool-part records | Verified session and project paths agree on canonical ownership before querying tool parts by session ID. |

Each adapter is limited to the schemas and event shapes covered by synthetic fixtures. Unrecognized layouts and unverified sessions are skipped with safe diagnostics. Malformed, partial and duplicate event inputs have deterministic handling and cannot invent outcomes.

## Projection and Desk validation

Normalize allowlisted tool events through the shared `internal/coordinator` projection. Keep locally generated identifiers and structured outcomes that the source directly supports. Use conservative coverage. A test failure or successful test requires a linked result, an explicit revert requires recorded revert evidence, and a transcript alone supplies neither historical final-diff evidence nor full file-access coverage. Do not populate `abandoned_edit`, `blind_edit` or final-diff facts from today's checkout. Drop free text, prompts, tool arguments and output after extracting the allowed facts, plus credentials, tokens, PII and raw paths. The canonical compact encoding must be deterministic and at most 8192 bytes, including when inputs contain multibyte text. Never send or store a raw transcript or use a raw-payload fallback.

`POST /api/trace/import` admits verified local operators only. Desk checks the supplied repository identity against the selected local checkout, takes project scope from Desk, and independently checks the same strict projection and size limits. Deny anonymous, agent and connector callers, remote mode and a mismatched repository before any write. Reject malformed, oversized or noncanonical submissions using bounded redacted errors. Desk derives external, untrusted provenance on the server.

## Storage, retry and reporting

Use sqlc and atomic idempotent writes to the external-episode kind in PostgreSQL 17 `coordinator_journal`. Store the selected project, harness source, external provenance, observed session time, scrubbed trace and deduplication key. Deduplicate on project, source and hashed session ID. If an admitted session has no stable ID, use a tagged digest of the canonical scrubbed trace for the fallback key. Retries and concurrent imports count the same episode once. Return imported and duplicate counts so an operator can retry a partial run without double-counting. Exclude these rows from general journal reads, pinning, prompt context and grounding.

Query by Desk project and observed time in SQL using the selected Today Shift window, irrespective of when a row was imported. Extend `GET /api/metrics/optimization` with an optional per-source friction breakdown containing episode counts, observed test failures and other allowlisted friction outcomes. Include no text, session IDs or actor fields. Today Shift shows the breakdown for external-only and mixed windows. Native coverage, runner and dispatch totals, A0, Hedwig, friction corroboration and human scoring exclude imported episodes.
