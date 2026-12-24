# Replay historical runner episodes

Use `vrn metrics replay` to compare recorded runner profiles and skill revisions for a project. The command reads a local JSON bundle and writes a JSON report to stdout. Replay uses saved outcomes and runs with Desk offline. The observations stay in memory for the lifetime of the command, and the operator retains control of `default_profile` in `runners.yaml`.

```sh
vrn metrics replay episodes.json > replay-report.json
```

## Bundle format

Version 1 accepts one JSON object up to 32 MiB. Set `as_of` to the RFC 3339 cutoff for the snapshot. Include saved worker `EpisodeTrace` objects and their original metadata from one project. Use a stable run ID unique within the project, the recorded runner profile and skill SHA, and the recorded Hedwig workload fields. Use `unknown` for unclassified workload dimensions.

The optional `candidates` array selects the profile and skill pairs to display, including pairs with no observations. If it is empty or omitted, replay displays the recorded pairs. Select at most 64 distinct pairs.

```json
{
  "schema_version": 1,
  "as_of": "2026-01-31T12:00:00Z",
  "candidates": [
    {"runner_profile": "codex", "skill_sha": "recorded-skill-sha"},
    {"runner_profile": "codex", "skill_sha": "candidate-skill-sha"}
  ],
  "records": [
    {
      "id": "work-run:42",
      "recorded_at": "2026-01-28T15:00:00Z",
      "runner_profile": "codex",
      "skill_sha": "recorded-skill-sha",
      "workload": {
        "subsystem": "internal/desk",
        "language": "go",
        "task_kind": "fix",
        "diff_size": "small"
      },
      "first_review": {"at": "2026-01-29T11:00:00Z", "outcome": "return"},
      "retry": false,
      "loop": true,
      "episode": {
        "schema_version": 1,
        "coverage": "full",
        "total_steps": 12,
        "test_runs": 3,
        "test_runs_passed": 1,
        "test_runs_failed": 2,
        "edits_after_last_test": 0
      }
    }
  ]
}
```

Attach `first_review` only to the run linked to the part's first decided review. Use `approve` or `return` and the decision timestamp. Omit it for undecided parts and later attempts. Optional stability metadata includes `recorded_turns`, `retry` (retry or resumed dispatch), `loop` (recorded edit-fail loop or rot abort), `tools` with integer `calls` and `errors`, and `wall_time_ms`. Use the measurements as recorded. Omitted values count as unavailable, while explicit zero or false measurements retain their meaning. Tool calls are limited to 2,147,483,647 per record.

A malformed envelope or unsupported bundle version fails the command. Within a valid envelope, malformed records and observations dated after `as_of` are skipped and counted by reason. Among valid records, matching copies of a run count once. If valid copies of a run disagree, replay drops every valid copy of that ID. A malformed record cannot displace a valid copy.

## Reading the report

- Each candidate lists its sample counts and trace coverage, including truncation and unknown difficulty. The report includes all episodes and a separate subset for observed difficult episodes. The subset includes failed tests, abandoned edits, unresolved test arcs, focus shifts, hook denials, and rot events. A partial or truncated trace without a recorded difficulty signal has unknown difficulty.
- Hedwig supplies first-pass yield, mean recorded turns, retry incidence, loop incidence, tool error rate, and median wall time. It uses a 30-day half-life, measured from the first review for yield and from the worker record for stability. Each metric includes its raw denominator and its recent-equivalent sample size. Replay also counts episodes with failed tests among episodes with captured test outcomes, without decay.
- Comparisons show left minus right in each shared workload and difficulty subset. Workloads with an unknown dimension appear in candidate coverage and are excluded from comparisons. A `null` difference means one or both candidates lack the observations for that metric.
- A comparison has `insufficient_evidence` when a candidate is absent, there is no shared workload, or no shared metric has samples on both sides. A `partial_evidence` comparison has shared samples for yield or stability only. `comparable` means both kinds of evidence are available somewhere in the shared strata. Check the per-stratum counts to judge how much weight to give the differences. The results describe the recorded cohorts and do not establish the effect of switching profiles.
