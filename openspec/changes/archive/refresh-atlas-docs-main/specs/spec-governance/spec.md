## ADDED Requirements

### Requirement: Актуальная редакция атласа и руководств на текущем main

Атлас `docs/diagrams/atlas.html`, интерактивная карта `docs/c4.html`, Markdown-руководства и печатные PDF SHALL отражать текущую ревизию `main`, сохранять все 15 схем (`#s0`..`#s14`, `#chart0`..`#chart14`) и достоверно разделять реализованные в `main` механизмы и оставшиеся проектные планы.

#### Scenario: Статусы схем соответствуют коду main

- **WHEN** разработчик открывает схемы 05–15 в `docs/diagrams/atlas.html` и таблицу в `docs/diagrams/README.md`
- **THEN** реализованные в `main` механизмы (версионные перепроверки входов, планировщик совместимых частей, `handoff`/`consult`, доказательства сценариев и смешанные решения, бесконтактный 3-way `merge-tree`/`merge-sync`, SSE `/api/events`, хуки и AST-guard, MCP `/mcp`, Huma v2 + Chi + `goose/v3`) описаны как работающие, а не как будущие планы

#### Scenario: Навигация HTML и печатные PDF проходят автоматическую проверку

- **WHEN** запускается `python3 docs/print/check_guides.py`
- **THEN** подтверждаются все 15 встроенных SVG-схем, валидность всех локальных ссылок и якорей в `docs/diagrams/atlas.html` и `docs/c4.html`, а также вёрстка и число страниц в `ctx-atlas.pdf`, `ctx-data-model.pdf` и `ctx-work-context.pdf`
