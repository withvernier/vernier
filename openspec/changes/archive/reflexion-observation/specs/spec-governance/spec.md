## ADDED Requirements

### Requirement: Наблюдаемость связей Reflexion

Reflexion SHALL различать observed, not_observed и unknown. Сбой чтения, разбора или разрешения локального импорта сохраняется с причиной и примером пути в diagnostics.

#### Scenario: Наблюдаемость связей Reflexion

- **WHEN** один файл компонента содержит подтверждённый импорт, а в другом нарушен синтаксис
- **THEN** наблюдаемая связь сохраняется, а неподтверждённая связь компонента получает unknown с диагностикой parse_error
- Test: `internal/openspec/reflexion_observation_test.go#TestReflexionObservation`
