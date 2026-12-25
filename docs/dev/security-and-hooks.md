# Безопасность, 5-событийные хуки и верификация

Защитный контур **Vernier** построен по принципу **fail-closed**: при невозможности разобрать команду, установить роль субъекта, прочитать состояние taint или запустить детектор секретов действие отклоняется. Этот документ разбирает реализацию `internal/hook`, `internal/security`, `internal/gitcheck` (`test-guard`), `internal/eval`, серверную границу доверия `ResolvePrincipal` ([ADR-0013](../adr/ADR-0013-external-ingress-provenance-and-claims.md)) и `Graph Firewall` ([ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)). Сводная политика безопасности закреплена в [`SECURITY.md`](../../SECURITY.md).

## 1. Протокол `vrn hook` (5 событий для `agy` и `codex`)

Скрытый обработчик `vrn hook -harness <agy|codex> -event <event>` вызывается внешним агентным harness (конфигурации `.agents/hooks.json` и `.codex/hooks.json` создаются командой `vrn init`).

### Нормализация входа (`internal/hook/protocol.go`)

`ParseInput` декодирует JSON из `stdin` обоих форматов (`camelCase` от `agy` и `snake_case` от `codex`) в единую структуру `HookEvent`:
- `sessionId` / `session_id`, `cwd` / `workDir` / `work_dir`, `toolName` / `tool_name` / `tool`;
- `toolInput` / `tool_input` (объект или JSON-строка) → извлечение `command`/`cmd`, полезных нагрузок записи (`content`, `new_string`, `replacement`, `patch`, `edits`, `ReplacementChunks`) и путей (`path`, `file_path`, `target_file`, `TargetFile`, `paths`, `files` и др.);
- статус выполнения (`toolSucceeded`, `isError`, `error`, `exitCode`, `toolResponse.isError`).

### Матрица 5 событий и форматов ответа

| Событие | Что выполняет `HandleEvent` (`lifecycle.go`) | Ответ для `agy` (`exit 0`) | Ответ для `codex` |
| :--- | :--- | :--- | :--- |
| **`session_start`** | Читает не-приватные сигналы Почты (без сдвига `ack`) и проверяет конфликты co-edit. | `{"decision":"allow","injectSteps":[...]}` | `exit 0`, `{"continue":true,"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"..."}}` |
| **`before_turn`** | Инжектирует свежие сигналы решений и предупреждения о ручных правках человека. | `{"decision":"allow","injectSteps":[...]}` | `exit 0`, `BeforeTurn` + `additionalContext` |
| **`pre_tool`** | Проверяет операторские `vrn`-команды, секреты в команде/контенте, периметр harness, конфликты co-edit, shell-политику и `POST /api/check-write`. При отказе фиксирует `deny` в `TrajectoryTracker`. | `decision: "allow"` или `"deny"` + `reason` (+ `injectSteps` при `denied-loop`) | Разрешено: `exit 0`, `continue: true`. Запрещено: **`exit 2`**, `decision: "block"`, `reason` в `stdout` и `stderr` |
| **`post_tool`** | При успешной записи обновляет SHA-256 в `CoEditTracker` и добавляет событие в `TrajectoryTracker` (`edit-thrashing` ≥ 4 правки одного файла подряд, `denied-loop` ≥ 3 отказа подряд). | `{"decision":"allow","injectSteps":[...]}` | `exit 0`, `PostToolUse` + `additionalContext` |
| **`stop`** | Запускает `RunStopGate` (`.vrn/checks.json` + проверка OpenSpec/C4) и отправляет авторитетный отчёт в `POST /api/check-outcome`. | При сбое: `decision: "continue"` + `reason` + `injectSteps` | При сбое: **`exit 2`**, `decision: "block"`, `hookEventName: "Stop"` |

## 2. Токенизатор shell, развёртка обёрток и политика PreToolUse

Политика `EvaluatePreToolPolicy` (`internal/hook/policy.go`) оценивает каждую shell-команду по 4 последовательным инвариантам:

1. **Токенизация (`shell_tokenize.go`, `shell_word.go`, `shell_redir.go`, `shell_subst.go`):**
   - Разбирает кавычки, экранирование, конвейеры (`|`, `&&`, `||`, `;`), присваивания окружения (`KEY=VALUE`), перенаправления (`>`, `>>`, `<>`, `<<`, `<<<`) и подстановки команд.
   - Невалидный или незакрытый синтаксис сразу возвращает `invalid_command`.
