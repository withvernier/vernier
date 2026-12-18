package dbgen

// CoordinatorSetting preserves backwards compatibility for existing callers of
// CoordinatorGetSettings after migration 019 extended coordinator_settings with
// Chief Coordinator columns.
type CoordinatorSetting = CoordinatorGetSettingsRow
