---
status: accepted
affects_c4: [coordinator]
capabilities: [coordinator-waves]
---

# ADR-0042: ACP Wave 2 Client Gatekeeper: write-time контроль путей, `LoopDetector` и read-only MCP

## Контекст

В первой волне внедрения Agent Client Protocol ([ADR-0032](ADR-0032-acp-transport-and-coordinator-client.md)) листовой пакет `internal/coordinator/acp` реализовал транспорт NDJSON JSON-RPC 2.0, изоляцию группы процессов (`Setpgid`), санитизацию секретов окружения и fail-closed отказ на входящих запросах `session/request_permission` без обработчика. Для перехода к практическому контролю дочерних ACP-агентов этого недостаточно: клиенту необходим детерминированный механизм write-time проверки области путей (`paths`-policy), защита от зацикливания вызовов инструментов и валидация передаваемых в `session/new` MCP-серверов без вывода пакета из статуса листового stdlib-модуля.

Исследования безопасности автономных агентов показывают, что одних пост-фактум проверок коммита недостаточно: агент способен повредить файлы вне выделенного worktree, обойти ограничения через перенаправления shell, бесконечно повторять одинаковые ошибочные вызовы инструментов или получить скрытый канал записи через внешний/мутирующий MCP-сервер.

Данное решение развивает [ADR-0003](ADR-0003-worktree-boundary.md), [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md) и [ADR-0032](ADR-0032-acp-transport-and-coordinator-client.md).

## Решение

### 1. Write-time `Gatekeeper` для `session/request_permission`

В модуле `internal/coordinator/acp/gatekeeper.go` (с подключением через `WithGatekeeper` в `internal/coordinator/acp/client.go`) введён fail-closed оценщик `Gatekeeper` (`GatekeeperPolicy`, `DefaultGatekeeperPolicy`, `NewGatekeeper`, `EvaluatePermission`, `PermissionHandler`):