2. **Развёртка обёрток (`shell_unwrap.go`, `shell_unwrap_tools.go`):**
   - Итеративно снимает известные обёртки (`env` включая `-S`, `sudo`, `command`, `builtin`, `nohup`, `nice`, `time`, `timeout`, `stdbuf`, `xargs`, а также вложенные `sh`/`bash`/`zsh`/`dash`/`ash`/`ksh -c`) до лимита глубины `maxUnwrapSteps`.
   - Динамические имена команд (`$CMD`, `` `cmd` ``) и встроенные обходы (`eval`, `exec`, `source`, `.`) отклоняются с `dynamic_command`.
3. **Защита секретов и периметра (во ВСЕХ фазах: `spec`, `review`, `implement`):**
   - Блокируется доступ к чувствительным путям (`.env`, приватные ключи и т.д.) в аргументах, переменных, перенаправлениях и даже внутри однострочников интерпретаторов (`python3 -c`, `node -e` и др.).
   - Текст команды и записываемый контент сканируются через `gitleaks/v8` (`secret_content_denied`).
   - Операторские команды `vrn setup|init|hook|backup|desk` и `vrn worktree prune` (в том числе через `vrn agent ...`) и запись в периметр harness (`.agents/hooks.json`, `.codex/hooks.json`, `.codex/rules/vrn.rules`, `.codex/skills/vernier`, `.gemini/config/skills/vernier`) безусловно отклоняются (`harness_perimeter_denied`).
4. **Фазовые ограничения (`policy_git.go`, `policy_write.go`):**
   - В фазах `spec` и `review` разрешены только read-only команды (`simpleReadOnlyCommands`), `vrn agent` и строгий allowlist read-only Git-подкоманд (`status`, `log`, `show`, `diff`, `rev-parse`, `ls-files`, `worktree list` и др.). Запрещены опасные `git -c` (`core.fsmonitor`, `core.hookspath`, `core.sshcommand`, `diff.external`, `credential.helper`, `protocol.ext.allow`) и опасные env-переменные (`LD_PRELOAD`, `DYLD_INSERT_LIBRARIES`, `BASH_ENV`, `GIT_SSH_COMMAND`, `NODE_OPTIONS`, `PYTHONPATH` и др.).
   - В фазе `implement` из команды извлекаются все целевые пути записи (перенаправления, аргументы `cp`/`mv`/`rm`/`tee`/`sed -i` и т.д.) и сверяются с утверждённым `AllowedPaths` и защищёнными контрактными путями.

## 3. Co-edit Tracker, TrajectoryTracker и 2D IFC Taint

- **`CoEditTracker` (`internal/hook/coedit.go`):** сохраняет SHA-256 отпечатки файлов, записанных агентом, вне рабочего дерева Git (`$XDG_STATE_HOME/vrn-agent/coedit` или `~/.local/state/vrn-agent/coedit`) под `flock`. Если разработчик вручную отредактировал файл на диске, следующий `pre_tool` на этот путь блокируется с описанием конфликта.
- **`TrajectoryTracker` (`internal/hook/diagnostics.go`):** ведёт скользящее окно из последних 32 событий сессии (в `~/.local/state/vrn-agent/trajectory`). При ≥ 4 последовательных правках одного файла инжектирует диагностику `edit-thrashing`, при ≥ 3 последовательных отказах `pre_tool` — `denied-loop`.
- **Taint tracking (`internal/security/taint.go`, [ADR-0011](../adr/ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md)):** чтение данных уровня `untrusted_external` (или неизвестного уровня) переводит `work_run` в состояние `tainted`. Пока запуск не подтверждён оператором (`endorse_run`), `ClassifyAction` допускает только явный allowlist read-only операций; любые side-effect действия (`check-write`, `submit`, `publish`, `merge`, `write`) отклоняются.

## 4. Серверная граница `ResolvePrincipal`, карантин и `Graph Firewall` (`ADR-0013`, `ADR-0014`)

Поверх контура хуков `vrn-desk` и Sliding Desk обеспечивают сквозную изоляцию внешних и AI-сигналов:

