# Политика безопасности (SECURITY)

## Модель угроз (Local-First)

**Vernier** спроектирован как локальный однопользовательский инструмент разработки:

- Сервер `vrn-desk` привязывается исключительно к loopback-интерфейсу (`127.0.0.1`). **Не выставляйте `vrn-desk` в общую сеть** и не проксируйте его наружу без отдельного шлюза аутентификации.
- PostgreSQL 17 работает через локальный Unix-сокет внутри каталога данных экземпляра (`~/.vernier` или `~/.vernier-demo`).
- HTTP-слой (`internal/desk/http.go`) применяет защитные заголовки (`Cache-Control: no-store`, строгий `Content-Security-Policy`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`), проверяет `Host`, `Origin`, `Sec-Fetch-Site`, требует заголовок `X-VRN-Desk: 1` (либо Bearer-токен) для `/api/*`, устанавливает субъект через `ResolvePrincipal` и ограничивает размер тела запроса (`128 KiB`).
- Ключи внешних интеграций (OpenViking, Jira) читаются только из переменных окружения на стороне сервера и никогда не передаются в браузер.

### Сообщение об уязвимостях (Responsible Disclosure)

Если вы обнаружили уязвимость безопасности в Vernier (обход периметра хуков, утечку секретов, обход `ResolvePrincipal`, инъекцию команд или нарушение изоляции зон):

1. **Не публикуйте** детали уязвимости, PoC или реальные секреты в публичных GitHub Issues или Pull Requests.
2. Если в `withvernier/vernier` доступен пункт `Security → Advisories → Report a vulnerability`, откройте приватный отчёт. Иначе свяжитесь с владельцем репозитория по закрытому каналу.
3. Укажите затронутый компонент (`vrn`, `vrn hook`, `vrn-desk`, `internal/security`, `internal/eval` и т.д.), точную ревизию (`git rev-parse HEAD`), шаги воспроизведения и оценку влияния.
4. Исправление готовится в изолированной ветке с регрессионным тестом (под `go test -race`) до публичного раскрытия.

## Разделение привилегий (`ADR-0006`)

Подробное обоснование зафиксировано в [`docs/adr/ADR-0006-hooks-and-cli-split.md`](docs/adr/ADR-0006-hooks-and-cli-split.md):

- **Операторский контур (`vrn`):** человеческие команды верхнего уровня (`vrn setup`, `vrn init`, `vrn doctor`, `vrn status`, `vrn open`, `vrn desk`, `vrn backup`, `vrn worktree prune`, `vrn close`) требуют явного намерения разработчика и запрещены для вызова агентом.
- **Агентский контур (`vrn agent`):** непривилегированный неинтерактивный JSON-интерфейс (и совместимый бинарник `vrn-agent`). Передаёт в `vrn-desk` заголовок `X-VRN-Actor: agent`.
- **Правила Codex / AGY (`.codex/rules/vrn.rules`):** устанавливаются через `vrn setup`, ограничивая автоматическое выполнение операторских команд `vrn` и защищая конфигурацию harness.
- **Серверный allowlist (`internal/desk/api.go`):** для субъекта `agent` конечная точка `POST /api/action` работает в режиме **fail-closed** и допускает только ограниченный список агентских действий (`receive`, `ask`, `critical`, `plan`, `start`, `stop`, `submit`, `taint_run`, `consult`, `handoff_*`, `record_input_check`, `sync_input_checks`). Все человеческие решения (`approve`, `return`, `decide`, `decide_critical`, `answer`, `take`, `link`, `dismiss`, `endorse_run`, `verify`, `request_sync`, `close_task`, `create`, `note`) и слияние `POST /api/git/merge` возвращают **`403 Forbidden`**.

## Граница доверия внешних входящих и утверждений (`ADR-0013`)

Подробная модель зафиксирована в [`docs/adr/ADR-0013-external-ingress-provenance-and-claims.md`](docs/adr/ADR-0013-external-ingress-provenance-and-claims.md):

- **Fail-closed аутентификация (`ResolvePrincipal`, `internal/desk/principal.go`):** сервер вычисляет роль вызывающего субъекта (`operator`, `agent`, `connector`, `unknown`) строго по проверяемым транспортным учётным данным. Клиентский заголовок `X-VRN-Actor` **никогда** не выдаёт прав оператора или коннектора:
  - **`operator`:** браузерная `HttpOnly; SameSite=Strict` cookie `vrn_operator_session` (HMAC-SHA256, привязанный к `host`, в сочетании с `Sec-Fetch-Site: same-origin` и `X-VRN-Desk: 1`) либо `Authorization: Bearer <token>` с файлом `0600` `$DATA_DIR/operator.token`;
  - **`connector`:** `Authorization: Bearer <token>` с файлом `0600` `$DATA_DIR/connector.token` — допущен **только** к `POST /api/ingest`;
  - **`agent`:** локальный `vrn agent` / хуки (`X-VRN-Actor: agent` + `X-VRN-Desk: 1`) и loopback `/mcp` — допущен строго к агентскому allowlist маршрутов и публичной проекции;
  - **`unknown`:** любой неидентифицированный запрос (включая `X-VRN-Actor: operator` без токена/cookie или неверный Bearer) получает **`403 Forbidden`**.
- **Карантин `POST /api/ingest` (`internal/desk/ingest.go`):** входящие сообщения каналов `eml`, `jira`, `messenger` проходят fail-closed `security.AuditText`, безусловную очистку невидимых символов (`StripIngressUnicode`: BiDi, Unicode Tags, Zero-Width) и редактирование секретов (`security.Redact`) **до** записи очищенной копии (`sanitized_blob_sha256`) в `desk_blobs` и таблицы `letter`. Внешние письма всегда получают `integrity = 'untrusted'`, остаются в статусе `pending` и **не привязываются автоматически** к задачам (хранится только подсказка `suggested_task_id` в неизменяемой таблице `message_provenance`).
- **Серверная проекция и `body_redacted` (`internal/desk/state_projection.go`):** при отдаче `/api/state` субъекту `agent` сервер исключает все `private`-письма (`private = true` или `provenance.confidentiality = 'private'`), а у публичных `untrusted`-писем обнуляет сырое тело (`body = ""`) и выставляет `body_redacted: true`. Аналогично `GET /api/blobs/{sha256}` проверяет ACL, а поток SSE `/api/events` разведён на независимые каналы `events:operator` и `events:agent`.
- **Субъектно-вычисляемое `claim_state` (`internal/desk/claims.go`):** утверждения (`claim`) и основания (`claim_evidence`) неизменяемы (триггеры `reject_edit()`). Состояние `claim_state` (`verified`, `stale_input`, `contradicted`, `unverified`) вычисляется сервером **после** фильтрации доступных конкретному субъекту оснований — приватное опровержение оператора не меняет `claim_state` в проекции агента даже косвенно.
- **Карантин MCP (`sdd_propose_note`):** сервер игнорирует клиентские декларации доверия (`endorsed: true`, `provenance: trusted_local`), всегда фиксирует `channel = 'mcp'` и `integrity = 'untrusted'` в `message_provenance`, сканирует текст на секреты и создаёт письмо со статусом `pending` (`auto_approved: false`) без прямой записи в Git или Jira.

## Стена графа для внешних и AI-сигналов (`Graph Firewall`, `ADR-0014`)

Подробное обоснование см. в [`docs/adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md`](docs/adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md):

- Все узлы и рёбра двунаправленного графа реальности (`RealityGraph`, `web/src/lib/reality-graph.ts`) наследуют двумерные IFC-метки: `integrity: "trusted" | "untrusted"` и `confidentiality: "public" | "private"`.
- **Нулевой 2-hop пробой:** транзитивные 2-hop мосты **никогда** не проходят через узлы с `integrity = "untrusted"` или рёбра уровня `inferred` (`mentions`, `suggested_for`). Внешнее письмо или AI-бот не могут связать два C4-компонента или подменить ограничения задачи простым упоминанием кодов в тексте.
- **Единственный лифт в архитектуру:** внешний `signal`/`claim` переходит в `verified`/`conflict` только через явные действия оператора **Проверить / Оспорить** (`claim_evidence` с `input_digest`), а в `declared` — только через черновик **Использовать** (`POST /api/claims/{id}/draft`) и штатную приёмку L2/L4.

## 5-событийные хуки жизненного цикла (`vrn hook`)

Модуль `internal/hook` реализует единый протокол для `agy` и `codex` по 5 событиям:

| Событие | Защитные функции |
| :--- | :--- |
| `session_start` | Инъекция не-приватных сигналов очереди Почты (без сдвига `ack`-курсора) и обнаружение расхождений co-edit. |
| `before_turn` | Актуальные сигналы решений и проверка параллельных ручных правок человека в рабочей копии. |
| `pre_tool` | Fail-closed проверка shell-команд, путей записи, встроенных секретов, периметра harness, co-edit конфликтов и области записи активного запуска. |
| `post_tool` | Обновление SHA-256 отпечатков файлов в `CoEditTracker` и запись событий в `TrajectoryTracker` (выявление `edit-thrashing` и `denied-loop`). |
| `stop` | Авторитетный Stop-gate (`.vrn/checks.json` + проверка OpenSpec/C4) с отправкой результата в `POST /api/check-outcome`. |

### Токенизатор shell, read-only Git и периметр harness

- **Токенизация и развёртка обёрток (`internal/hook/shell_*.go`):** парсер разбирает конвейеры, перенаправления, подстановки и итеративно разворачивает обёртки (`env`, `sudo`, `command`, `builtin`, `nohup`, `nice`, `time`, `timeout`, `stdbuf`, `xargs`, вложенные `sh`/`bash`/`zsh`/`dash -c`). Превышение глубины, нераспознанные конструкции, динамические имена команд (`$`, `` ` ``) и `eval`/`exec`/`source`/`.` отклоняются **fail-closed**.
- **Read-only Git policy (`internal/hook/policy_git.go`):** в фазах `spec` и `review` разрешён только явный allowlist read-only подкоманд `git` (`status`, `log`, `diff`, `show`, `worktree list` и т.д.). Блокируются опасные `git -c` (`core.fsmonitor`, `core.pager`, `core.sshcommand`, `core.editor`, `core.hookspath`, `diff.external`, `credential.helper`, `protocol.ext.allow`) и опасные переменные окружения (`LD_PRELOAD`, `DYLD_INSERT_LIBRARIES`, `BASH_ENV`, `GIT_SSH_COMMAND`, `NODE_OPTIONS`, `PYTHONPATH` и др.).
- **Защита периметра harness (`CheckHarnessPerimeterPath`):** во всех фазах агенту запрещена модификация `.agents/hooks.json`, `.codex/hooks.json`, `.codex/rules/vrn.rules`, `.codex/skills/vernier` и `.gemini/config/skills/vernier`, а также вызов операторских команд `vrn setup|init|hook|backup|desk` и `vrn worktree prune`.
- **Co-edit guard (`internal/hook/coedit.go`):** хранит SHA-256 отпечатки файлов, записанных агентом, вне Git-дерева (`$XDG_STATE_HOME/vrn-agent/coedit` или `~/.local/state/vrn-agent/coedit`) и блокирует перезапись файла, если человек изменил его на диске между ходами.

## 2D IFC, изоляция зон и контроль секретов (`ADR-0011`)

Подробная модель описана в [`docs/adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md`](docs/adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md):

- **Зоны контекста (`/api/zones`):** записи разделяются на `confirmed`, `private` и `derived`.
  - Для субъекта `agent` действует жёсткая fail-closed изоляция:
    - чтение `GET /api/zones?zone=private` → **`403 Forbidden`** (и из общего `GET /api/zones` приватные записи исключаются);
    - запись в `POST /api/zones` с `zone: "confirmed"` → **`403 Forbidden`** (подтверждать записи может только разработчик);
    - экспорт снимка Team Hub `GET /api/sync/snapshot` → **`403 Forbidden`** для агента (для оператора экспортируется строго зона `confirmed`).
- **Taint tracking (`internal/hook/taint.go`, `internal/desk/taint.go`):** чтение контента с уровнем доверия `untrusted_external` (или неизвестным уровнем — fail-closed) помечает активный `work_run` как tainted (`taint_run`). В tainted-состоянии блокируются операции с побочными эффектами (`check-write`, `submit`, публикация и др.) до явного операторского подтверждения `endorse_run`.
- **Сканирование секретов и аудит (`internal/security`):**
  - Единый детектор на базе `gitleaks/v8` сканирует команды и полезную нагрузку хуков, входящие данные, запросы MCP/поиска и файлы проекта (`vrn agent audit`).
  - Сырые значения секретов никогда не возвращаются в отчётах и логах — они заменяются детерминированным маркером `[REDACTED:<rule_id>]`.
  - Аудитор `AuditText` дополнительно выявляет невидимые Unicode BiDi-символы (Trojan Source, `unicode-bidi`), блок Unicode Tags (`U+E0000..U+E007F`, `unicode-tag`), символы нулевой ширины (`unicode-zero-width`) и директивы prompt-injection (включая скрытые HTML-комментарии).

## Независимая верификация (`ADR-0008`)

Подробности см. в [`docs/adr/ADR-0008-isolated-eval-pbt-and-retrace.md`](docs/adr/ADR-0008-isolated-eval-pbt-and-retrace.md):

- **Изолированный read-only Evaluator (`internal/eval`, `vrn agent evaluate`):**
  - Резолвит переданную Git-ссылку в точные `commit_sha` и `tree_sha`.
  - Создаёт временный detached worktree (`git worktree add --detach`) с очищенным Git-окружением (`core.hooksPath=/dev/null`, `GIT_CONFIG_GLOBAL=/dev/null`, без унаследованных `GIT_DIR`/`GIT_WORK_TREE`).
  - После прогона команд проверяет инвариант неизменности (`git status --porcelain --untracked-files=all` пуст и `HEAD^{tree} == tree_sha`). Любая запись помечает отчёт `dirty_after_eval: true` и `passed: false`.
  - Вычисляет криптографическую привязку `evidence_sha256` от канонического JSON-отчёта (`commit_sha`, `tree_sha`, `passed`, `dirty_after_eval`, `checks`).
- **AST-защита тестов (`internal/gitcheck/testguard*.go`, `vrn agent test-guard`):**
  - Анализирует AST изменённых тестовых файлов для **Go** (`go/ast`), **TypeScript/TSX/JavaScript** и **Python** (`gotreesitter`).
  - Обнаруживает и блокирует удаление тестов (`test_deleted`), добавление пропусков (`test_skipped`: `t.Skip*`, `.skip`, `pytest.mark.skip` и т.д.) и существенное сокращение проверок (`assertions_reduced`: до 0 или более чем в 2 раза), возвращая структурированный блок `remediation`.

См. также глубокий технический разбор в [`docs/dev/security-and-hooks.md`](docs/dev/security-and-hooks.md).
