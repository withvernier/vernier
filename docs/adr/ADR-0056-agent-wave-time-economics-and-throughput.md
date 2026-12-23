---
status: proposed
affects_c4: [coord, coordinator, desk-orchestration, desk-transaction, model, ui-api, ui-hq]
capabilities: [coordinator-waves, work-review, desk-workbench]
---

# ADR-0056: Time Economics and Throughput of Agent Waves

## Context

Large waves can consume more runner time and still deliver sooner. They can also finish agent execution quickly and spend most of their elapsed time waiting for dependencies, verification capacity, or a merge gate. A single elapsed duration obscures both effects. The coordinator needs measurements that explain where capacity went, which results were accepted, and where the pipeline constrained delivery.

[ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md) defines wave isolation and DAG scheduling. [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md) limits observability to agents, system states, and artifacts. [ADR-0033](ADR-0033-a0-oracle-and-escape-hatch.md) and [ADR-0046](ADR-0046-orthogonal-autonomy-axes.md) govern verification and automation independently of these measurements.

## Decision

### Wave execution, accepted work, and rework

Measure each wave from server-observed lifecycle events scoped to a project, wave, part, and execution attempt. For a selected wave and reporting window, clip the half-open execution intervals to that window. A runner interval opens when the agent starts or resumes and closes when it stops, exits, or enters a recorded wait. Treat explicit verifier operations separately. Deduplicate replayed events by their stable IDs and include each execution interval once, including attempts that fail or are superseded.

| Metric | Definition |
| --- | --- |
| `agent_compute_time` | Sum of active execution durations across all agent attempts. Concurrent runners each contribute their elapsed execution time. The unit is agent-seconds. |
| `active_wall_time` | Duration of the union of the same execution intervals. An instant with several active agents contributes one second of wall time. Gaps without any active runner contribute zero. |
| `accepted_agent_time` | Agent-seconds from attempts that produced a result with an effective acceptance for the measured part and artifact revision. Attribute the interval to the accepted attempt using run and artifact lineage. Count each interval once. |
| `useful_parallelism_gain` | `accepted_agent_time / active_wall_time` for the same scope and window. A value above one means the wave produced more than one accepted agent-second per active wall second. It describes observed work density. |
| `rework_time` | Agent-seconds spent addressing an explicit return, a failed check, or an invalidated result for the same criterion, attributed through retry or supersession lineage. A successful corrective attempt can contribute to both rework and accepted time. |
| `waste_ratio` | Agent-seconds spent on terminal attempts whose results were discarded, failed, or superseded without retained acceptance, divided by `agent_compute_time`. Pending outcomes remain unclassified and are shown separately. |

Use outcome facts as of the report cutoff. Recompute the outcome attribution when an acceptance is returned or superseded. The report identifies the cutoff so an earlier view can be reproduced. Missing timestamps, inconsistent ordering, or ambiguous lineage produce an unknown or partial measurement with coverage reported. A ratio with an unavailable or zero denominator is undefined. Active runner time measures lifecycle occupancy and can include model and tool latency within that interval.

For example, one accepted agent runs during `[0, 60)` and a second accepted agent during `[30, 90)`. The wave used 120 agent-seconds, occupied 90 active wall seconds, and has a useful parallelism gain of 1.33. If the second attempt was discarded, the same execution gives a gain of 0.67 and a waste ratio of 0.50. More concurrent runners can therefore increase occupied capacity without increasing accepted output.

### Verification and pipeline waiting

Measure `verification_time` from machine check start and finish events bound to the exact artifact or `tree_sha` under evaluation. Sum check durations for verifier consumption and use their interval union when reporting elapsed verification time. Include failed and retried checks with the corresponding outcome. Record time before a verifier starts as queue time.

Measure `pipeline_waiting_time` from the pipeline state of the tracked artifact or part. Use committed readiness, gate, and completion transitions with system reason codes.

