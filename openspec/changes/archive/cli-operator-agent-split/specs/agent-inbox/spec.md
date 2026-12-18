# Спецификация: разделение CLI `ctx` и `ctx agent`

## ADDED Requirements

### Requirement: Разделение операторских и агентских команд CLI
Система MUST разделять единый бинарник `ctx` на операторское пространство верхнего уровня (`ctx <cmd>`), непривилегированное JSON-поддерево ИИ-агента (`ctx agent <cmd>`) и скрытый системный обработчик хуков (`ctx hook`).

#### Scenario: Агент вызывает операторскую команду через `ctx agent` или `ctx-agent`
- **WHEN** исполнитель вызывает `ctx agent setup`, `ctx agent init`, `ctx agent hook`, `ctx agent worktree audit -prune`, `ctx-agent setup` или `ctx-agent init`
- **THEN** CLI отказывает в выполнении с ненулевым кодом возврата и без изменения файлов или конфигурации, указывая использовать операторскую команду `ctx`

#### Scenario: Агент выполняет read-only диагностику и рабочий цикл
- **WHEN** исполнитель вызывает `ctx agent brief`, `ctx agent doctor`, `ctx agent worktree audit` (без `-prune`) или те же команды через алиас `ctx-agent`
- **THEN** команда выполняется неинтерактивно, возвращает валидный JSON и не меняет настройки harness или рабочие копии

#### Scenario: Оператор запускает управление сервером и бэкапами через `ctx`
- **WHEN** оператор вызывает `ctx status`, `ctx open`, `ctx desk status`, `ctx backup verify DIR` или `ctx worktree prune --dry-run`
- **THEN** команда выполняется через корневой CLI `ctx`, делегируя серверные и backup-операции бинарнику `ctx-desk` без импорта `internal/desk` в `cmd/ctx`

### Requirement: Серверный запрет человеческих решений для актора `agent`
Сервер `ctx-desk` MUST отвергать запросы с заголовком `X-CTX-Actor: agent` к операциям решений человека L1–L4 и локального слияния Git.

#### Scenario: Запрос с заголовком `X-CTX-Actor: agent` пытается утвердить решение или выполнить слияние
- **WHEN** HTTP-клиент отправляет `POST /api/git/merge` или `POST /api/action` с человеческим действием решения (например, утверждение плана, приёмка части, ответ на вопрос, одобрение предложения или L3) и заголовком `X-CTX-Actor: agent`
- **THEN** `ctx-desk` возвращает статус `403 Forbidden` (RFC 9457 `application/problem+json`) и не изменяет состояние задачи или Git

#### Scenario: Запрос с заголовком `X-CTX-Actor: agent` выполняет разрешённую агентскую операцию
- **WHEN** `ctx agent` отправляет разрешённое действие (`proposal`, `plan`, `progress`, `start`, `submit`, `ask`, `critical`, `check`, `consult`, `handoff`) с заголовком `X-CTX-Actor: agent`
- **THEN** `ctx-desk` обрабатывает команду в обычном порядке с проверкой ревизии и границ

### Requirement: 5-событийные хуки в `ctx init`, защита периметра в `PreToolUse` и строгость `ctx setup`/`ctx doctor`
Команды `ctx setup`, `ctx init`, `ctx hook` и `ctx doctor` MUST обеспечивать целостность границ доверия для сред `agy` и `codex`.

#### Scenario: `ctx init` настраивает полный 5-событийный цикл хуков
- **WHEN** оператор выполняет `ctx init` (или `ctx init --local-only`)
- **THEN** `.agents/hooks.json` и `.codex/hooks.json` содержат команды `ctx hook --harness agy|codex --event ...` для всех 5 событий (`session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`) без упоминания `pi-go`

#### Scenario: `PreToolUse` блокирует попытку агента изменить периметр harness
- **WHEN** в `ctx hook --event pre_tool` поступает попытка записи в `.agents/hooks.json`, `.codex/hooks.json`, `~/.codex/rules/ctx.rules`, скиллы `ctx-next` или shell-команда `ctx setup` / `ctx init` / `ctx worktree prune`
- **THEN** хук блокирует операцию (`exit 2`) с понятным объяснением причины

#### Scenario: `ctx setup` и `ctx doctor` проверяют `ctx.rules` и установку в `PATH`
- **WHEN** оператор выполняет `ctx setup` (опционально с `--install-bin`) и затем `ctx doctor`
- **THEN** `ctx.rules` разрешает только префикс `ctx agent` (включая реальный путь `$HOME/.local/bin/ctx`) и переходный `ctx-agent`, `SKILL.md` использует канонический `ctx agent`, а `ctx doctor` проверяет наличие `ctx` в `PATH`, покрытие 5 событий хуков и отсутствие `allow` на голый `ctx`
