---
status: proposed
affects_c4: [desk, desk-transaction, desk-shared, model, agent, security, ui-api, ui-desk]
capabilities: [work-review, worktree-git, agent-inbox, desk-workbench, mail]
---

# ADR-0062: Приватные заметки оператора на hunk и структурное обновление lease запуска

> Развивает [ADR-0003](ADR-0003-worktree-boundary.md), [ADR-0006](ADR-0006-hooks-and-cli-split.md), [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md), [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md), [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md), [ADR-0053](ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md) и [ADR-0061](ADR-0061-hunk-provenance-unobserved-diff-and-decision-tree-snapshots.md); дорожная карта Фаз 2–3 согласована с [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md).

## Контекст

На стыке операторского ревью в Sliding Desk и локальной защиты записи агента (`vrn hook` / `PolicyLease`) накопились две структурные проблемы границ:

1. **Отсутствие приватных заметок оператора на hunk до вынесения вердикта.** Таблица `review_diff_comment` (миграция `017_review_diff_comments.sql`) защищена триггером `immutable`, записывается только при `return` / `return_merge` и сразу становится публичной частью контекста задачи, читаемой агентом (`diff_comments`). Оператор (и мейнтейнеры в командном режиме `--mode=remote` по [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md)) не имеет серверного механизма оставить личную или внутреннюю рабочую заметку к конкретному hunk-у, не раскрывая её агенту и не теряя её при смене браузера или следующем `submit`.
2. **Неполнота и грубая инвалидация `PolicyLease` запуска.** По [ADR-0053](ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md) сервер выдаёт короткоживущий HMAC-подписанный `PolicyLease` (`internal/security/policy_lease.go`, TTL `45–60s`) на основе `ReadHookBindings` (`internal/desk/runtime/hook.go`) и SQL-запроса `HookListActiveBindings` (`internal/desk/sql/queries/runs_hooks.sql`). Аудит выявил два пробела:
   - `HookListActiveBindings` не читает состояние критического гейта из представления `critical_gate` (`critical_status`), поэтому `hookBindingPhase(verdict, partState)` может разрешить фазу `implement`, когда для части открыт или возвращён критический вопрос `A3` (`pending`, `returned`, `renew`, `unauthorized`), хотя `Services.CheckWrite` (`internal/desk/transaction/writecheck.go`) отклоняет такую запись через `CheckCritical`.
   - Действительность lease привязана к глобальному `desk_meta.rev` и фиксированному таймеру TTL без структурного отпечатка политики запуска. Активность соседних задач вызывает шумовые перезапросы, тогда как реальный структурный переход (открытие `critical_gate`, смена `allowed_paths`, перевод части в `review`, установка `taint`) должен немедленно переводить lease в недействительное состояние.

## Решение

### 1. Приватная заметка оператора на hunk (`operator_hunk_note`)

Вводится выделенная сущность приватных операторских заметок, строго отделённая от неизменяемой публичной таблицы `review_diff_comment`:

- **Граница конфиденциальности (IFC и RBAC).** В соответствии с [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md) и [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md) заметка всегда имеет класс `confidentiality = 'private'` (`project-human-only` в режиме `remote`: чтение и запись доступны только ролям `admin` и `maintainer`; в `local` — локальному оператору). По [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md) эта же модель поддерживает древовидные командные треды ревью на hunk (внутренняя замена PR-контура дискуссий). Заметки и командные треды **никогда** не выдаются акторам `agent`, `connector`, `viewer` и неаутентифицированным клиентам, полностью исключены из `vrn agent context`, `diff_comments` агента, MCP-поверхности, `EpisodeTrace`, `ClosingNote`, RAG-индекса агента и Read-only Review Subthread (если человек явно не процитировал фрагмент в вопросе). Отказ для неавторизованных ролей не создаёт оракула существования заметок.
- **Якорная привязка к снимкам [ADR-0061](ADR-0061-hunk-provenance-unobserved-diff-and-decision-tree-snapshots.md) и [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md).** Запись `operator_hunk_note` хранит:
  - идентификацию области: `id`, `parent_note_id` (опциональная ссылка внутри приватного треда командного ревью), `task_id`, `part`, `request_id` (и/или `live_snapshot_id` / `tree_sha`), `repo`;
  - контентный якорь: `file_path`, `blob_oid` (полный 40-символьный OID файла из `review_request_git_snapshot`, чекпойнтного `run_live_snapshot` или O(1) `run_write_blob_snapshot`), `hunk_header`, `hunk_fingerprint` (SHA-256 нормализованного контекста hunk), `line_key`;
  - содержание и атрибуцию: `author_id` (`actor.id`), `body`, `status` (`active` | `resolved` | `promoted`), `promoted_comment_id` (опциональная ссылка на созданный `review_diff_comment`), `created_at`, `updated_at`.
