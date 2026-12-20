# Tasks: Agent DX без иллюзий, устранение Harness Tax и регулятор автономии (LOA 5–7)

## W0 · ADR-0024 и OpenSpec-изменение (VRN-406)
- [x] Добавить `docs/adr/ADR-0024-agent-dx-and-risk-proportional-autonomy.md` с актуальными C4-компонентами (`ui-hq`, `ui-desk`, `ui-api`, `macos-shell`), 4 опорами Agent DX + LOA 5–7 и ссылками на рецензируемую литературу.
- [x] Зарегистрировать `ADR-0024` в `docs/adr/README.md` (24 ADR: 11 `accepted`, 13 `proposed`).
- [x] Создать пакет `openspec/changes/agent-dx-and-autonomy-dial/{proposal.md,design.md,tasks.md,specs/*/spec.md}`.
- [x] Проверить `vrn agent spec validate agent-dx-and-autonomy-dial`, `vrn agent arch check -reflexion -strict`, `vrn agent arch check -erosion` и `vrn agent test-guard -worktree`.

## W1 · Опора A — Quick Wins P0 (снятие Harness Tax)
- [ ] Сделать `includeInErosionTree` полиглотным (`internal/openspec/erosion.go` поверх `internal/langast`) с уважением `.gitignore`/`.ctxignore`.
- [ ] Добавить явный `-base main` в промпт диспатча (`internal/coordinator/prompt.go`, `internal/desk/coordinator_supervisor.go`).
- [ ] Реализовать защиту от `exit-0-без-submit` (`exited_without_submit`) и жёсткий `retry cap = 2` в супервизоре координатора.
- [ ] Исправить `check-write` для префиксов каталогов `dir/` (`internal/desk/writecheck.go`, `internal/agentcli/check_write.go`).
- [ ] Сжать вывод `arch trace`, `arch check -erosion`, `arch check -reflexion`, `brief` и `context --tier l0` на 95–98% по умолчанию (полный вывод по `--verbose`/`--full`).
- [ ] Добавить APFS CoW-клонирование `web/node_modules` при создании worktree и проверить `.gitignore`.

## W2 · Опора C — Скорость PG17 + Pre-computed Turn-1 Prompt
- [ ] Перевести тесты `internal/desk` на общий foreground PG17 `TestMain` + `TEMPLATE DB` (ускорение в 12–20× и `0` зомби-процессов `postgres`).
- [ ] Реализовать Pre-computed Turn-1 Dispatch Prompt с соблюдением анти-эрозийного бюджета строк `600/120`.

## W3 · Опора B — ACI и хуки
- [ ] Реализовать единую команду `vrn agent verify`.
- [ ] Добавить многосценарный `vrn agent evaluate` с таймаутом `5m` и флаг `vrn agent submit --eval-cmd`.
- [ ] Перевести OCC `-rev` на task-scoped `task_rev` для исключения межзадачных `409 Conflict`.
- [ ] Сократить отказы хуков до 1 строки без упоминания запрещённого `vrn pair`; исправить `StopGate` и `agy TrajectoryTracker`.

## W4 · Опора D — Регулятор автономии (Autonomy Dial LOA 5–7)
- [ ] Реализовать серверные режимы `strict` / `semi_auto` / `green_autopilot`, 10% Probabilistic Audit Sampling и 15-секундное окно вето / Undo при 100% зелёных детерминированных гейтах.
- [ ] Добавить операторские контролы и уведомления в `ui-hq`, `ui-desk`, `ui-api` и `macos-shell`, гарантируя `403 Forbidden` для всех агентских токенов.