- **`ResolvePrincipal` и fail-closed `--mode=remote` (`internal/desk/auth/principal.go`, `internal/desk/routes/acl_rules.go`, `internal/desk/routes/security.go`, [ADR-0050](../adr/ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md), [API и MCP](api-and-mcp.md)):** fail-closed классификация каждого HTTP-запроса на `operator` (в `--mode=local` — cookie `vrn_operator_session` или `Authorization: Bearer` с `$DATA_DIR/operator.token`; в `--mode=remote` — OIDC/OAuth2 сессия или scoped PAT с проектным RBAC), `connector` (`$DATA_DIR/connector.token` для `POST /api/ingest` или scoped токен `signals:connection:<connection_id>` для `POST /api/signals`, [ADR-0054](../adr/ADR-0054-external-signals-shared-context-and-pluggable-memory.md)), `agent` (`X-VRN-Actor: agent` + `X-VRN-Desk: 1`, scoped agent-токен или `/mcp`, а для внешнего чтения результатов — `external_consumer` по [ADR-0055](../adr/ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md)) и `unknown` (`403 Forbidden`). Клиентские декларации роли никогда не повышают привилегии; поверх субъекта действует deny-by-default реестр `RouteRegistry` (`internal/desk/routes/registry.go`) и `http.CrossOriginProtection`.
- **Ортогональные оси автономности, обязательный `A0` и *No Human Surveillance* ([ADR-0046](../adr/ADR-0046-orthogonal-autonomy-axes.md), [ADR-0048](../adr/ADR-0048-agent-first-observability-and-no-human-surveillance.md)):** политика автономности разделяет этап (`auto_stage`), потолок риска (`max_auto_risk`) и параметры смены (`merge_target_mode`, `hedwig_policy`, `lease_until`) при совместимом маппинге `control_level` (`a0|a1|a2|a3|a4`, по умолчанию `a0`), а все маршруты `/api/coordinator/autonomy*` и `/api/coordinator/chief/*` строго `operator-only` (`403` для агентов; машинные проверки `A0` всегда обязательны и не отключаются). При выполнении карточек `gate_decision` сервер всегда запускает `EvaluateControlGate` / `EvaluateAutonomyGateWithHedwig` и агент-ориентированный страж `EvaluateAgentReliabilityGuard` (`internal/desk/coord/hedwig.go`) строго по объективным сбоям агента и кода без слежки за человеком. На `a0..a2` гейт `A3` остаётся за оператором, а делегируется только при явном выборе `a3` или `a4` (`a4` дополнительно включает локальное слияние `A4` с окном вето и обратимым откатом в 1 клик). Каждая делегированная операция фиксируется в `autonomy_audit_log` с отменой в 1 клик.
- **Карантин входящих, проекции и транзакции (`internal/desk/orchestration/intake/ingest.go`, `internal/desk/knowledge/signal_v1_http.go`, `internal/desk/projection/state_projection.go`, `internal/desk/knowledge/claims_state.go`, `internal/desk/core/`, `internal/desk/transaction/`):** `POST /api/ingest` очищает невидимый Unicode (`StripIngressUnicode`), редактирует секреты до записи `sanitized_blob_sha256` в `desk_blobs` и не привязывает письмо к задаче автоматически; `POST /api/signals` изолирует внешние сигналы `Signal v1` по проекту и подключению. Проекция `filterStateForAgent` исключает `private`-письма и маскирует тело публичных `untrusted`-писем (`body_redacted: true`), а `claim_state` вычисляется отдельно для каждого субъекта.
- **Гигиена встроенного RAG и каноническая валидация URI (`internal/rag`, `internal/rag/search_types.go`, `internal/vernieruri`, [ADR-0026](../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md), [ADR-0057](../adr/ADR-0057-canonical-vernier-uri-and-resource-addressing.md)):** поисковые запросы проверяются на секреты (`gitleaks/v8`) и длину/NUL-байты (`ValidateQuery`), канонические URI `vernier://` v3 (с обратной совместимостью dual-accept для legacy `viking://`) проходят строгую проверку против path traversal и percent-encoding обходов (`ValidateResourceURI`, `internal/vernieruri`), а мутации источников и загрузка локальных моделей (`/api/rag/sources`, `/api/rag/reindex`, `/api/rag/models/pull`) доступны только оператору.
- **Write-time `Gatekeeper`, `LoopDetector` и read-only MCP в ACP (`internal/coordinator/acp/gatekeeper.go`, `protocol.go`, `runner_acp.go`, [ADR-0042](../adr/ADR-0042-acp-wave2-client-gatekeeper.md)):** при запуске раннеров в ACP-режиме (`ParserACP`) клиентский `Gatekeeper` перехватывает каждый запрос разрешений (`EvaluatePermission`) fail-closed: сверяет пути записи с `AllowedPaths` внутри `WorktreeRoot`, защищает `.git` и `openspec/specs`, блокирует shell-мутации (`DenyShellWrites: true`, разрешая только read-only конвейеры без редиректов/подстановок) и ведёт журнал `AuditLog`. Встроенный `LoopDetector` (окно `DefaultLoopWindow = 12`, порог `DefaultMaxIdenticalCalls = 3`) отклоняет зацикленные вызовы и повторяющиеся отказы (`ReasonLoopDetected`); для офлайн-анализа повторяющихся паттернов в логах провайдеров и `EpisodeTrace` используется `go run ./scripts/loopmine` (см. [`loop-miner.md`](loop-miner.md)). Передаваемые в `session/new` MCP-серверы проходят `ValidateReadOnlyMCPServers`: допускаются только read-only scopes, loopback-адреса и allowlist переменных окружения; исходящая публикация через `sdd_publish_action` требует сохранённого прямого подтверждения человека с привязкой к `payload_digest` ([ADR-0055](../adr/ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md)).
- **Замороженные проверки `holdout`/`canary` и `ProtectedPaths` (`internal/desk/mergepolicy/holdout.go`, [ADR-0044](../adr/ADR-0044-openspec-invariants-and-holdout-checks.md)):** проверки с `holdout: true` или `canary: true` всегда включаются в набор A4 (`SelectChecksWithHoldouts`), а `ValidateHoldoutIntegrity` / `ValidateNamedHoldoutIntegrity` fail-closed отклоняют слияние при любой модификации путей из `protected_paths`.
- **`Graph Firewall` (`web/src/lib/reality-graph.ts`, [Web UI](web-ui.md)):** в едином графе реальности ([ADR-0014](../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)) 2-hop мосты **никогда** не проходят через узлы с `integrity = "untrusted"` или рёбра уровня `inferred` (`mentions`, `suggested_for`). Подробнее см. [`SECURITY.md`](../../SECURITY.md).

