# Offline loop miner

Use `loopmine` to find recurring tool sequences, failures, and denials worth
reviewing for LoopDetector or Gatekeeper. Run this command from the repository root.

```sh
go run ./scripts/loopmine \
  provider_jsonl=run-a.jsonl provider_jsonl=run-b.log \
  episode_trace=run-c.json episode_trace=run-d.json
```

You can also build a standalone executable with
`go build -o loopmine ./scripts/loopmine`. Run `./loopmine --help` for usage.
The executable reads the named files locally and writes one JSON report to
standard output. It runs without a Desk configuration or connection and opens
the inputs read-only. Errors go to standard error and return a nonzero exit
status.

## Input formats and limits

Supply at least one regular file. The argument prefix declares its format,
independently of the filename extension. Relative paths resolve from the
current directory. Quote the whole argument if the path contains spaces.

| Argument | Accepted data | Limit |
| --- | --- | --- |
| `provider_jsonl=FILE` | One run of Codex or Claude JSONL, agy step updates, or ACP session updates. Coordinator log lines with `[out]` and `[err]` prefixes, ACP Gatekeeper decisions, and ACP transport errors are also accepted. | 1 MiB per physical line, including the newline if present. Oversized lines are counted as malformed and skipped. |
| `episode_trace=FILE` | One `EpisodeTrace` JSON object with `schema_version` set to `1`. Compact and pretty-printed exports work. | 1 MiB per file. Oversized traces, invalid JSON, and unsupported schema versions fail the invocation. |

Each file counts as one run and the miner treats files independently. Supply
one representation per physical run to avoid inflating support with duplicate
files or a log and trace of the same run. The CLI keeps one file descriptor
open per input during mining. Provider logs are read line by line with no
total byte cap. Memory use grows with observations in a replay segment and
the number of distinct patterns.

## Evidence and coverage

Top-level `coverage` counts all files by evidence class. Each candidate's
`coverage` counts the supporting files in the same classes, so its counts
sum to the candidate's `support`.

| Coverage field | Meaning |
| --- | --- |
| `provider_logs` | Replay detected no malformed lines or truncation markers. A log in this class may still omit events. |
| `partial_provider_logs` | Replay encountered malformed or oversized lines or a truncation marker. These gaps break sequences. Evidence from intact segments still contributes. |
| `full_episodes` | The trace declares `full` coverage and is untruncated. Observed turning points can form sequences at consecutive steps. |
| `partial_episodes` | The trace declares `partial_no_reads`. Observed turning points and test arcs can contribute individual evidence. |
| `uncovered_episodes` | The trace declares `none` or lacks a recognized coverage value. Observed turning points and test arcs can still contribute individual evidence. |
| `truncated_episodes` | The trace has `truncated: true`, which takes precedence over declared coverage. Retained turning points and test arcs can contribute individual evidence. |

The `evidence` counters summarize observed tool calls, provider errors,
turning points, test arcs, malformed lines, and ignored lines across the corpus.
Ignored lines include unrecognized or non-evidence events. Trace totals such
as `test_runs` do not supply observations.

A candidate appears when the same normalized signature occurs in at least
two supplied runs. `support` counts those runs once each. `occurrences` counts
individual matches, including overlapping two- to four-step sequences and
recorded repeat counts for standalone turning points. `same_target` indicates
that adjacent steps have the same action and known target. Candidates sort by
descending support, descending occurrences, then signature. The report uses
fixed evidence labels and counts. Use candidates as leads for review, with
coverage in mind when judging how much of a run the evidence represents.
