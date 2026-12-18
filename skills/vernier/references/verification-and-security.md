# Верификация, доказательства и безопасность

## Изолированный прогон (`evaluate`)

Команда `evaluate` выполняет read-only проверки коммита в чистом detached Git worktree, гарантируя воспроизводимость:

```text
vrn agent evaluate [-ref HEAD] [-dir DIR] [-timeout 2m] [-scenario "<EXACT_CHECK>"] -cmd "<cmd>" [-cmd ...]
vrn agent evaluate -base BASE [-ref HEAD] [-dir DIR] [-timeout 2m] -pkg PKG -test TEST [-scenario "<EXACT_CHECK>"]
```

При вызове из привязанного worktree с активным запуском на `HEAD` успешный прогон (`passed: true`, `dirty_after_eval: false`) автоматически отправляет `POST /api/check-outcome` (`source=evaluate`, `sha`, `tree_sha`, `checks`) в `vrn-desk`.

Ключевые поля JSON-отчёта `evaluate`:
- `commit_sha` и `tree_sha` — полные SHA проверяемого коммита и его Git-дерева;
- `dirty_after_eval` и `dirty_files` — проверка отсутствия побочных правок во время прогона (`dirty_after_eval: true` проваливает проверку);
- `evidence_sha256` — криптографический дайджест отчёта `evaluate`;
- `outcome_recorded` — `true`, если `vrn-desk` зафиксировал прогон для текущего `run` и `tree_sha`;
- `scenario_evidence` — готовый объект `openspec.ScenarioEvidence` (при переданном `-scenario`), содержащий точный `sha`, `tree_sha` и верифицированный формат `report`:
  `eval=passed commit=<sha> tree=<tree_sha> dirty=false checks=<N> evidence_sha256=<hash>`.

> **Важно**: корневой JSON-вывод `evaluate` — это **не** формат `submit -evidence`. Для `submit -evidence` нужно извлечь поле `.scenario_evidence` каждого прогона в JSON-массив.

## Схема `openspec.ScenarioEvidence` и сборка `-evidence`

> **Критично**: **никогда не сдавай задачу с `-check` без `-evidence`** — иначе часть повиснет в состоянии `checks_due`. Для кодовых частей со статусом `"passed"` поля `sha`, `tree_sha`, `test` и верифицированный `report` из `evaluate` **обязательны** (сервер и CLI проверяют совпадение `sha`, `tree_sha`, `evidence_sha256` и наличие зафиксированного `check-outcome`).

Формат `-evidence FILE.json` (или `-evidence -` из stdin; UTF-8 до 64 КиБ; нельзя одновременно читать `-body -` и `-evidence -` из stdin): JSON-массив `[]ScenarioEvidence` или обёртка `{"evidence": [...]}`.

Поля `openspec.ScenarioEvidence`:
- `"scenario"` (string, обязательное, уникальное, ≤200 символов) — **точное** имя сценария из `-check` плана;
- `"required"` (bool) — обязательность проверки (сверяется с планом);
- `"status"` (string, обязательное) — `"passed"`, `"failed"`, `"skipped"` или `"missing"`;
- `"test"` (string) — фактически выполненная команда теста (обязателен при `"status": "passed"`; декларативный `c4_test` не засчитывается);
- `"sha"` (string) — полный 40-символьный SHA коммита (обязателен для кодовой части при `"passed"`, совпадает с `-sha`);
- `"tree_sha"` (string) — полный 40-символьный SHA Git-дерева коммита (обязателен для кодовой части при `"passed"`; берётся из `.scenario_evidence` команды `evaluate`);
- `"report"` (string, ≤4000 символов) — верифицированный отчёт `eval=passed commit=... tree=... dirty=false checks=... evidence_sha256=...` из `.scenario_evidence`;
- опциональные поля OpenSpec: `capability`, `requirement`, `requirement_version`, `c4_test`.

Пример элемента `.scenario_evidence`, генерируемого `vrn agent evaluate -ref HEAD -scenario ...`:

