# Верификация, доказательства и безопасность

## Изолированный прогон (`evaluate`)

Команда `evaluate` выполняет read-only проверки коммита в чистом detached Git worktree, гарантируя воспроизводимость:

```text
vrn agent evaluate [-ref HEAD] [-dir DIR] [-timeout 2m] [-compare-base [-base BASE]] [-mutate [-mutate-base REF] [-mutate-max 16] [-mutate-min-score 0]] [-scenario "<EXACT_CHECK>"] -cmd "<cmd>" [-cmd ...]
vrn agent evaluate -base BASE [-ref HEAD] [-dir DIR] [-timeout 2m] -pkg PKG -test TEST [-runner go|bun|junit] [-cmd "<cmd>"] [-scenario "<EXACT_CHECK>"]
```

При вызове из привязанного worktree с активным запуском на `HEAD` успешный прогон (`passed: true`, `dirty_after_eval: false`; в регрессионном режиме также `verdict: "confirmed"`) автоматически отправляет `POST /api/check-outcome` (`source=evaluate`, `sha`, `tree_sha`, `checks`) в `vrn-desk`.

Ключевые поля JSON-отчёта `evaluate`:
- `commit_sha` и `tree_sha` (или `base`/`head` в регрессии) - полные SHA проверяемого коммита и его Git-дерева;
- `dirty_after_eval` и `dirty_files` - проверка отсутствия побочных правок во время прогона (`dirty_after_eval: true` проваливает проверку);
- `bootstrap` - применённый профиль подготовки зависимостей из `.vernier/policy.yaml` (`copy-node-modules`, `copy-web-node-modules`, `none`);
- `facts` - безопасные наблюдения о запуске (`commands` из allowlist инструментов и `environment` только из имён известных переменных, без значений и сырых аргументов);
- `baseline_compare` (при `-compare-base`) - сравнение кода возврата команды на `BASE` и `HEAD` (`base_sha`, `base_exit_code`, `head_exit_code`, `preexisting_base_failure`, `cached`); провал на `BASE` не отменяет провал `HEAD`;
- `mutation` (при `-mutate`, `ADR-0036`) - diff-scoped AST-мутационный гейт по изменённым строкам Go-файлов относительно `-mutate-base` (по умолчанию `HEAD~1`, до `-mutate-max 16` мутантов классов `rel_op`, `bool_op`, `bool_lit`, `boundary`): `mutants_generated`, `mutants_killed`, `mutants_survived`, `mutation_score`, `incomplete`, `findings`; работает **fail-closed** — при `incomplete: true` (таймаут/пропуск/ошибки сборки) или `mutation_score < -mutate-min-score` выставляет `passed: false`;
- `evidence_sha256` - криптографический дайджест отчёта `evaluate` (связанный с `bootstrap` и `facts_v1`);
- `outcome_recorded` - `true`, если `vrn-desk` зафиксировал прогон для текущего `run` и `tree_sha`;
- `evidence` и `scenario_evidence` - готовые объекты `openspec.ScenarioEvidence` при переданном `-scenario` (**флаг `-scenario` повторяемый**):
  - при **1** `-scenario`: отчёт содержит **и** `.evidence` (массив длины 1), **и** `.scenario_evidence` (объект);
  - при **`>= 2`** `-scenario` в одном вызове: отчёт содержит **только `.evidence` (массив)**, а `.scenario_evidence` опускается (`nil`);
  - формат `report`:
    - для обычного прогона: `eval=passed commit=<sha> tree=<tree_sha> dirty=false checks=<N> evidence_sha256=<hash> facts_v1=<cmds>:<env>:<payload_sha256>`;
    - для регрессии BASE vs HEAD: `regression=confirmed test=<test_id> test_sha256=<hash> base=<base_sha>(tree:<base_tree>,assertion_failed) head=<head_sha>(tree:<head_tree>,passed) overlay=<bool> evidence_sha256=<hash> facts_v1=<cmds>:<env>:<payload_sha256>`.

> **Важно**: корневой JSON-вывод `evaluate` - это **не** формат `submit -evidence`. Для `submit -evidence -` нужно передать JSON-массив `.evidence` (или `[.scenario_evidence]` для одиночного прогона).

### Сравнение BASE и HEAD (`-compare-base` и регрессия `go` / `bun` / `junit`)

