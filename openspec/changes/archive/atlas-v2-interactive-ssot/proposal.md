---
task: CTX-176
adrs: [ADR-0005]
---
# Концептуальное обновление Атласа CTX Next (docs/diagrams/atlas.html): SSOT-генератор, UX, новые схемы и темы

## Why

Сейчас `docs/diagrams/atlas.html` — это вручную поддерживаемый 431 КБ HTML со встроенными «застывшими» SVG, где первыми идут 4 архивные схемы исходного CTX (`653af718`), отсутствуют светлая/тёмная темы, реальный scrollspy, фильтры по ролям/статусам, полноэкранный зум, а тексты карточек расходятся со старыми диаграммами внутри SVG. При открытии через `file://` ссылки «Подробнее» ведут на сырые `.md`-файлы, а в составе схем нет 4 ключевых подсистем актуального `main` (контур хуков/безопасности, 3-way слияние и `merge-sync`, SSE/API/MCP/устойчивый поиск, цикл контракта OpenSpec).

## What Changes

- Создать SSOT-генератор `docs/print/build_atlas.py`, собирающий `docs/diagrams/atlas.html` из исходных Mermaid-диаграмм и структурированных метаданных (`docs/diagrams/atlas-manifest.json` + `docs/diagrams/*.md`) через локальный `mmdc` с проверкой свежести в `docs/print/check_guides.py`.
- Обновить композицию и UX `docs/diagrams/atlas.html`: вынести рабочий цикл CTX Next на первое место, убрать архив исходного CTX (`01–04`) в сворачиваемый раздел в конце (сохранив все прежние якоря `#s0`..`#s14` и `#chart0`..`#chart14`), добавить кликабельную сквозную карту пути в `#top`, светлую/тёмную тему в палитре Почты, `IntersectionObserver` scrollspy, фильтры по ролям/статусам/компонентам C4, быстрый поиск (`/`), Lightbox с зумом и панорамированием для SVG, блок «Проверить у себя» с копируемыми командами и сворачиваемые подробности `<details>`.
- Обновить устаревшие Mermaid-схемы (`05`, `12`, `13`, `14`, `15`) и добавить 4 новые схемы ядра `main` (`16`–`19`: контур безопасности и хуков, конвейер слияния и `merge-sync`, живые события/API/MCP/поиск, жизненный цикл OpenSpec + C4 + ADR) в `docs/diagrams/04-architecture-main.md` и `docs/diagrams/README.md`.

## Impact

Меняются только документация (`docs/diagrams/`), генератор/проверка (`docs/print/`) и OpenSpec-изменение `openspec/changes/atlas-v2-interactive-ssot/`. Код Go/React приложения, БД, ADR и `openspec/architecture.yaml` не изменяются. Описываемые компоненты C4: `mail-ui`, `agent`, `desk`, `spec-catalog`, `gitcheck`, `jira`, `viking`, `model`.
