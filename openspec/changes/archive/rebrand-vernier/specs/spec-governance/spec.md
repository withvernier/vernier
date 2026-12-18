## ADDED Requirements

### Requirement: Согласованность Go-модуля `vernier`, манифеста C4, OpenSpec, портала VitePress и PDF
Модуль `go.mod` SHALL иметь имя `vernier`, манифест `openspec/architecture.yaml` SHALL описывать систему `id: vernier, name: Vernier` с актуальными путями `cmd/vrn`, `cmd/vrn-desk`, `cmd/vrn-agent`, `cmd/vrn-compare`, `skills/vernier`, а генератор портала `docs-site` и печатные материалы `docs/print/` SHALL собираться без битых ссылок со ссылками на `withvernier/vernier`.

#### Scenario: Архитектурная и спецификационная проверка зелёная после переименования
- **WHEN** выполняются `vrn agent spec validate` и `vrn agent arch check -reflexion -strict`
- **THEN** все спецификации OpenSpec, ADR (включая `ADR-0018`), трассировки C4 и AST-связи Reflexion проходят проверку без ошибок и расхождений