## 5. AST-защита тестов (`vrn agent test-guard`)

Реализована в `internal/gitcheck/testguard*.go` и поддерживает **Go** (`go/ast`), **TypeScript / TSX / JavaScript** и **Python** (парсер `github.com/odvcencio/gotreesitter`):

```sh
# Сравнить текущее рабочее дерево с веткой main
vrn agent test-guard -base main -worktree

# Сравнить два коммита
vrn agent test-guard -base <base-sha> -head <head-sha>
```

Проверяемые классы нарушений (`TestWeakeningKind`):
- **`test_deleted`** — удалена существующая тестовая функция / кейс;
- **`test_skipped`** — добавлен пропуск теста (`t.Skip*` в Go, `.skip` / `xit` / `xtest` в TS/JS, `pytest.mark.skip` / `unittest.skip` в Python);
- **`assertions_reduced`** — число проверок в тесте упало до `0` или сократилось в 2 и более раза (`after * 2 <= before`);
- **Античитинг продакшен-диффов (`AnalyzeProdDiff` в `internal/gitcheck/testguard/prod_diff.go`, [ADR-0033](../adr/ADR-0033-a0-oracle-and-escape-hatch.md)):** инспектирует добавленные строки продакшен-файлов (Go, TS/JS, Python, Java) на вызовы принудительного выхода (`prod_exit_call`: `os.Exit`, `process.exit`, `System.exit`), ветвления под тестовое окружение и импорты тестовых фреймворков (`prod_test_env_check`: `VITEST`, `JEST_WORKER_ID`, `BUN_TEST`, `PYTEST_CURRENT_TEST`, `testing`) и хардкод длинных строковых литералов из тестов (`prod_literal_overlap`).

