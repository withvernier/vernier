---
task: VRN-1062
adrs: [ADR-0048, ADR-0049]
---

# Import local agent traces

## Why

Today Shift sees native Vernier runner episodes. An operator who uses other harnesses in the same repository needs a view of their recorded test failures and other observed friction without exposing transcripts or mixing external observations into native reliability metrics.

## What Changes

- Add the explicit local operator command `vrn trace import --source codex|agy|claude|cursor|opencode|auto` and the typed local Desk route `POST /api/trace/import`.
- Admit each session using repository metadata before reading tool payloads. Support only layouts demonstrated by synthetic fixtures, with bounded, read-only adapters.
- Reuse ADR-0049's deterministic, 8 KiB `EpisodeTrace` as the shape of the scrubbed projection. Store external provenance and deduplicate within the selected Desk project and harness source.
- Extend the optimization metrics friction summary and Today Shift with per-source episode and observed friction counts for the selected time window.

## Impact

The `agent` CLI uses the existing `coordinator` component for the shared projection. Desk uses its existing API, PostgreSQL 17 journal, and metrics paths. The generated API and Today Shift consume the same reporting contract. The privacy boundary follows [ADR-0048](../../../docs/adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md), and the trace model extends [ADR-0049](../../../docs/adr/ADR-0049-deterministic-episode-trace-and-guided-exit-interview.md).