1. **Обычное сравнение команд (`-compare-base`)**:
   ```sh
   vrn agent evaluate -ref HEAD -compare-base -base main -cmd "bun test ./web/test/stream-contracts.test.ts"
   ```
   Возвращает `baseline_compare` с `base_exit_code`, `head_exit_code` и `preexisting_base_failure` (с TTL-кэшем по `(repo, base_sha, cmd)`), но не превращает упавший `HEAD` в `passed: true`.

2. **Регрессия одного именованного теста (Go, Bun, JUnit XML)**:
   ```sh
   # Go (по умолчанию, без -cmd):
   vrn agent evaluate -base "$BASE" -ref HEAD -pkg ./internal/calc -test TestRegressionCase -scenario "<EXACT_CHECK>"

   # Bun (TS/JS, без -cmd; -pkg - путь к файлу теста, -test - группы describe и имя кейса через пробел):
   vrn agent evaluate -runner bun -base "$BASE" -ref HEAD -pkg src/value.test.ts -test "group value (1)" -scenario "<EXACT_CHECK>"

   # JUnit XML (ровно одна -cmd; получает VRN_TEST_FILE, VRN_TEST_NAME, VRN_JUNIT_XML):
   vrn agent evaluate -runner junit -base "$BASE" -ref HEAD -pkg src/test/ValueTest.java -test "ValueTest#value" \
     -cmd './gradlew test --tests "$VRN_TEST_NAME" && cp build/test-results/test/TEST-ValueTest.xml "$VRN_JUNIT_XML"' \
     -scenario "<EXACT_CHECK>"
   ```
   - `HEAD` и `BASE` запускаются в двух чистых detached worktree; выбранный тестовый файл (или `*_test.go` + `testdata/` для Go) из `HEAD` накладывается на `BASE` (`test_overlay_applied: true`), остальной код `BASE` не меняется.
   - Для `bun` отклоняются тесты с `.failing(` и кейсы с `assertions="0"`. Для `junit` команда обязана записать один валидный JUnit XML в `$VRN_JUNIT_XML` и сохранить код возврата (`0` на проход, `1` на ошибку утверждения).
   - **Границы подтверждения**: вердикт `confirmed` (`passed: true`) выдаётся **только** при чистых деревьях (`dirty_after_eval: false`), точном совпадении одного выполненного теста (без лишних непропущенных кейсов и дубликатов), `assertion_failed` (код `1` + распознанный `<failure type="AssertionError|java.lang.AssertionError|org.opentest4j.AssertionFailedError|junit.framework.AssertionFailedError">` или assertion failure Go) на `BASE` и `passed` (код `0`) на `HEAD`. Два успеха дают `both_passed`; пропуск (`test_skipped`), ошибка сборки (`build_failed`), паника (`base_panic`), таймаут (`timeout`), сбой XML/подготовки (`base_setup_failed`) или правка дерева (`dirty_after_eval`) не подтверждают исправление.

### Наблюдения (`facts_v1`) и подготовка зависимостей (`worktree.bootstrap_cmd`)

- **Наблюдения отдельно от вердикта**: `facts` фиксирует только разрешённые имена инструментов (`go`, `bun`, `node`, `npm`, `pnpm`, `yarn`, `deno`, `java`, `gradle`, `gradlew`, `mvn`, `mvnw`, `python`, `python3`, `pytest`, `cargo`, `make`, `sh`, `bash`, иначе `shell`) и имена переменных из allowlist (`DATABASE_URL`, `PGHOST`, `PGPORT`, `PGDATABASE`, `REDIS_URL`, `DOCKER_HOST`, `MOCK_SERVER_URL`, `MOCK_MODE`) без значений, сырых аргументов и вывода. При сдаче Desk проверяет целостность `facts_v1` и привязку `sha256:<evidence_sha256>` к зарегистрированному прогону для этого `run`, `commit_sha` и `tree_sha`; старые отчёты без `facts_v1` сохраняют обратную совместимость. **Наличие имени переменной окружения не подтверждает обращения к сервису и не меняет вердикт.**
- **Профили подготовки в `.vernier/policy.yaml`**: `worktree.bootstrap_cmd` принимает только имена встроенных профилей (`copy-node-modules`, `copy-web-node-modules`, `none`) и никогда не выполняет произвольную shell-команду из проверяемого коммита. Для регрессии берётся политика `BASE` (обе копии `BASE` и `HEAD` получают изолированные копии `node_modules` в пределах `-timeout`, с очисткой внешних симлинков и удалением копии до проверки `dirty_after_eval`); для обычного прогона берётся зафиксированный `HEAD` основной рабочей копии (при отсутствии настройки сохраняется прежний read-only симлинк `web/node_modules`, а для `bun`-регрессии - fallback на `copy-web-node-modules` при наличии `web/` и `web/node_modules`). Неизвестный профиль, занятый каталог назначения или прерывание останавливают проверку без подтверждения регрессии и без изменения исходного дерева.

