## ADDED Requirements

### Requirement: Детерминированный экспорт OpenSpec, ADR и C4 в портал VitePress
Генератор документации SHALL экспортировать актуальные файлы `openspec/architecture.yaml`, `openspec/specs/*/spec.md` и `docs/adr/*.md` в формат Markdown и структуру навигации VitePress без искажения inline-кода и с автоматической C4-диаграммой Mermaid.

#### Scenario: Экспорт репозитория в VitePress содержит все C4-компоненты, спецификации и ADR
- **WHEN** выполняется `go run -tags pagesgen ./scripts/gen_pages.go -format vitepress -out <dir>`
- **THEN** генерируются главная страница, разделы `architecture/`, `specs/`, `adr/`, `guide/` и `generated-sidebar.json`, включающие все 11 компонентов C4, 6 спецификаций OpenSpec, 12 ADR и блок Mermaid-диаграммы, без битых ссылок на отсутствующие релизные бинарники.
- **Test**: `scripts/gen_pages_test.go#TestGenerateVitePressDocsFromOpenSpecAndADRs`
