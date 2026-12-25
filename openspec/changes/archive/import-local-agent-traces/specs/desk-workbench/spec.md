## ADDED Requirements

### Requirement: Explicit local operator trace import

Vernier SHALL expose `vrn trace import --source codex|agy|claude|cursor|opencode|auto` through operator help and completion. The command SHALL verify the authenticated local Desk binding to the current Git repository before reading harness logs. `auto` SHALL run supported adapters in a stable order within bounded work limits. The typed Desk `POST /api/trace/import` operation SHALL authorize only verified operators in local mode, verify the client repository identity against the selected Desk checkout, and derive project scope and external provenance on the server.

#### Scenario: Operator imports supported sources into the selected local project

- **GIVEN** a verified local operator in the Git repository selected by Desk
- **WHEN** the operator invokes `vrn trace import --source auto` with supported fixtures
- **THEN** the CLI sends bounded, sanitized episodes to local Desk in deterministic order
- **AND** it reports imported, duplicate and skipped results with redacted English diagnostics

#### Scenario: Unauthorized caller or repository mismatch

- **WHEN** an agent alias invokes the command, an agent, connector or anonymous caller calls the API, or the API is used in remote mode
- **THEN** access is denied and no rows are written
- **AND** a CLI binding mismatch stops discovery before log reads, while an API repository mismatch stops persistence

### Requirement: Repository admission before session payload access

The importer SHALL prove session ownership from bounded source metadata and canonical `projectid` verification before opening session payloads, decoding tool bodies or querying tool rows. It SHALL accept linked worktrees that share the current Git common directory and reject unrelated repositories, aliases escaping allowed source roots, and missing, malformed, conflicting or oversized ownership metadata. A path prefix, origin URL or directory encoding alone SHALL be insufficient proof. SQLite reads SHALL preserve source files and sidecars and skip layouts that cannot be read safely without source writes.

#### Scenario: Only the current Git repository reaches the payload reader

- **GIVEN** fixtures for the selected checkout, its linked worktree, a nested repository, a sibling, a same-origin clone and a source symlink escape
- **WHEN** their bounded ownership metadata is evaluated
- **THEN** the selected checkout and linked worktree reach the payload reader
- **AND** the nested, sibling, clone and escaping fixtures produce only redacted skip diagnostics without session payload access

#### Scenario: Ownership or SQLite snapshot cannot be verified

- **WHEN** ownership metadata is missing, malformed, conflicting or oversized, or an active or incompatible SQLite source lacks a safe read-only snapshot
- **THEN** the affected session is skipped without reading its payload
- **AND** the source database and sidecars remain byte-identical and no source file is created

### Requirement: Fixture-backed harness formats

Adapters SHALL support only the layouts and structured tool outcomes demonstrated by synthetic fixtures. Codex SHALL support rollout JSONL and supported `thread_history_1.sqlite` projections. `agy` and Claude Code SHALL support verified JSONL tools. Cursor SHALL support fixture-backed `state.vscdb` workspace and global layouts. OpenCode SHALL support fixture-backed `opencode.db` layouts. Unknown layouts SHALL be skipped.

#### Scenario: Codex representations overlap or lack ownership

- **GIVEN** verified rollout metadata and a verified SQLite thread for the same Codex session
- **WHEN** both representations are discovered
- **THEN** the session is retained once with deterministic precedence
- **AND** a foreign rollout header stops reading before the first event and a SQLite-only thread without verifiable repository metadata is skipped before tool items are queried

#### Scenario: JSONL discovery hints are insufficient

- **WHEN** an `agy` conversation lacks an unambiguous workspace mapping, or a Claude project directory matches only by its encoding without verified local `cwd` metadata
- **THEN** the importer skips the session before decoding its tool events
- **AND** user history does not create episodes and admitted Claude sessions retain only linked tool calls and results

#### Scenario: SQL payload queries are scoped to admitted sessions

- **GIVEN** workspace and global Cursor index entries and OpenCode session and project metadata
- **WHEN** the importer resolves local repository membership
- **THEN** it queries tool rows or parts only for verified session IDs
- **AND** Cursor remote or ambiguous workspace roots, orphaned global entries and OpenCode ownership conflicts produce no payload query

### Requirement: Canonical scrubbed external episodes

The CLI and Desk SHALL use the same strict `EpisodeTrace` projection from ADR-0049. It SHALL encode bounded, deterministic traces of at most 8192 bytes using conservative coverage, locally generated identifiers and allowlisted source-proven outcomes. Free text, credentials, tokens, PII and raw paths SHALL be absent from canonical bytes, diagnostics and persisted rows. Desk SHALL reject malformed, oversized or noncanonical submissions using bounded redacted errors before persistence.

#### Scenario: Unsupported content cannot become a trace fact

- **GIVEN** equivalent tool-event inputs containing repeated, malformed or unsupported records and seeded secrets, tokens and PII
- **WHEN** valid evidence is projected to compact episodes
- **THEN** equivalent evidence produces byte-identical encoding within the byte cap even for multibyte inputs
- **AND** unsupported events cannot create test, revert, abandoned-edit, blind-edit or final-diff facts
- **AND** excluded content is absent from the encoding and diagnostics

### Requirement: Idempotent storage and report-only external provenance

Desk SHALL store episodes in PostgreSQL 17 `coordinator_journal` with a distinct external kind, trusted project scope, harness source, untrusted external provenance and observed time. It SHALL deduplicate atomically by project, source and hashed session ID, with a canonical scrubbed trace digest fallback when no stable session identifier is available. Imported rows SHALL be excluded from general journal reads, pinning, grounding and prompt context.

#### Scenario: Partial retry and concurrent import do not double count

- **WHEN** a verified operator retries a partial import or submits the same episode concurrently
- **THEN** at most one row is stored per project, source and hashed session ID or canonical digest fallback
- **AND** the API identifies imported and duplicate counts without exposing identifiers or raw input

### Requirement: Selected-project reporting of external friction

The existing optimization metrics friction summary SHALL report per-source external episode counts, observed test failures and other allowlisted friction outcomes filtered in SQL by selected Desk project and observed time for the Today Shift window. Reporting SHALL expose only aggregates and exclude session IDs, text and actor fields. External episodes SHALL be excluded from native runner and dispatch totals, A0, Hedwig, friction corroboration and human scoring.

#### Scenario: Today Shift shows external-only and mixed windows

- **GIVEN** deduplicated native and external observations across projects and time windows
- **WHEN** the operator changes the Today Shift window
- **THEN** the panel shows each source's external counts for the selected project and window, including windows with external activity alone
- **AND** native coverage and dispatch totals retain their own values
- **AND** empty, demo and older responses without an external breakdown retain their existing behavior
