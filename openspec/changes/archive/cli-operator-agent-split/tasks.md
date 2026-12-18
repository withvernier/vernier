# Задачи реализации CTX-168

## R1. Единый `cmd/ctx`, `internal/agentcli`, переходный `cmd/ctx-agent` и серверный `X-CTX-Actor: agent`
- [x] Вынести клиентские и рабочие команды агента из `cmd/ctx-agent` в `internal/agentcli` (убрав операторские `setup`, `init`, `hook`, `worktree -prune` из ветки `agent`).
- [x] Реализовать корневой Kong CLI `cmd/ctx`: операторские `setup`, `init`, `doctor`, `status`, `open`, `desk`, `backup`, `worktree prune`, скрытый `hook` и встроенное поддерево `agent`.
- [x] Превратить `cmd/ctx-agent` (и вызов `ctx` через `argv[0] == "ctx-agent"`) в тонкий совместимый алиас строго на поддерево `agent`.
- [x] Добавить заголовок `X-CTX-Actor: agent` в HTTP-клиент `internal/agentcli` и серверную проверку `403 Forbidden` в `internal/desk/api.go` для человеческих решений L1–L4 и `/api/git/merge`.
- [x] Написать модульные и интеграционные тесты для разделения команд, алиаса `ctx-agent` и серверного запрета `X-CTX-Actor: agent`.

## R2. `ctx setup`, `ctx init` (5 событий хуков), `PreToolUse`-защита периметра, `SKILL.md`, `ctx doctor` и C4
- [x] Обновить `ctx setup`: канонический `SKILL.md` (`ctx agent`), `ctx.rules` с реальным `$HOME/.local/bin/ctx` и без `allow` на голый `ctx`, флаг `--install-bin` для симлинков в `~/.local/bin`.
- [x] Обновить `ctx init`: генерация `.agents/hooks.json` и `.codex/hooks.json` на все 5 событий (`session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop` -> `ctx hook --harness ... --event ...`).
- [x] Добавить в `internal/hook` (`PreToolUse`) блокировку редактирования файлов периметра harness и shell-вызовов операторских команд `ctx setup|init|worktree prune|backup|desk`.
- [x] Расширить `ctx doctor` проверкой `ctx` в `PATH`, 5 событий хуков и строгости `ctx.rules`.
- [x] Обновить `openspec/architecture.yaml` и OpenSpec-документацию; прогнать `go vet ./...` и `go test -race ./...`.
