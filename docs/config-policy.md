# Политика проверок

В корневом файле проекта `.vernier/policy.yaml` допустим раздел `erosion`. При его отсутствии действуют встроенные пределы по умолчанию. Пример настройки для проекта:

```yaml
version: 1
erosion:
  max_func_lines: 120
  max_file_lines: 600
  warn_file_lines: 520
  max_clone_ratio: 0.15
  max_nesting: 7
  max_cognitive_complexity: 60
  anti_fragmentation:
    micro_file_lines: 35
    min_dir_files: 4
    dir_median_lines: 40
    dir_micro_share: 0.50
    micro_file_max_funcs: 2
```

Допустимые поля раздела `erosion`:

- `max_func_lines` -- максимум строк в функции (целое от `1` до `120`, по умолчанию `120`).
- `max_file_lines` -- максимум строк в продакшен-файле (целое от `1` до `600`, по умолчанию `600`).
- `warn_file_lines` -- порог предупреждения preflight по числу строк файла (от `1` до `min(520, max_file_lines)`, по умолчанию `min(520, max_file_lines)`).
- `max_clone_ratio` -- предельная доля повторов кода (число в `(0, 0.15]`, по умолчанию `0.15`).
- `max_nesting` -- максимальная глубина вложенности управляющих конструкций (целое `>= 1`; в `.vernier/policy.yaml` Vernier зафиксировано `7`; если не задано, метрика собирается как неблокирующая телеметрия).
- `max_cognitive_complexity` -- предельная когнитивная сложность функции (целое `>= 1`; активный порог самого репозитория Vernier в `.vernier/policy.yaml` — **`max_cognitive_complexity: 60`** при фактическом максимуме кодовой базы **`max CC 58 <= 60`**, [ADR-0037](adr/ADR-0037-dual-contour-arch-antifragmentation.md); если не задано, метрика собирается как неблокирующая телеметрия).
- `anti_fragmentation` -- необязательные неблокирующие пороги двухконтурного детектора чрезмерной фрагментации: `micro_file_lines` (`[1, max_file_lines]`, по умолчанию `35`), `min_dir_files` (`>= 2`, по умолчанию `4`), `dir_median_lines` (`[1, max_file_lines]`, по умолчанию `40`), `dir_micro_share` (`(0, 1]`, по умолчанию `0.50`) и `micro_file_max_funcs` (`>= 1`, по умолчанию `2`).

Политика в `.vernier/policy.yaml` может только ужесточать встроенный бюджет по размерам и клонам, но не ослаблять его. Команда `vrn agent arch check -erosion -full` показывает фактические значения. Явные диагностические флаги действуют на один вызов CLI. При проверке результата Desk использует политику целевой ветки.

## Бюджет проверки слияния

Владелец задаёт JSON через `VRN_MERGE_CHECKS` или приватный файл `~/.vernier/merge-checks/<ключ проекта>.json`. Переменная имеет приоритет. Пример

```json
{
  "$limits": {"checks_sec": 480},
  "*": "go test ./...",
  "derived_artifacts": [
    {"triggers":["schema.sql"],"outputs":["generated/"],"command":"make generate","timeout_sec":180}
  ]
}
```

Лимит проверок применяется ко всему набору, включая предварительную проверку. Лимит генерации относится к отдельной команде. По умолчанию оба равны 120 секундам. Допускаются целые значения от 1 до 3600 секунд. Изменение бюджета проверки исключает повторное использование результата для прежнего бюджета. Сами проверки остаются обязательными.

### Замороженные проверки (`holdout`, `canary`) и `protected_paths` (`ADR-0044`)

Объектное правило проверки слияния поддерживает поля `holdout: true`, `canary: true` и `protected_paths: [...]` (`internal/desk/mergepolicy/holdout.go`, [ADR-0044](adr/ADR-0044-openspec-invariants-and-holdout-checks.md)):

