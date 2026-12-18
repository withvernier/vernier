## ADDED Requirements

### Requirement: Актуальный реестр архитектурных решений ADR-0001..0007

Каталог `docs/adr/` SHALL содержать актуализированные под текущий `main` записи `ADR-0001..0005` и новые решения `ADR-0006` (хуки безопасности, AST-guard и разделение CLI) и `ADR-0007` (бесконтактное 3-way слияние, `updateCheckout` и `merge-sync`), проходящие проверку каталога `spec validate`.

#### Scenario: Валидация расширенного каталога ADR

- **WHEN** запускается `ctx-agent spec validate` и `ctx-agent adr list`
- **THEN** каталог валиден (`valid: true`), содержит 7 ADR (`ADR-0001`..`ADR-0007`), все ссылки `affects_c4` и `capabilities` соответствуют `openspec/architecture.yaml` и `openspec/specs/`
