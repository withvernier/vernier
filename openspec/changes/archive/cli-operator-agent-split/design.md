# Архитектура разделения `ctx` и `ctx agent`

## Границы C4 и зависимости

- Контейнер `cli` включает `cmd/ctx`, `cmd/ctx-agent` и `internal/agentcli` (компонент `agent`), а также `internal/hook`.
- `cmd/ctx` **не импортирует** `internal/desk` (PostgreSQL `pgx`, `goose`, `huma`, встроенный Web UI), чтобы сохранять быстрый старт `ctx hook` (< 250 мс) и чистую границу между `cli` и `server`. Операторские команды `ctx desk` и `ctx backup` делегируют выполнение бинарнику `ctx-desk` (рядом с текущим исполняемым файлом или в `PATH`).
- `cmd/ctx-desk` и `internal/desk` отвечают за проверку серверной границы актора (`X-CTX-Actor: agent` → `403 Forbidden` для решений L1–L4 и локального слияния).

## Три уровня защиты границ доверия

1. **Пространство команд и `ctx.rules`:** `ctx.rules` разрешает без подтверждения только `ctx agent` (и безопасный алиас `ctx-agent`, ограниченный поддеревом `agent`). Операторские команды `ctx setup`, `ctx init`, `ctx worktree prune`, `ctx backup`, `ctx desk` остаются вне `allow`.
2. **Runtime-хук `PreToolUse` (`internal/hook`):** дополнительно режет попытки агента править файлы настроек harness (`.agents/hooks.json`, `.codex/hooks.json`, `~/.codex/rules/ctx.rules`, скиллы `ctx-next`) и вызывать операторские команды `ctx` через shell.
3. **Сервер `ctx-desk` (`internal/desk/api.go`):** запрещает запросам с `X-CTX-Actor: agent` вызывать `/api/git/merge` и человеческие команды `/api/action` (решения по предложениям, вопросам, планам, частям, критическим изменениям, публикациям).

## Совместимость и миграция

- Существующие скрипты и сессии, вызывающие `ctx-agent <cmd>` или `ctx agent <cmd>`, продолжают работать для всех агентских команд, включая read-only `doctor` и `worktree audit` (без `-prune`).
- Попытка вызвать `ctx-agent setup`, `ctx-agent init`, `ctx-agent hook`, `ctx-agent worktree audit -prune` возвращает ошибку с указанием использовать операторский `ctx <cmd>`.
- `pi-go` не поддерживается и не добавляется.