```json
{
  "scenario": "Точное имя сценария из -check плана",
  "required": true,
  "status": "passed",
  "test": "<выполненная команда -cmd>",
  "sha": "<40-символьный commit_sha>",
  "tree_sha": "<40-символьный tree_sha>",
  "report": "eval=passed commit=<sha> tree=<tree_sha> dirty=false checks=1 evidence_sha256=<hash>"
}
```

Безопасная сборка массива `.scenario_evidence` через временные файлы (в `zsh` **не используй `echo "$EV"`** — встроенный `echo` портит escape-последовательности в JSON; используй `python3`/`jq` и `printf '%s'`):

```sh
vrn agent evaluate -ref HEAD -scenario "<CHECK_1>" -cmd "<cmd1>" > /tmp/ev1.json
vrn agent evaluate -ref HEAD -scenario "<CHECK_2>" -cmd "<cmd2>" > /tmp/ev2.json
EV_JSON=$(python3 -c 'import json,sys; print(json.dumps([json.load(open(p))["scenario_evidence"] for p in sys.argv[1:]], ensure_ascii=False))' /tmp/ev1.json /tmp/ev2.json)
# альтернатива с jq: EV_JSON=$(jq -cs '[.[].scenario_evidence]' /tmp/ev1.json /tmp/ev2.json)
printf '%s' "$EV_JSON" | vrn agent submit VRN-N -rev "$REV" -part R1 -run "$RUN" -sha "$(git rev-parse HEAD)" -evidence - -body "..."
rm -f /tmp/ev1.json /tmp/ev2.json
```

## Тихие прогоны тестов и цепочка проверок

- Запускай тестовый раннер репозитория (из `AGENTS.md` / `.vernier/policy.yaml`) в компактном режиме без подробного лога на проход; verbose-флаги включай только точечно на упавший тест.
- Объединяй статические стражи перед `evaluate` в одну команду через `&&`:
  ```text
  vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base <base> && vrn agent test-guard -worktree
  ```

## Защита тестов и локальный аудит

- `test-guard [-base SHA] [-head SHA | -worktree] [-dir PATH]` — проверяет, что изменения не ослабляют тесты (удаление проверок, skip, ослабление assertions). Перед сдачей прогони `test-guard -base <branch-base> -head HEAD` (или `-worktree`); **если `main` ушёл вперёд с несвязанными тестами, передавай в `-base` именно базовый SHA ветки**, а не `main`.
- `audit [-dir DIR] [-warn-only] [path...]` — локальный сканер скрытого Unicode (bidi/zero-width), паттернов prompt-injection и утечек секретов/токенов. При `HighCount > 0` возвращает ошибку (без `-warn-only`).

## Контракт `remediation`

Диагностические сенсоры (`arch check`, `test-guard`, `evaluate`, `doctor`) при ошибке возвращают объект `remediation` (`code`, `summary`, `next_cmd`, `hint`).
- Читай `remediation.next_cmd` и выполняй предложенный точечный шаг вместо повторных попыток вслепую.
- При повторных отказах (`PreToolUse` / edit-thrashing) остановись, проверь `next VRN-N` и пересмотри подход.

## Границы актора `X-VRN-Actor` и зоны контекста

- `vrn agent` всегда отправляет заголовок `X-VRN-Actor: agent`.
- Сервер `vrn-desk` отвечает `403 Forbidden` на агентские запросы:
  - решения L1–L4, приёмка, возврат, слияние Git, закрытие задач (`close_task`);
  - операторский `vrn pair` (`POST /api/pair/start|finish|abort`);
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
- Запрещено читать или менять `operator.token`, `connector.token`, `.agents/hooks.json`, `.codex/hooks.json`, `.git/hooks/*`, `~/.codex/rules/vrn.rules` и установленные файлы навыка `vernier`, передавать `VRN_ALLOW_DIRECT_MAIN` / `VRN_HOOK_UNBOUND_MAIN`, а также вызывать операторские команды (`vrn setup`, `vrn init`, `vrn pair`, `vrn close`, `vrn backup`, `vrn worktree prune`).
