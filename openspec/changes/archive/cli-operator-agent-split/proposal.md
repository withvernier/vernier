---
task: CTX-168
adrs:
  - ADR-0002
  - ADR-0003
  - ADR-0005
---

# Разделить CLI на `ctx` (оператор и хуки) и `ctx agent` (непривилегированный агент)

## Зачем

Сейчас клиентские бинарники `bin/ctx` и `bin/ctx-agent` собраны из одного пакета `cmd/ctx-agent`. В результате операторские команды (`setup`, `init`, `hook`, `worktree audit -prune`) находятся внутри агентского префикса и попадают под авто-разрешение `prefix_rule(pattern=["ctx-agent"], decision="allow")` в `~/.codex/rules/ctx.rules`. Кроме того:
- `init` настраивает только `SessionStart -> ctx-agent brief` вместо всех 5 событий жизненного цикла хуков (`session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`);
- `setup` не добавляет `$HOME/.local/bin/ctx` в `ctx.rules` и не устанавливает бинарники в `PATH`, а `SKILL.md` привязан к относительному `./bin/ctx-agent`;
- на сервере `ctx-desk` нет явной проверки заголовка `X-CTX-Actor: agent` на эндпоинтах решений человека и слияния.

## Что меняется

- **R1 (разделение CLI и серверная граница актора):**
  - Вводится корневой Kong CLI `cmd/ctx`: операторские команды верхнего уровня (`setup`, `init`, `doctor`, `status`, `open`, `desk`, `backup`, `worktree prune`), скрытый системный `ctx hook` и непривилегированное поддерево `ctx agent`.
  - Логика агентского CLI переносится в `internal/agentcli`; `cmd/ctx-agent` (и вызов бинарника `ctx` через имя/симлинк `ctx-agent`) становится тонким совместимым алиасом строго для поддерева `ctx agent` без доступа к `setup`, `init`, `hook`, `worktree prune`, `desk`, `backup`.
  - Клиент `ctx agent` передаёт `X-CTX-Actor: agent`; сервер `ctx-desk` отклоняет запросы с `X-CTX-Actor: agent` к человеческим действиям принятия решений L1–L4 и слияния (`/api/git/merge`, человеческие действия `/api/action`).
- **R2 (`ctx setup`, `ctx init` с 5 событиями, `PreToolUse`-защита периметра, `SKILL.md`, `ctx doctor` и C4):**
  - `ctx setup` обновляет `SKILL.md` (agy и codex, с каноническим `ctx agent`), `agents/openai.yaml`, `ctx.rules` (с реальным `$HOME/.local/bin/ctx` и `allow` только на `ctx agent` и безопасный переходный `ctx-agent`) и с `--install-bin` ставит симлинки `~/.local/bin/ctx` и `~/.local/bin/ctx-desk`.
  - `ctx init` настраивает `.agents/hooks.json` и `.codex/hooks.json` на все 5 событий (`session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`) через `ctx hook --harness agy|codex --event ...`.
  - `PreToolUse` в `internal/hook` блокирует модификацию файлов периметра (`.agents/hooks.json`, `.codex/hooks.json`, `ctx.rules`, скиллы `ctx-next`) и shell-вызовы операторских команд (`ctx setup`, `ctx init`, `ctx worktree prune`, `ctx backup`, `ctx desk`).
  - `ctx doctor` проверяет наличие `ctx` в `PATH`, покрытие 5 событий в `hooks.json` и отсутствие `allow` на голый `ctx` в `ctx.rules`.
  - Обновляется карта C4 `openspec/architecture.yaml`.
