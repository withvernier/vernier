---
task: VRN-225
adrs: [ADR-0005, ADR-0006]
---
# Настроить GitHub CI, кросс-платформенные Releases и генератор сайта GitHub Pages

## Why

Репозиторию `sdd-harness-next` нужен воспроизводимый контур публикации на GitHub: автоматический CI (Go + Web + OpenSpec), кросс-платформенные релизы с контрольными суммами и скриптами установки, а также статический сайт документации на GitHub Pages.

## What Changes

- Добавить `.github/workflows/ci.yml`, `.github/workflows/release.yml` и `.github/workflows/pages.yml`.
- Добавить `Makefile` (`build`, `test`, `release`, `pages`) и установочные скрипты `scripts/install.sh` / `scripts/install.ps1` с проверкой SHA-256 по `checksums.txt`.
- Реализовать генератор статического сайта документации `scripts/gen_pages.go` + unit-тесты `scripts/gen_pages_test.go` (главная, Quick Start, C4-архитектура, 12 ADR, 6 спецификаций OpenSpec, CLI-справка и раздел загрузок).

## Impact

Затронутые артефакты: `.github/workflows/`, `Makefile`, `scripts/`. Код сервера `vrn-desk`, схема БД и веб-приложение Почты не изменяются.