| Класс инструмента | Правило оценки (`EvaluatePermission`) | Поведение при отказе |
| :--- | :--- | :--- |
| Чтение (`read`, `search`, `think`, `fetch`) | Пути проверяются на принадлежность `WorktreeRoot` (`normalizePathInRoot`); для `fetch` HTTP/HTTPS URL не трактуются как локальные пути. | `reject_once` с причиной `path_outside_scope`. |
| Запись (`edit`, `delete`, `move`, `write`, `create`, `patch`, `apply_patch`) | Обязателен непустой список путей из `locations` / `rawInput`; каждый путь обязан лежать внутри `WorktreeRoot` и совпадать с `AllowedPaths` (`pathMatchesAllowed`). Защищённые зоны `.git` и `openspec/specs` требуют явного префикса в `AllowedPaths` и не открываются широкими glob-шаблонами. | `reject_once` с причиной `path_outside_scope`. |
| Выполнение (`execute`, `shell`, `bash`, `terminal`, `command`) | Запрещены выход `cwd`/аргументов за `WorktreeRoot` (`shellEscapesWorktree`), операторы перенаправления и цепочек (`>`, `;`, `&&`, `||`, `` ` ``, `$(`), а при `DenyShellWrites == true` (по умолчанию) разрешён только закрытый allowlist read-only команд (`git status/diff/log/...`, `go test/vet/...`, `bun test`, `rg`, `ls` и др. без мутирующих флагов). | `reject_once` с причиной `shell_write_blocked`. |
| Неизвестный инструмент или `ToolCall == nil` | Fail-closed блокировка без попытки угадать намерение. | `reject_once` (`unknown_tool_blocked` / `missing_tool_call`). |

Если в `PermissionRequest.Options` отсутствует подходящий вариант `OptionID`, `PermissionHandler` возвращает `CancelledPermission()` (fail-closed). Каждое решение фиксируется в потокобезопасном ограниченном журнале `AuditLog()` (до `1024` записей) и опциональном callback `OnDecision`.

### 2. Потокобезопасный `LoopDetector` со скользящим окном

Структура `LoopDetector` (`NewLoopDetector`, `Record`, `Reset`) хранит ограниченное скользящее окно последних вызовов инструментов (`DefaultMaxIdenticalCalls = 3`, `DefaultLoopWindow = 12`) и отслеживает два условия зацикливания:

- подряд идущие вызовы с одинаковой нормализованной сигнатурой `(toolKind, target)` не менее `maxIdenticalCalls` раз;
- повторение одинакового ошибочного исхода (`outcome` вне успешного набора) для той же сигнатуры не менее `maxIdenticalCalls` раз в пределах всего окна.

При срабатывании `EvaluatePermission` принудительно переводит решение в отказ (`Allowed = false`, `Kind = reject_once`, `Reason = loop_detected`, `LoopDetected = true`).

### 3. Валидация read-only и loopback MCP-серверов в `Client.NewSession`

В `internal/coordinator/acp/protocol.go` добавлена функция `ValidateReadOnlyMCPServers(servers []MCPServerConfig)`, вызываемая автоматически в `Client.NewSession` (`internal/coordinator/acp/client.go`) до отправки JSON-RPC фрейма `session/new`:

- каждый сервер обязан иметь непустое имя, флаг `ReadOnly == true` и не содержать запрещённых write/exec скоупов (`write`, `edit`, `delete`, `mutate`, `exec`, `shell`, `admin`, `push`, `commit`, `*`, `all`);
- одновременно задавать `command` и `url` запрещено;
- для HTTP/SSE MCP-серверов допускаются только схемы `http`/`https` без `userinfo`, строго на loopback (`localhost` или loopback IP `127.0.0.1`/`::1`) и без запрещённых заголовков (`IsForbiddenEnvKey`);
- для `stdio` MCP-серверов обязательна непустая команда, запрещены `IsForbiddenEnvKey`, а секретные переменные (`IsSecretEnvKey`) допускаются только при явном перечислении в `AllowEnv`.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Импортировать `internal/hook` или `internal/desk/riskpath` внутрь `internal/coordinator/acp` | Нарушает инвариант листового stdlib-пакета из [ADR-0032](ADR-0032-acp-transport-and-coordinator-client.md) и создаёт лишние C4-связи. | Автономные stdlib-проверки путей, shell и MCP внутри `internal/coordinator/acp`. |
| Проверять MCP-серверы только на стороне внешнего ACP-агента | Внешний процесс не является доверенной границей безопасности; невалидная конфигурация не должна уходить по wire-протоколу. | Fail-closed вызов `ValidateReadOnlyMCPServers` в `Client.NewSession` до отправки JSON-RPC запроса. |
| Разрешать неизвестные инструменты и shell-команды по blacklist | Любой новый инструмент или обходной оператор shell обходит политику записи. | Белый список read-only команд и fail-closed отказ на неизвестных инструментах и пустых путях записи. |

## Последствия и проверка

- **Положительные:** `internal/coordinator/acp` остаётся нуль-зависимым листовым stdlib-пакетом в границах компонента `coordinator` без новых C4-рёбер и обеспечивает write-time контроль путей, защиту `.git`/`openspec/specs`, обнаружение циклов и read-only/loopback валидацию MCP.
- **Компромиссы:** read-only allowlist shell-команд намеренно консервативен; новые безопасные команды чтения должны добавляться явно через `isReadOnlyStage` с тестами.
- **Способ проверки:**
  - `internal/coordinator/acp/gatekeeper_test.go` — тесты `TestGatekeeperWritePathPolicyAndProtectedPaths`, `TestGatekeeperReadOnlyAndUnknownTools`, `TestGatekeeperShellCommandPolicy`, `TestLoopDetectorConsecutiveWindowErrorsAndConcurrency`, `TestValidateReadOnlyMCPServers`, `TestClientIntegrationWithGatekeeperAndMCPValidation`, `TestWithGatekeeperOptionFailClosedWithoutRejectOption`;
  - `go test -race -count=1 ./internal/coordinator/acp/...`, `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Модель write-time ограничений, защиты от зацикливания и изоляции MCP опирается на досье [Безопасность Координатора и проактивные агенты](../research/coordinator-security-and-proactive-agents.md) и границы ACP из [ADR-0032](ADR-0032-acp-transport-and-coordinator-client.md).