## Схема `openspec.ScenarioEvidence` и сборка `-evidence`

> **Критично**: **никогда не сдавай задачу с `-check` без `-evidence`** - иначе часть повиснет в состоянии `checks_due`. Для кодовых частей со статусом `"passed"` поля `sha`, `tree_sha`, `test` и верифицированный `report` из `evaluate` **обязательны** (сервер и CLI проверяют совпадение `sha`, `tree_sha`, `evidence_sha256`, целостность `facts_v1` и наличие зафиксированного `check-outcome`).

Формат `-evidence FILE.json` (или `-evidence -` из stdin; UTF-8 до 64 КиБ; нельзя одновременно читать `-body -` и `-evidence -` из stdin): JSON-массив `[]ScenarioEvidence` или обёртка `{"evidence": [...]}`.

Поля `openspec.ScenarioEvidence`:
- `"scenario"` (string, обязательное, уникальное, <=200 символов) - **точное** имя сценария из `-check` плана;
- `"required"` (bool) - обязательность проверки (сверяется с планом);
- `"status"` (string, обязательное) - `"passed"`, `"failed"`, `"skipped"` или `"missing"`;
- `"test"` (string) - идентификатор выполненной проверки: для обычного `evaluate` безопасная сводка инструментов из `facts` (например, `"go"`, `"bun"`, без сырых аргументов), для регрессии - `test_id` (например, `"bun:src/value.test.ts#group value (1)"` или `"junit:src/test/ValueTest.java#ValueTest#value"`); обязателен при `"status": "passed"` (декларативный `c4_test` не засчитывается);
- `"sha"` (string) - полный 40-символьный SHA коммита (обязателен для кодовой части при `"passed"`, совпадает с `-sha`);
- `"tree_sha"` (string) - полный 40-символьный SHA Git-дерева коммита (обязателен для кодовой части при `"passed"`; берётся из `.scenario_evidence` команды `evaluate`);
- `"report"` (string, <=4000 символов) - верифицированный отчёт `eval=passed ...` или `regression=confirmed ...` из `.scenario_evidence`;
- опциональные поля OpenSpec: `capability`, `requirement`, `requirement_version`, `c4_test`.

Пример элемента `.scenario_evidence`, генерируемого `vrn agent evaluate -ref HEAD -scenario ...`:

```json
{
  "scenario": "Точное имя сценария из -check плана",
  "required": true,
  "status": "passed",
  "test": "go",
  "sha": "<40-символьный commit_sha>",
  "tree_sha": "<40-символьный tree_sha>",
  "report": "eval=passed commit=<sha> tree=<tree_sha> dirty=false checks=1 evidence_sha256=<hash> facts_v1=go::<payload_sha256>"
}
```

Безопасная сборка массива `.evidence` **без записи в `/tmp/`** (в `implement`-фазе `PreToolUse` блокирует выход за границу workspace, включая `/tmp/`; в `zsh` **никогда не используй `echo "$EV"`**, используй `printf '%s\n'`):

```sh
# 1) Один или несколько сценариев на один набор -cmd (прямой пайп):
vrn agent evaluate -ref HEAD -scenario "<CHECK_1>" -scenario "<CHECK_2>" -cmd "<cmd>" \
  | jq -ce 'select(.passed and .outcome_recorded) | .evidence' \
  | vrn agent submit VRN-N -rev "$REV" -part R1 -run "$RUN" -sha "$(git rev-parse HEAD)" -evidence - -body "..."

# 2) Объединение нескольких отдельных evaluate-прогонов в памяти (implement-фаза):
EV1=$(vrn agent evaluate -ref HEAD -scenario "<CHECK_1>" -cmd "<cmd1>" | jq -ce 'select(.passed and .outcome_recorded) | .evidence // [.scenario_evidence]') &&
EV2=$(vrn agent evaluate -ref HEAD -scenario "<CHECK_2>" -cmd "<cmd2>" | jq -ce 'select(.passed and .outcome_recorded) | .evidence // [.scenario_evidence]') &&
REV=$(vrn agent show -compact VRN-N | jq -r '.rev') &&
printf '%s\n%s\n' "$EV1" "$EV2" | jq -cs 'add' \
  | vrn agent submit VRN-N -rev "$REV" -part R1 -run "$RUN" -sha "$(git rev-parse HEAD)" -evidence - -body "..."
```

