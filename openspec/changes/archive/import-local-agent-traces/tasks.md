# Implementation tasks

- [x] R1. Specify the local operator contract and external evidence boundary in OpenSpec and ADR-0049. Declare the CLI dependency on the shared coordinator component.
- [x] R2. Implement the shared strict `EpisodeTrace` projection, with deterministic canonicalization, conservative evidence, scrubbing and the 8192-byte cap.
- [x] R3. Enforce canonical repository admission before payload access. Verify linked worktrees, foreign repositories, escaping aliases and invalid metadata with fixtures.
- [x] R4. Implement bounded read-only SQLite access and OpenCode ownership checks. Verify that database files and sidecars are preserved.
- [x] R5. Import fixture-backed Codex rollout and SQLite projections with shared identity and deterministic overlap handling.
- [x] R6. Import fixture-backed `agy` and Claude Code JSONL with independently verified ownership and linked tool evidence.
- [x] R7. Import fixture-backed Cursor workspace and global tool rows only for verified local workspace session IDs.
- [x] R8. Add the PostgreSQL 17 journal kind and sqlc queries. Verify fresh and upgrade migrations, query isolation and concurrent deduplication.
- [x] R9. Register the typed local operator route. Verify caller policy, repository binding, sanitized payload validation and redacted retry results.
- [x] R10. Add selected-project, observed-time aggregates to the existing optimization friction summary. Verify native metrics and A0 inputs are preserved.
- [x] R11. Regenerate the Desk OpenAPI and Orval clients and verify that regeneration is repeatable and preserves existing operations.
- [x] R12. Wire operator help, completion, local project binding, stable `auto` dispatch and safe summary and retry behavior.
- [x] R13. Render the source breakdown in Today Shift and verify external-only, mixed, empty, demo and older responses with window changes.
