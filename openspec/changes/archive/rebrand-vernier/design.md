# Design: Жёсткий ребрендинг системы в Vernier (`vrn`)

## Архитектура бренда и неймспейс

1. **Продукт и CLI:** `Vernier` — бинарники `vrn` (единый CLI с разделением операторских команд и `vrn agent`), `vrn-desk` (локальный сервер и PostgreSQL 17), `vrn-agent` (прямой CLI-раннер агента для тестов и скриптов) и `vrn-compare` (сравнение снимков внешнего `CTX Hub`).
2. **Подсистемы (имена сохраняются):** `Sliding Desk` (веб-интерфейс), `Decision Cockpit` (уровни L0–L4), `RealityGraph` (единый двунаправленный граф реальности).
3. **Визуальный знак (Quiet Luxury):** лаконичный монохромный SVG-знак нониуса (две параллельные шкалы со смещёнными рисками), встроенный в верхнюю полосу Sliding Desk, favicon и титулы PDF/VitePress.

## Протокольные и инфраструктурные границы (без legacy-алиасов)

- **HTTP-заголовки:** `X-VRN-Desk: 1`, `X-VRN-Actor: operator|agent`. Запросы без `X-VRN-Desk: 1` (и запросы со старым `X-VRN-Desk`) отклоняются fail-closed.
- **Переменные окружения:** `VRN_PORT`, `VRN_DESK_BIN`, `VRN_DATA_DIR`, `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN`, `VRN_ALLOW_DIRECT_MAIN`, `VRN_HOOK_UNBOUND_MAIN`, `VRN_OV_URL`, `VRN_OV_HUB_REPO`, `VRN_EMBED_URL`, `VRN_COMPARE_TOKEN`.
- **Каталоги и файлы:** `~/.vernier` (рабочий), `~/.vernier-demo` (учебный), `.vrn` (проектный маркер), `~/.codex/rules/vrn.rules`, `.agents/hooks.json` с корневой группой `"vernier"`, встроенный навык `skills/vernier/`.
- **Ключи задач и SQL-миграция:**
  - Регулярные выражения и форматирование ключей задач (`internal/desk`, `internal/agentcli`, `internal/openspec`, `web/src/lib/reality-graph.ts`, `web/src/lib/nav-graph.ts`) переходят на `VRN-\d+` (`VRN-%d`).
  - Идемпотентная миграция `internal/desk/sql/migrations/015_rebrand_vrn_task_keys.sql` (управляемая `goose/v3` и покрытая `sqlc` без сырого inline SQL в `internal/desk/*.go`) обновляет сохранённые строковые ссылки `VRN-<digits>` → `VRN-<digits>` в текстовых и JSONB-колонках активных таблиц задач, писем, планов, ревью, утверждений и внеполосных сигналов.
  - Профили сравнения и поиска во внешнем `CTX Hub` (`internal/ctx`, `internal/viking` hub profile) продолжают обращаться к внешнему API `CTX Hub` без искажения его протокола.

## Безопасный bootstrap `git worktree add` в `PreToolUse`

В `internal/agentcli/hook_events.go` на защищённой ветке `main` без активного запуска `work_run` команда `git worktree add` в каталог `.worktrees/<name>` (создающая новую ветку без модификации рабочего дерева `main`) классифицируется как безопасный bootstrap-шаг, если у текущей задачи есть утверждённый план и нет мутаций файлов в `main`. Любые прямые правки файлов, `git commit`, `git checkout` и `git push` на `main` остаются строго fail-closed.

## Фиксы UI в R3

1. **Кнопка L4-слияния поверх OOB `Git · main`:** в `web/src/api/use-desk-data.ts` и `web/src/features/desk/sliding-desk.tsx` карточки `kind === "merge"` (`level === "L4"`) строго отделяются от карантинных OOB-сигналов `Git · main`, чтобы нижняя панель всегда показывала кнопку подтверждения L4-слияния (`confirm_l4: true`).
2. **Снятие случайного утверждения (`claim`):** в панели «Утверждения и расхождения» добавляется явное операторское действие закрытия/снятия ошибочно созданного утверждения.

## План переключения догфудинга после слияния L4

1. Слить `R1..R4` в `main`.
2. Остановить `vrn-desk`, перенести каталог данных `mv ~/.vernier ~/.vernier` (при необходимости сделав бэкап).
3. Выполнить `make dogfood` (собирает `bin/vrn`, `bin/vrn-desk`, `bin/vrn-agent`, ставит симлинки и навык `vernier`, обновляет `.agents/hooks.json`, `.codex/hooks.json` и `.git/hooks/{pre-commit,pre-push}`, прогоняет `vrn doctor`).
4. Запустить `./start.command` (поднимает `vrn-desk` с автоматическим применением миграции `015_rebrand_vrn_task_keys.sql`).