## Stop-gate, `.vrn/checks.json`, `PolicyLease`, Co-edit и Trajectory Diagnostics

- **`.vrn/checks.json` и `Stop-gate` (`internal/hook/stopgate.go`):**
  - Строгий JSON (`DisallowUnknownFields`, <=256 KiB, без симлинков). Поля проверки: `id` (`^[a-z0-9][a-z0-9._-]{0,63}$`; зарезервированы `arch_check`, `config_invalid`), `argv` (прямой запуск без shell), `dir`, `timeout_sec` (default `120`, max `600`), `required` (default `true`), `when_changed` (glob-шаблоны, например `["**/*.go", "go.mod", "go.sum"]`).
  - `when_changed` сверяется с `git status --porcelain=v1 -z -uall`; при отсутствии совпадений проверка помечается `skipped: true, passed: true`.
  - Если сессия «чистая» (`SkipCleanSession`: нет привязки, фаза `spec`/`review`, или `WriteOps == 0 && FilesWritten == 0` при чистом `git status`), Stop-gate пропускается; после любых правок обязательно запускаются подходящие проверки `.vrn/checks.json` и `arch_check` (OpenSpec C4 + Reflexion).
  - Stop-gate обязан зафиксировать `POST /api/check-outcome` (`source: "stop_gate"`, `tree_sha`) в `vrn-desk` (при недоступном Desk — fail-closed) и **блокирует завершение хода** при открытых `task_attention` (`waiting_worker` -> закрой через `vrn agent attention resolve`) или `config_invalid`.
- **`PolicyLease` (`45s/60s`, `ADR-0053`, `ADR-0062`):** подписанная HMAC-SHA256 аренда (`DefaultPolicyLeaseTTL = 45s`, `MaxPolicyLeaseTTL = 60s`), кэшируемая в `$XDG_STATE_HOME/vrn-agent/hook-leases/`. Инвалидируется по структурному `lease_fingerprint` (`hold_active`, `taint_blocked`, `critical_status`, `allowed_paths`, `phase`, `plan_version`, `run_inactive`) и по SSE `policy_lease_invalidated`; при `hold_active` или `taint_blocked` никогда не кэшируется.
- **Co-edit detection (`CoEditTracker`):** отслеживает SHA-256 записанных агентом файлов вне Git. При ручной правке человека `PreToolUse` блокирует запись (`coedit_conflict`); для снятия конфликта перечитай файл явным read-инструментом (`AcknowledgeReads`).
- **Trajectory Diagnostics (`TrajectoryTracker`):** выдаёт `RotWarning` при `edit-thrashing` (`>= 4` правок одного файла подряд), `denied-loop` (`>= 3` отказов `pre_tool` подряд), `edit-fail-loop` (`>= 2` циклов правка -> падение тестов) и учитывает `blind_edits`.
- **Ловушки `PreToolUse` по фазам:**
  - Read-only (`spec`/`review`/unbound `main`/`hold_active=true`/`VRN_COORDINATOR_ROLE=chief`): разрешены `vrn`, `./bin/vrn` или абсолютный путь (запрещён `../../bin/vrn`), запрещены bare `VAR=$(...)`, `>`, `mktemp`, динамические `$CMD`; для `git worktree add` допустим только standalone-вызов в `.worktrees/<name>`.
  - `implement`: запрещена запись вне `boundRoot` (включая `/tmp/` и `../`), мутация защищённых контрактов (`openspec/**`, `docs/adr/**`) без включения в `-path`, и opaque mutators (`python3 -c`, `node -e`, `awk`, `sed -f`, `git apply`, `patch`) со скрытыми путями.

## Плагины (`ADR-0064`), `ToolsBridge` и конфигурация (`ADR-0065`)

