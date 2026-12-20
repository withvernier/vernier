---
task: VRN-232
adrs: [ADR-0005, ADR-0006]
---
# Перевести GitHub Pages портал документации на VitePress

## Why
Самописный HTML-генератор в `scripts/gen_pages.go` производит визуальные и парсерные дефекты на GitHub Pages: сырой `**` вокруг inline-кода в ADR, макет «коробка в коробке» без сайдбара, правого оглавления (TOC) и локального поиска `⌘K`, сломанную мобильную шапку на `390px`, обрезанные по ширине команды `curl`/`irm` и битые ссылки на Windows `.exe`, которых нет в релизе `v0.1.0`.

## What Changes
- Добавить `docs-site/` на базе **VitePress** с локальным полнотекстовым поиском (`⌘K`), левым сайдбаром, правым оглавлением (`On this page`), Shiki-подсветкой кода с копированием, чистой светлой/тёмной темой, мобильным drawer и поддержкой **Mermaid** для C4-диаграммы.
- Расширить `scripts/gen_pages.go` флагом `-format vitepress` для детерминированной генерации `.md`-страниц и `generated-sidebar.json` напрямую из `openspec/architecture.yaml`, `openspec/specs/*/spec.md`, `docs/adr/*.md`, `docs/*.md`, `README.md` и `CHANGELOG.md` (с честной матрицей бинарников `darwin`/`linux` и без поломанного рендера Markdown).
- Добавить автотесты режима `-format vitepress` в `scripts/gen_pages_test.go`, сохранив существующие тесты без ослабления.
- Обновить `.github/workflows/pages.yml`, `.github/workflows/ci.yml`, `Makefile` и `.gitignore`.

## Impact
Затронутые артефакты: `docs-site/`, `scripts/gen_pages.go`, `scripts/gen_pages_test.go`, `.github/workflows/pages.yml`, `.github/workflows/ci.yml`, `Makefile`, `.gitignore`. Код сервера `vrn-desk`, схема БД и веб-приложение Почты не изменяются.
