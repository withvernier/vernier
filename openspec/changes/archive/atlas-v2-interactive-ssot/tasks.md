# Задачи

- [x] Обновить устаревшие Mermaid-диаграммы в `docs/diagrams/README.md`, `02-mail-knowledge.md`, `03-execution.md` и добавить 4 новые схемы в `docs/diagrams/04-architecture-main.md`.
- [x] Создать структурированный манифест `docs/diagrams/atlas-manifest.json` для всех 19 схем (роли, статусы, C4-компоненты, команды «Проверить у себя», привязка к исходным `.md`).
- [x] Реализовать генератор `docs/print/build_atlas.py` (рендер через `mmdc`, светлая/тёмная тема, scrollspy, фильтры, поиск `/`, Lightbox с зумом/панорамированием, сквозная карта в `#top`, сворачиваемый архив внизу, `<details>` подробностей, `data-source-sha`).
- [x] Сгенерировать `docs/diagrams/atlas.html`, обновить `docs/diagrams/README.md` и расширить `docs/print/check_guides.py` (19 схем + проверка свежести `data-source-sha`).
- [x] Прогнать `python3 docs/print/check_guides.py`, `./bin/ctx-agent spec validate` и `go test ./internal/openspec/...`.
