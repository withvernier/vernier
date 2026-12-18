# mail Delta Specification (control-level-and-a-gates)

## ADDED Requirements

### Requirement: Structured Worker Recommendations on vrn agent ask

Components `agent`, `desk`, and `model` SHALL support optional `-recommend` and `-recommend-reason` flags on `vrn agent ask`, validating that `-recommend` matches one of the declared `-option` values before persisting the recommendation on the question item.

#### Scenario: Valid worker ask recommendation is stored and surfaced
- **WHEN** a worker runs `vrn agent ask` with `-option "Option A"`, `-option "Option B"`, `-recommend "Option A"`, and `-recommend-reason "Matches existing schema"`
- **THEN** the CLI and Desk accept the command, persist `recommended_option` and `recommended_reason`, and expose both fields to Chief Coordinator and the Sliding Desk UI

#### Scenario: Mismatched -recommend option is rejected before mutation
- **WHEN** a worker runs `vrn agent ask` with `-recommend "Option C"` that is not present in the declared `-option` list
- **THEN** the command fails with a validation error and creates no question letter in Desk

### Requirement: Full Visibility and 1-Click Reversibility Across Control Bar, Chat, Stream, and EntitySheet

Components `ui-desk`, `ui-hq`, `ui-api`, `ui-kit`, and `macos-shell` SHALL render the Operator-only top-bar Control Level switcher (`A0 | A1 | A2 | A4` with `A3` locked), inline `gate_decision` cards in Chief Coordinator chat, and Coordinator attribution badges with 1-click Override, Veto, and Undo controls on Task Stream and EntitySheet items.

#### Scenario: Delegated decision renders attribution badge and 1-click Override control
- **WHEN** Chief Coordinator executes an `A1` or `A2` `gate_decision` card (`status == "auto_executed"`)
- **THEN** Chief chat displays the inline `gate_decision` card with rationale and `followed_recommendation` status, and the corresponding Task Stream and EntitySheet entries display the `coordinator:chief` attribution badge with a 1-click Override action

#### Scenario: Top-bar Control Level switcher omits A3 and updates server setting
- **WHEN** the Operator views the Sliding Desk top bar and selects `A1` in the `A0 | A1 | A2 | A4` switcher
- **THEN** the switcher exposes only `A0`, `A1`, `A2`, and `A4` (showing `A3` as locked Operator-only in detail text) and sends `PUT /api/coordinator/autonomy` with `control_level = "a1"`