- **Операторские границы (`403` для агентов):** `/api/plugins`, `/api/plugins/*`, `/api/config/effective`, а также CLI-команды `vrn plugin`, `vrn rag`, `vrn config`, `vrn doctor`, `vrn login`, `vrn logout`.
- **Агентский шлюз `ToolsBridge` (`/api/agent/plugins/{id}/{tools,tools/call,sources,sources/fetch}`):**
  - Предоставляет агентам возможности `tools.provide` и `source.provide` доверенных out-of-process плагинов (`Manifest v1`, NDJSON JSON-RPC 2.0 over stdio, `FileRef`, секреты строго через `fd:3` AEAD).
  - Схемы инструментов защищены `tool_schema_sha256` pinning (`paused_drift` fail-closed); write-инструменты требуют `bound_approval_digest` (`human_direct`).
  - Все ответы `ToolsBridge` жёстко маркируются 2D IFC (`integrity: untrusted_external`, `prompt_surface: dynamic_tail_only`, `INV-002`).
- **Дополнительные агентские команды проверки:** `vrn agent merge-checks list [-repo KEY]` (список A4-проверок слияния), `vrn agent artifact attach` (прикрепление скриншотов и логов).

## Тихие прогоны тестов и цепочка проверок

- Запускай тестовый раннер репозитория (из `AGENTS.md` / `.vernier/policy.yaml`) в компактном режиме без подробного лога на проход; verbose-флаги включай только точечно на упавший тест.
- Объединяй статические стражи перед `evaluate` в одну команду через `&&` (при изменениях в `docs/adr/` или `openspec/` включай `vrn agent spec validate` для проверки `adr_mediation` и отсутствия `adr.missing-path`):
  ```text
  vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base <base> && vrn agent test-guard -worktree
  ```

## Принцип `A0-as-Oracle` и протокол Escape Hatch (`ADR-0033`)

- **A0-as-Oracle, LLM-as-Advisor**: детерминированные проверки A0 (`evaluate` по `tree_sha`, `test-guard`, `spec validate`, `arch check -reflexion -strict`, `arch check -erosion`) всегда остаются конечным арбитром. LLM-исполнитель, субагент и Координатор выступают советниками и никогда не подменяют, не переопределяют и не компенсируют провал A0 текстовым саморевью (даже при `control_level = a3 | a4`).
- **Обязательный blameless Escape Hatch (`spec_test_conflict`)**: если спецификация OpenSpec, существующий тест и требование задачи противоречат друг другу:
  1. Запрещено изменять, удалять или ослаблять тест ради «зелёного» прогона либо вставлять обходы под тестовые входы.
  2. Немедленно останови правки и эскалируй конфликт с вариантами разрешения:
     ```text
     vrn agent ask VRN-N -rev N -reason spec_test_conflict -title "..." -body "..." -option "..." -option "..."
     ```
  3. При системном или повторяющемся противоречии дополнительно зафиксируй его без штрафа через `vrn agent friction VRN-N -category spec_test_conflict -summary "..."`.

## Защита тестов, инварианты `INV-*`, `holdout` и локальный аудит

- `test-guard [-base SHA] [-head SHA | -worktree] [-dir PATH]` — проверяет, что изменения не ослабляют тесты (`test_deleted`, `test_skipped`, `assertions_reduced`) и не содержат античитинг-обходов в продакшен-диффах (`AnalyzeProdDiff` по `ADR-0033`: `prod_exit_call`, `prod_test_env_check`, `prod_literal_overlap`). Перед сдачей прогони `test-guard -base <branch-base> -head HEAD` (или `-worktree`); **если `main` ушёл вперёд с несвязанными тестами, передавай в `-base` именно базовый SHA ветки**, а не `main`.
- **Инварианты OpenSpec (`INV-*`, `ADR-0044`)**: `vrn agent spec validate` проверяет блоки `### Invariant: INV-NNN <title>` (`ValidateCatalogInvariants`: уникальность ID, наличие `- Test:` / `- Property:` / `- Verification:` и существование путей, в каталоге Vernier — `invariants: 16`, `INV-001..INV-016`).
- **Замороженные проверки `holdout`/`canary` и `ProtectedPaths` (`ADR-0044`)**: в политике слияния `SelectChecksWithHoldouts` всегда включает проверки с `holdout: true` или `canary: true`, а `ValidateHoldoutIntegrity` / `ValidateNamedHoldoutIntegrity` fail-closed блокируют A4-слияние при модификации путей из `protected_paths`.
- `audit [-dir DIR] [-warn-only] [path...]` — локальный сканер скрытого Unicode (bidi/zero-width), паттернов prompt-injection и утечек секретов/токенов. При `HighCount > 0` возвращает ошибку (без `-warn-only`).

## Контракт `remediation`