| Wait category | System state |
| --- | --- |
| Dependency | A required DAG predecessor or input has yet to become ready. |
| Dispatch | The work is eligible to start and waits for a slot, budget, or scheduler release. |
| Verification queue | A specific artifact is ready for its checks and waits for verifier capacity. |
| Decision gate | The artifact awaits a required gate outcome under the effective policy. The elapsed interval describes artifact state only. |
| Integration | A cleared artifact waits for merge checks, serialization, or the integration target. |
| External delivery | An integrated result waits for a separately observable external delivery step. |

Within one lifecycle, count the union of blocked intervals once. Preserve all known concurrent blocker reasons for diagnosis. When an additive breakdown is needed, assign each interval to the first unsatisfied prerequisite in pipeline order and report unattributed intervals as unknown. Across concurrent parts, report part-level waits or their union explicitly. Use the actual dependency chain to identify waits that delay wave completion. Agent activity, verifier activity, and another part's wait can overlap, so adding their durations does not reconstruct end-to-end elapsed time.

### Decision demand and automation

`human_touchpoints` counts distinct workflow gates that required a human decision under the effective policy, deduplicated by gate and artifact revision. Count an actionable gate once across repeated notifications, retries, or duplicate submissions. Record the gate kind and outcome at the workflow level. A reopened gate for a new artifact revision represents a new decision.

`autonomy_leverage` is the share of resolved gates in the comparable, policy-eligible cohort that were completed by authorized automation. Report the numerator and denominator with the risk class, gate kind, and policy cohort. Keep mandatory human gates and unresolved gates visible as counts for interpreting the cohort. Automation requires the existing approvals, risk limits, and A0 evidence. Reporting has no authority to alter those controls.

No Human Surveillance applies at ingestion, storage, calculation, and presentation. Use server-recorded workflow transitions and gate outcomes, with published aggregates keyed by wave, project, or policy cohort. Exclude operator identifiers from measurement dimensions and exclude click streams, inbox activity, focus or presence events, review duration, decision speed, inferred effort, and derivatives or rankings based on those inputs. Decision-gate age belongs to the blocked artifact. It must not be joined to operator identity, used to benchmark people, or used to infer attention, fatigue, or response time.

### Signal to delivery and throughput

Track `signal_to_delivery` from the first recorded intake of the signal linked to the work through the observed delivery event for its result. Follow stable signal, task, artifact revision, and delivery references across retries. Deduplicate repeated ingestion of the same signal and repeated delivery events. Report the delivery endpoint with the measurement. When delivery means release to an external system, use explicit evidence from that system. Local integration can be an endpoint when the declared outcome is an integrated artifact. A result still awaiting delivery contributes to an open cohort, with no completed lead time assigned.

Report throughput as distinct accepted or delivered work units per fixed observation period, with the endpoint stated alongside the value. Count a unit once at that endpoint and show cohort size, open work, and the lead-time distribution for completed items. Compare schedules only across comparable work mix, risk, verification policy, and delivery endpoint. Use serial or smaller waves as an observed baseline when assessing a scheduling change. Observe accepted throughput, waste, and waits together before recommending a different wave size or orchestration policy.

## Alternatives considered

Aggregate runner time alone measures resource consumption and obscures overlapping execution. Wave elapsed time alone includes gaps and cannot show wasted attempts. Measuring operator activity would violate ADR-0048 and provides no evidence about where the artifact pipeline was blocked. The selected measures retain separate evidence for runner consumption, overlap, artifact outcomes, and system wait states.

## Consequences and verification

Existing wave, run, evaluation, and result events provide the first source of evidence. A projection must surface coverage gaps before any new instrumentation is justified. Start with read-only wave reporting and validate the event model before using aggregates in scheduling advice. Wave isolation, evaluation, approvals, and merge policy continue to govern execution.

Future implementation should prove the interval union with overlapping and disjoint attempts, exclude recorded waits from active execution, handle duplicate and incomplete transitions, attribute successful corrective work distinctly from discarded attempts, and preserve the effect of returned acceptance. Fixtures should cover concurrent verification, simultaneous wait reasons, repeated gate notifications, mixed human and automated gate policy, external delivery confirmation, and unknown outcomes. Verify that telemetry ingestion and report output expose no operator behavior or person-level measure.

Validate this proposal with `vrn agent spec validate && vrn agent adr show ADR-0056`.