- **Жизненный цикл и гигиена.** В отличие от аудитной `review_diff_comment`, приватная заметка редактируема и удаляема автором (или `admin`/`maintainer` в рамках проекта) до вынесения решения. Все текстовые и якорные поля (`file_path`, `line_key`, `hunk_header`, `body`) проходят единую проверку `CheckNoSecrets` (`internal/desk/transaction/work.go`) и санитаризацию Unicode.
- **Перенос между итерациями и маркер `stale`.** При новом `submit` актуальность привязки вычисляется детерминированно по `file_blobs` из [ADR-0061](ADR-0061-hunk-provenance-unobserved-diff-and-decision-tree-snapshots.md): если `blob_oid` файла не изменился, заметка остаётся привязанной к тому же hunk-у; если `blob_oid` изменился, заметка помечается как `stale` с сохранением ссылки на исходный снимок.
- **Явное продвижение (`promote`).** Приватная заметка никогда не превращается в замечание агенту автоматически. Только явное подтверждение оператора в `DiffSheet` копирует выбранный текст в `DiffCommentInput` команды `return` или `return_merge` с повторной проверкой `CheckNoSecrets` и записью неизменяемого `review_diff_comment`.
- **Соблюдение [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md).** Наличие, количество или частота приватных заметок запрещено использовать для расчёта «внимательности», «скорости ревью» или любых метрик поведения человека.

### 2. Структурное обновление lease запуска (`Structural Run Lease`)

Контракт `PolicyLease` ([ADR-0053](ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md)) усиливается структурным контролем состояния запуска:

#### 2.1. Учёт `critical_gate` в `HookListActiveBindings` и `ReadHookBindings`

- SQL-запрос `HookListActiveBindings` (`internal/desk/sql/queries/runs_hooks.sql`) присоединяет `LEFT JOIN critical_gate g ON g.task_id = u.task_id AND g.part = u.part` и возвращает `coalesce(g.status, '')::text AS critical_status`.
- `HookBindingItem` и `ReadHookBindings` (`internal/desk/runtime/hook.go`) прокидывают `critical_status` в вычисление фазы `hookBindingPhase(verdict, partState, criticalStatus)`: при любом непустом `critical_status`, отличном от `'approved'` (`pending`, `returned`, `renew`, `unauthorized`), активная фаза запуска понижается с `implement` до read-only (`review` при утверждённом плане или `spec` до его утверждения).
- Таким образом локальный `PreToolUse` (`internal/hook/policy.go`) и серверный `Services.CheckWrite` (`internal/desk/transaction/writecheck.go`) применяют единый fail-closed запрет на запись при открытом гейте `A3`.

#### 2.2. Структурный отпечаток политики (`lease_fingerprint`) и двухконтурное обновление

Право записи конкретного запуска определяется каноническим структурным кортежем:

```text
StructuralLeaseTuple = (
  run_id,
  task_id,
  part,
  plan_version,
  phase,
  critical_status,
  hold_active,
  sorted(allowed_paths),
  taint_blocked,
  run_active
)
```

| Механизм | Поведение |
| --- | --- |
| **`lease_fingerprint`** | SHA-256 от канонической JSON-сериализации `StructuralLeaseTuple`, включаемый в подписываемый `security.PolicyLease` и заголовок/поле ответа `/api/hook/binding`. |
| **Шумовая изоляция** | Изменения в других задачах, увеличивающие глобальный `desk_meta.rev`, не меняют `lease_fingerprint` активного запуска; клиент продлевает короткий lease лёгкой сверкой отпечатка без повторного чтения полного снимка. |
| **Структурная инвалидация** | Любой переход в кортеже — смена плана или `allowed_paths`, перевод части в `review`, открытие/возврат `critical_gate`, установка `taint`, остановка/передача `work_run`, а также **атомарный `hold` активного запуска при управляемом действии «Открыть в редакторе»** ([ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md)) — немедленно меняет `lease_fingerprint`, шлёт адресное SSE-уведомление об инвалидации и отклоняет прежний lease при `PreToolUse` / `check-write` / `submit`, исключая гонку записи между человеком и воркером на POSIX-файловой системе. |
| **Жёсткий fail-closed потолок TTL** | Сохраняется жёсткий предел `MaxPolicyLeaseTTL = 60s` (`DefaultPolicyLeaseTTL = 45s` в `internal/security/policy_lease.go`): даже при потере SSE-канала устаревший lease гарантированно истекает, а просроченная, неподписанная, `TaintBlocked == true`, удерживаемая (`hold_active == true`) или заблокированная по `critical_status` аренда всегда отклоняет запись. |
| **Монотонность снятия блокировок** | `taint_blocked`, `hold_active == true` и `critical_status != 'approved'` не снимаются перевыпуском локального кэша — снять блокировку может только серверная транзакция явного действия человека (`endorse_run` / `critical_decision = approve` / снятие `hold` с фиксацией чекпоинта `human_direct` и короткой строки факта в `dynamic_tail` по [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md)). |

## Этапы внедрения