Диагностические сенсоры (`arch check`, `test-guard`, `evaluate`, `doctor`) при ошибке возвращают объект `remediation` (`code`, `summary`, `next_cmd`, `hint`).
- Читай `remediation.next_cmd` и выполняй предложенный точечный шаг вместо повторных попыток вслепую.
- При повторных отказах (`PreToolUse` / edit-thrashing) остановись, проверь `next VRN-N` и пересмотри подход.

## Границы актора `X-VRN-Actor`, шкала гейтов `A0–A4` и зоны контекста

- **Разделение шкал (`ADR-0029`)**: гейты участия — `A0–A4` (`A0` проверка Git, `A1` уточнение, `A2` предложение/план/приёмка, `A3` критическое изменение — операторский при `a0–a2`, делегируется Координатору при явном выборе оператором `control_level = a3 | a4` и 100% зелёных проверках `A0`, при этом изменение самого `control_level` остаётся строго операторским (`403` для агентов), `A4` слияние с 15-секундным окном вето / Undo при `control_level=a4`); шкала `L0/L1/L2` применяется исключительно к глубине контекста `--tier`.
- `vrn agent` всегда отправляет заголовок `X-VRN-Actor: agent`.
- Сервер `vrn-desk` отвечает `403 Forbidden` на агентские запросы:
  - решения A1–A4, изменение `control_level` (`PUT /api/coordinator/autonomy`), `POST /api/coordinator/autonomy/override`, приёмка, возврат, слияние Git, закрытие задач (`close_task`);
  - операторский `vrn pair` (`POST /api/pair/start|finish|abort`);
  - управление плагинами (`/api/plugins`, `/api/plugins/*`) и эффективной конфигурацией (`/api/config/effective`);
  - чтение приватной зоны (`/api/zones?zone=private`);
  - запись в подтверждённую зону (`confirmed`);
  - снятие снимков синхронизации (`/api/sync/snapshot`).
- **Модель зон контекста**:
  - `private` — личные заметки и приватные письма человека; скрыты от агента.
  - `confirmed` — утверждённые человеком решения и факты; доступны агенту только на чтение.
  - `derived` — рабочие материалы, черновики и промежуточные наблюдения.

## Режим `taint_run`, хуки `agy`/Git, `EvaluatePreToolPolicy` и периметр harness

- **Нативные хуки Antigravity (`agy`) и fail-closed на `main`**: `.agents/hooks.json` использует protojson-формат `"vernier"` (`SessionStart`, `PreInvocation`, `PreToolUse`, `PostToolUse`, `Stop`), а `vrn init --git-hooks` устанавливает `.git/hooks/{pre-commit,pre-push}` (`HarnessGit`). На `main`/`master` без активного `work_run` `PreToolUse` разрешает только чтение и безопасный bootstrap `git worktree add`, а мутации в `main` блокирует (`deny`, или `ask` при операторском `VRN_HOOK_UNBOUND_MAIN=ask`).
- Хук `pre_tool` применяет `EvaluatePreToolPolicy` и сверяет привязку/taint через `GET /api/hook/binding` (в worktree при потере связи с Desk действует fail-closed запрет).
- При нарушении границ запуск помечается `taint_run`: побочные эффекты (`check-write`, `submit`, `handoff`, `wave spawn`) отклоняются ошибкой `ErrTaintBlocked` (HTTP `403`). Метка taint **липко переносится** через `stop`, `start`, `handoff` и линию `wave` (`lineage-scoped`) до операторского `endorse_run`.
- При `taint_run` немедленно останови изменения, зафиксируй причину через `progress` и передай контроль оператору.
- Эпистемические утверждения (`claims`): `draft_link` и свидетельства с `integrity != "trusted"` не переводят утверждение в `verified`, а удаление исходного файла в Git переводит наблюдение в `stale_input`.
- Запрещено читать или менять `operator.token`, `connector.token`, `.agents/hooks.json`, `.codex/hooks.json`, `.git/hooks/*`, `~/.codex/rules/vrn.rules`, `.vernier/prompts` и установленные файлы навыка `vernier`, передавать `VRN_ALLOW_DIRECT_MAIN` / `VRN_HOOK_UNBOUND_MAIN` / `VRN_COORDINATOR_ROLE`, а также вызывать операторские команды (`vrn setup`, `vrn init`, `vrn pair`, `vrn close`, `vrn backup`, `vrn worktree prune`, `vrn desk`, `vrn demo`, `vrn open`, `vrn status`, `vrn hook`, `vrn plugin`, `vrn rag`, `vrn config`, `vrn doctor`, `vrn login`, `vrn logout`).