Все чтения из рабочего дерева выполняются через `os.OpenRoot` и `O_NOFOLLOW` с запретом символических ссылок и вложенных `.git`. При нарушениях отчёт содержит детерминированный SHA-256 `digest` и структурированный блок `remediation`.

## 6. Аудит секретов, Unicode и prompt-injection (`internal/security`)

Команда `vrn agent audit <paths...>` (и серверные проверки в `vrn-desk` и `vrn hook`) использует общий пакет `internal/security`:

- **Детектор секретов (`detector.go`):** единый `gitleaks/v8` с потокобезопасной инициализацией. В отчётах и логах сырые секреты всегда заменены на `[REDACTED:<rule_id>]`.
- **Аудит текста и файлов (`audit.go`, `audit_path.go`, `audit_markdown.go`, лимит 2 MiB на файл):**
  - `unicode-bidi` (`high`): невидимые символы управления направлением текста (`U+202A..U+202E`, `U+2066..U+2069`, `U+200E`, `U+200F`, `U+061C` — атаки класса Trojan Source);
  - `unicode-tag` (`high`): блок невидимых Unicode Tags (`U+E0000..U+E007F`);
  - `unicode-zero-width` (`medium`): скрытые символы нулевой ширины (`U+200B..U+200D`, `U+2060`, не-начальный BOM `U+FEFF`);
  - `prompt-injection` (`high`): директивы переопределения системных инструкций (EN/RU), `curl|wget ... | sh`, паттерны эксфильтрации `.env`/`~/.ssh` и скрытые инъекции внутри HTML-комментариев `<!-- ... -->`.
  - В обычной Markdown-документации (вне fenced- и отступных блоков кода, HTML-комментариев и файлов инструкций агента `*SKILL.md`) описания самого правила `prompt-injection` с короткими каноническими сигнатурами в inline-коде отделяются от исполняемых инструкций; любые неэкранированные директивы, составные полезные нагрузки, реальные URL/команды и опасные инструкции в блоках кода по-прежнему дают `high`.

## 7. Изолированный read-only Evaluator (`vrn agent evaluate`) и проверки 3-way слияния

Пакет `internal/eval` реализует независимую проверку по [ADR-0008](../adr/ADR-0008-isolated-eval-pbt-and-retrace.md):

```sh
vrn agent evaluate -ref HEAD -cmd "go test -race ./internal/..." -cmd "vrn agent spec validate"
```

1. Резолвит `-ref` в точные `commit_sha` и `tree_sha` (`git rev-parse --verify`).
2. Создаёт временный detached worktree `git worktree add --detach` с изолированным Git-окружением (`core.hooksPath=/dev/null`, `GIT_CONFIG_GLOBAL=/dev/null`, удаляются `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, `GIT_COMMON_DIR`, `GIT_OBJECT_DIRECTORY`).
3. Последовательно запускает команды с таймаутом (по умолчанию 2 минуты) и ограниченным кольцевым буфером вывода (`MaxOutputBytes = 8 KiB`).
4. Проверяет read-only инвариант: `git status --porcelain --untracked-files=all` должен быть пуст, а `HEAD^{tree}` — равен исходному `tree_sha`. При любой мутации `dirty_after_eval: true` и `passed: false`.
5. Подсчитывает канонический `evidence_sha256` и гарантированно удаляет временный worktree в `defer`.
6. **Fail-closed diff-scoped мутационный гейт (`-mutate`, `internal/eval/mutation.go`, [ADR-0036](../adr/ADR-0036-diff-scoped-mutation-gate.md)):** опционально (`-mutate [-mutate-base REF] [-mutate-max 16] [-mutate-min-score 0]`) генерирует до `-mutate-max` детерминированных AST-мутантов (`rel_op`, `bool_op`, `bool_lit`, `boundary`) строго по изменённым Go-строкам относительно `-mutate-base` и прогоняет на каждом мутанте переданные `-cmd` с ограниченным per-mutant таймаутом и гарантированным восстановлением файла. Если часть мутантов пропущена, превысила таймаут или все мутанты упали со сбоем сборки/окружения (`incomplete: true`), либо `mutation_score < -mutate-min-score`, гейт fail-closed выставляет `passed: false`.

Локальная политика обязательных команд проверки для трёхстороннего слияния на стороне оператора описана в [`merge-checks.md`](merge-checks.md).
