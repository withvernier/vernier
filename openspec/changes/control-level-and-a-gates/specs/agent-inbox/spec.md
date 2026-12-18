# agent-inbox Delta Specification (control-level-and-a-gates)

## ADDED Requirements

### Requirement: Bounded IFC-Filtered pending_decisions and control_level in CoordinatorTurnPacket

Components `coordinator` and `desk` SHALL include bounded `pending_decisions` and `safety.control_level` inside `CoordinatorTurnPacket` within the `<= 16 KiB` packet budget, and MUST structurally exclude all `confidentiality == "private"` records and raw `integrity == "untrusted"` bodies before serialization.

#### Scenario: CoordinatorTurnPacket exposes eligible pending_decisions and current control_level
- **WHEN** Desk builds a `CoordinatorTurnPacket` while open `A1`, `A2`, or `A4` decision items exist on a public trusted task
- **THEN** `CoordinatorTurnPacket.safety.control_level` contains the canonical control level (`a0`, `a1`, `a2`, or `a4`), `pending_decisions` includes bounded descriptors with options and worker recommendations, and serialized packet size does not exceed `16384` bytes

#### Scenario: Private records and raw untrusted bodies are excluded from pending_decisions
- **WHEN** open items include a `confidentiality == "private"` letter or a quarantined `integrity == "untrusted"` external email body
- **THEN** `pending_decisions` omits the private record and omits any raw untrusted body text, preserving 2D IFC isolation

### Requirement: Immediate Desk SSE Notification to Workers on Delegated Decision or Operator Override

Component `desk` SHALL publish an immediate SSE event whenever Chief Coordinator executes a delegated `A1`/`A2` decision or an Operator overrides a delegated decision via `POST /api/coordinator/autonomy/override` so active `watch` and `wait` worker subscriptions wake without polling.

#### Scenario: Watching worker wakes immediately after Coordinator answer or Operator override
- **WHEN** a worker is blocked on `vrn agent wait` or `vrn agent watch` for an `A1` question and Chief Coordinator answers it or the Operator later overrides that answer via `POST /api/coordinator/autonomy/override`
- **THEN** Desk publishes a new revision SSE event immediately and the subscribed worker receives the updated decision state on its open stream
