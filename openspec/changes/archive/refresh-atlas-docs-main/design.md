# Источники, синхронизация и проверка

1. Сверить фактические возможности `main` (`4098806`) по исходникам `cmd/ctx-agent`, `internal/desk`, `internal/gitcheck`, `internal/hook`, `internal/openspec`, `internal/viking`, `web/src` и `git log`.
2. Обновить `docs/diagrams/atlas.html` (сохранив все 15 встроенных SVG `#chart0`..`#chart14` и ссылки `#s0`..`#s14`) и исходные Markdown-файлы `docs/diagrams/README.md`, `00-current.md`, `01-tasks.md`, `02-mail-knowledge.md`, `03-execution.md`.
3. Обновить `docs/c4.html`, `docs/c4.md`, `docs/architecture/c4.md` и смежные руководства (`README.md`, `docs/agent.md`, `docs/data-model.md`, `docs/scenarios.md`, `docs/comparison.md`, `docs/simplification.md`), убрав устаревшую привязку к `fa97a3b` и неактуальные пометки «в планах» для уже реализованных функций.
4. Обновить `docs/print/atlas.py`, `docs/print/data_model.py`, `docs/print/work_context.py`, пересобрать `output/pdf/ctx-atlas.pdf`, `output/pdf/ctx-data-model.pdf`, `output/pdf/ctx-work-context.pdf` и `output/pdf/ctx-work-context.png` через `uv run --with reportlab --with pillow python3 ...`.
5. Проверить навигацию, 15 схем, все внутренние ссылки и границы текста на каждой странице PDF командой `python3 docs/print/check_guides.py`, а также `ctx-agent spec validate`.