| Этап | Область | Критерий готовности |
| --- | --- | --- |
| **Фаза 1 (VRN-1198)** | Добавить `critical_status` из `critical_gate` в `HookListActiveBindings` (`internal/desk/sql/queries/runs_hooks.sql`), перегенерировать `dbgen`, прокинуть `critical_status` в `ReadHookBindings` и `hookBindingPhase` (`internal/desk/runtime/hook.go`), а также включить `line_key` в `CheckNoSecrets` (`internal/desk/transaction/work.go`). | Тесты `internal/desk/runtime` подтверждают fail-closed блокировку фазы `implement` при активном `critical_gate`; `go run ./cmd/vrn agent spec validate` и `arch check` зелёные. |
| **Фаза 2 (согласовано с [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md))** | Миграция таблицы `operator_hunk_note` с поддержкой древовидных командных тредов ревью на hunk (внутренняя замена PR-контура дискуссий), RBAC-маршруты CRUD (`private = project-human-only`), якорная привязка к `blob_oid` из `review_request_git_snapshot` и двухуровневого sub-commit слоя (`run_live_snapshot` / `run_write_blob_snapshot` по [ADR-0061](ADR-0061-hunk-provenance-unobserved-diff-and-decision-tree-snapshots.md), [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md)), UI в `DiffSheet` и явный `promote` в `review_diff_comment`. | ACL-тесты доказывают нулевую утечку приватных заметок и командных тредов в агентский контекст, MCP, Read-only Review Subthread и `viewer` без оракула существования, а также перенос и маркер `stale` при смене `blob_oid`. |
| **Фаза 3 (согласовано с [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md))** | Расширение `security.PolicyLease` полями `critical_status`, `hold_active` и `lease_fingerprint`, SSE-события структурной инвалидации (включая смену `allowed_paths`/`critical_status`/`taint` и атомарный `hold` при управляемом действии «Открыть в редакторе» по [ADR-0063](ADR-0063-agent-native-workspace-subcommit-snapshots-and-team-review.md)), отображение состояния lease и `hold` в структурированном live-стриме активных воркеров и клиентское продление lease в `internal/hook/`. | Тесты подписи, TTL, структурной инвалидации по смене `allowed_paths`/`critical_status`/`taint`/`hold_active` (защита от гонки записи агента и человека на POSIX ФС) и fail-closed отказа при обрыве SSE зелёные. |

## Альтернативы и последствия

| Вариант | Причина отклонения | Выбранный подход |
| --- | --- | --- |
| Хранить приватные заметки оператора только в `localStorage` браузера | Теряются между устройствами, не работают для совместного ревью мейнтейнеров в `--mode=remote` ([ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md)) и не привязываются к серверным снимкам `review_request_git_snapshot`. | Серверная таблица `operator_hunk_note` с жёсткой границей `private = project-human-only` и `blob_oid`-якорем. |
| Добавить флаг `is_private` в существующую таблицу `review_diff_comment` | Таблица `review_diff_comment` неизменяема (`reject_edit()`), предназначена для аудита публичных возвратов; смешение повышает риск случайной утечки приватных черновиков в SQL-проекции агента. | Изолированная таблица `operator_hunk_note` с явным операторским `promote` в `review_diff_comment`. |
| Отказаться от короткого TTL у `PolicyLease` и полагаться только на SSE-инвалидацию | При кратковременном разрыве SSE локальный хук остался бы fail-open на неопределённый срок, нарушая [ADR-0003](ADR-0003-worktree-boundary.md). | Гибрид: структурный `lease_fingerprint` + SSE-инвалидация + жёсткий потолок `MaxPolicyLeaseTTL = 60s` и серверная перепроверка на `check-write`/`submit`. |

**Последствия:**
- **Положительные:** устраняется расхождение между локальным хуком и серверным `CheckCritical`, снижается нагрузка от ложных перезапросов при активности соседних задач, а операторы получают безопасные редактируемые заметки на hunk без риска утечки агенту и без слежки за человеком.
- **Компромиссы:** добавляется отдельная модель хранения и ACL для `operator_hunk_note` (Фаза 2) и версионированное расширение канонической полезной нагрузки `PolicyLease` (Фаза 3) с сохранением обратной совместимости подписи.

## Проверка

- `internal/desk/runtime/` — тесты `ReadHookBindings` и `AttachPolicyLease` проверяют передачу `critical_status` и запрет фазы `implement` при `pending`/`returned`/`renew`/`unauthorized` в `critical_gate`.
- `internal/security/policy_lease_test.go`, `internal/hook/lease_test.go`, `internal/hook/policy_test.go` — каноническая подпись, `MaxPolicyLeaseTTL <= 60s`, fail-closed при просрочке, `taint`, `hold_active` (атомарный `hold` при «Открыть в редакторе») и структурном расхождении lease.
- `internal/desk/transaction/` и `internal/desk/routes/acl_test.go` — `CheckNoSecrets` для `line_key`, изоляция `operator_hunk_note` (`private = project-human-only`), отсутствие утечек в агентский контекст и MCP, явный `promote` в `review_diff_comment`.
- Структуру записи и ссылки на компоненты C4 и OpenSpec проверяет `go run ./cmd/vrn agent spec validate`.
