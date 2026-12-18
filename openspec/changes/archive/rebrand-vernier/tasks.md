# Tasks: Ребрендинг в Vernier (`vrn`)

## R1 — Контракт, ADR-0018 и OpenSpec
- [x] Добавить `docs/adr/ADR-0018-vernier-rebrand.md` и обновить `docs/adr/README.md`.
- [x] Создать пакет `openspec/changes/rebrand-vernier/` (`proposal.md`, `design.md`, `tasks.md`, дельты `specs/*/spec.md`).
- [x] Проверить `vrn agent spec validate`, `vrn agent spec validate rebrand-vernier` и `vrn agent arch check -reflexion -strict`.

## R2 — Go-ядро, CLI, БД-миграция, хуки, OpenSpec/C4 и тесты
- [x] Переименовать `go.mod` → `module vernier` и обновить все Go-импорты.
- [x] Переименовать `cmd/ctx` → `cmd/vrn`, `cmd/ctx-desk` → `cmd/vrn-desk`, `cmd/ctx-agent` → `cmd/vrn-agent`, `cmd/ctx-next` → `cmd/vrn-compare`.
- [x] Заменить `CTX_*` → `VRN_*`, `X-CTX-*` → `X-VRN-*`, `~/.ctx-next` → `~/.vernier`, хуки `"ctx-next"` → `"vernier"`, `skills/ctx-next/` → `skills/vernier/`.
- [x] Перевести префикс задач на `VRN-N`, добавить миграцию `015_rebrand_vrn_task_keys.sql`, прогнать `make sqlc` и проверить `TestNoInlineSQLInDeskGoFiles`.
- [x] Разрешить безопасный bootstrap `git worktree add` в `PreToolUse`.
- [x] Обновить `openspec/architecture.yaml`, `openspec/specs/`, `Makefile`, `Dockerfile`, `docker-compose.yml`, `start.command`, `.github/workflows/`, `scripts/`, `experiments/` и прогнать `make test-go`, `make test-pages`, `vrn agent spec validate`, `vrn agent arch check -reflexion -strict`.

## R3 — Веб-интерфейс Vernier Sliding Desk, OpenAPI/Orval и E2E
- [ ] Обновить бренд, тексты, заголовки `X-VRN-*`, префиксы `VRN-N` и добавить SVG-знак нониуса в `web/`.
- [ ] Исправить отображение кнопки L4-слияния поверх OOB `Git · main` и добавить снятие случайного утверждения (`claim`).
- [ ] Перегенерировать OpenAPI 3.1 / Orval (`web/src/api/generated/`) и встроенный бандл `internal/desk/ui/`.
- [ ] Прогнать `make test-web`, обновить `e2e/` и выполнить визуальную проверку в headless Chrome (`1440px`/`1024px`/`390px`, light/dark).

## R4 — Документация, VitePress и PDF
- [ ] Обновить `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md` и `docs/` со ссылками на `withvernier/vernier`.
- [ ] Пересобрать и проверить VitePress-портал (`make pages`, `ignoreDeadLinks: false`) и печатные PDF (`docs/print/` → `output/pdf/vernier-*.pdf`, `make pdfs`, `make test-pdfs`).