- `SelectChecksWithHoldouts` всегда включает `holdout`- и `canary`-проверки независимо от фильтра `paths`.
- `ValidateHoldoutIntegrity` / `ValidateNamedHoldoutIntegrity` выполняют fail-closed контроль: любая правка пути из `protected_paths` в диффе слияния блокирует A4 до решения оператора.

### Структурное 3-way слияние, `BisectBatch` и BLRD (`ADR-0038`, `ADR-0041`, `ADR-0043`)

- **Opt-in `mergiraf` (`ADR-0041`):** переменная `VRN_STRUCTURAL_MERGE=1` (и опциональный `VRN_MERGIRAF_BIN`) включает fail-closed структурное 3-way разрешение конфликтов в `internal/gitcheck/merge/structural_optin.go` с откатом к штатному `git merge-tree` при любой ошибке и сбором атомарных метрик (`attempts`, `resolved`, `fallbacks`, `errors`).
- **BLRD и `BisectBatch` (`ADR-0038`, `ADR-0043`):** операторский read-only эндпоинт `POST /api/git/merge-batch/plan` рассчитывает риск-профиль пачки (`EvaluateBatchRisk`) и делит её на безопасные подпачки (`PartitionSafeBatches`), а при сбое батча `BisectBatch` изолирует виновника за `O(log N)` проб с инвариантом `probe(ctx, Passed) == true`. Подробнее см. [`docs/dev/merge-checks.md`](dev/merge-checks.md).

## Сверка сгенерированных файлов перед слиянием

Для правила `derived_artifacts` владелец может включить `"verify_only": true`. Без флага или при `false` Desk по-прежнему включает результаты генерации в дерево слияния. Значение `null` недопустимо.

Сначала Desk выполняет обычные правила в порядке объявления. Затем на итоговом дереве одиночного или пакетного слияния он проверяет правила `verify_only`, чьи `triggers` отличаются от целевой ветки. Каждая команда работает в отдельной временной копии. При совпадении продолжаются штатные проверки. Если команда меняет, добавляет или удаляет файлы, Desk отклоняет слияние, показывает число расхождений и до пяти путей в `outputs`. Результат такой команды не попадает в дерево слияния. Изменения за пределами `outputs` по-прежнему запрещены.

Пример правил для проекта Vernier с двумя локальными командами владельца

```json
{
  "derived_artifacts": [
    {
      "triggers": ["internal/desk/", "scripts/gen_openapi.go", "web/openapi.json", "web/orval.config.ts", "web/bun.lock", "web/src/api/generated/"],
      "outputs": ["web/openapi.json", "web/src/api/generated/"],
      "command": "verify-vernier-api",
      "verify_only": true,
      "timeout_sec": 480
    },
    {
      "triggers": ["sqlc.yaml", "internal/desk/sql/schema/schema.sql", "internal/desk/sql/", "internal/desk/dbgen/"],
      "outputs": ["internal/desk/dbgen/"],
      "command": "verify-vernier-sql",
      "verify_only": true,
      "timeout_sec": 480
    }
  ]
}
```

Команды из примера нужно подготовить отдельно и добавить в `PATH` Desk. Первая запускает `make generate-api` и перед выходом убирает созданный ею `web/node_modules`. Вторая запускает `make sqlc SQLC_FORCE=1` с `SQLC_STAMP` во временном каталоге за пределами рабочей копии. Обе должны передавать ошибку генератора вызывающей стороне. Desk учитывает даже игнорируемые файлы. Не включайте кеши и зависимости в разрешённые выходные пути.

## Резервный опрос и локализация

Когда соединение SSE разорвано, интерфейс запрашивает данные каждые 5000 мс. Локальный ключ хранилища браузера `vernier.sseFallbackMs` принимает целое число от 1000 до 60000. При недоступном хранилище или неверном значении действует стандартный интервал. После восстановления SSE опрос прекращается.

Для проверки интерфейса в другом часовом поясе запустите в `e2e` команду `VRN_E2E_LOCALE=en-US npx playwright test i18n-layout.spec.ts`. Она использует американскую локаль, время Нью-Йорка и отдельные имена проектов. Основная матрица использует русский язык и время Москвы.
