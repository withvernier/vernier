---
status: accepted
affects_c4: [security, processenv, desk, desk-orchestration, desk-shared, agent, coordinator, knowledge, rag, gitcheck, eval, spec-catalog, plugins-host]
capabilities: [spec-governance, worktree-git, context-sources, coordinator-waves, desk-workbench]
---

# ADR-0065: Единая слоистая конфигурация (`runtime.yaml` + БД + IPC-контракт) и запрет ad-hoc `os.Getenv`

> Развивает и уточняет [ADR-0051](ADR-0051-external-postgresql-and-headless-server-deployment.md), [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md), [ADR-0059](ADR-0059-library-adoption-and-complexity-reduction.md) и [ADR-0064](ADR-0064-out-of-process-plugin-platform.md); опирается на [ADR-0018](ADR-0018-vernier-rebrand.md), [ADR-0019](ADR-0019-zero-config-postgres-and-demo.md), [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md) и [ADR-0052](ADR-0052-git-account-identity-binding-and-scoped-prpublish.md).

## Контекст

По мере роста Vernier от локальной утилиты до сервера с режимами `local`/`remote`, встроенного PG17 RAG, Координатора и out-of-process плагинов конфигурация системы оказалась раздроблена по трём несогласованным механизмам:

1. **Разрозненные источники и более 150 прямых вызовов `os.Getenv`/`os.LookupEnv`/`os.Setenv` в доменных пакетах.**
   - `internal/runtimeconfig` сейчас покрывает лишь часть настроек (`Backup`, `Startup`, `Integrations`, `Server`, `Auth`).
   - `internal/coordinator/config.go` отдельно загружает `coordinator.yaml` и `runners.yaml` поверх `koanf/v2`, мутирует окружение через `os.Setenv` и не поддерживает `container_mode`.
   - Доменные пакеты (`internal/desk/*`, `internal/desk/pgops/*`, `internal/desk/knowledge/*`, `internal/rag/*`, `internal/gitcheck/*`, `internal/eval/*`, `internal/desk/plugindesk/*`) читают переменные окружения напрямую в глубине бизнес-логики, формируя скрытые глобальные зависимости.
2. **Нарушение принципа fail-fast и проглатывание ошибок.**
   - В `cmd/vrn-desk/remote_config.go` ошибки загрузки `runtimeconfig.Load()` игнорируются (`if rc, rcErr := runtimeconfig.Load(); rcErr == nil`), часть параметров `server.*` и `auth.*` не пробрасывается из `runtime.yaml`, а в `cmd/vrn-desk/main.go` значения прокидываются вглубь через побочный `os.Setenv("VRN_PG_MODE", ...)` и `os.Setenv("VRN_TRUSTED_MCP_ORIGINS", ...)`.
   - В доменных пакетах встречаются тихие откаты на значения по умолчанию при невалидных значениях переменных окружения, дублирующиеся алиасы (`VRN_DATABASE_URL` / `DATABASE_URL`, `VRN_MODE`, `PINS_FILE`, параметры RAG/PG) и мёртвые переменные.
3. **Смешение операторских настроек, доменного состояния и внутреннего IPC.**
   - Переменные окружения используются одновременно как 12-factor интерфейс оператора (`ADR-0051`), как неформальный транспорт между процессами `vrn-desk` / `vrn` / хуками / воркерами и как глобальный канал передачи состояния внутри одного процесса.
4. **Отсутствие наблюдаемости конфигурации.**
   - Оператор не может детерминированно увидеть эффективную конфигурацию процесса, происхождение каждого значения (`provenance`), маскированные секреты, а также опечатки или устаревшие `VRN_*` в окружении.

Необходимо зафиксировать единую **слоистую модель конфигурации** с явным разделением ответственности между `runtime.yaml`, PostgreSQL 17 и внутренним IPC-контрактом, перевести доменные пакеты на Dependency Injection (DI) и защитить это правило механическим AST-стражем.

## Решение

### 1. Трёхслойная модель конфигурации и границы ответственности

Все настройки и параметры выполнения в Vernier разделяются на три непересекающихся слоя:

| Слой | Источник истины | Что хранит | Чего в слое быть не должно |
| --- | --- | --- | --- |
| **Слой 1. Инфраструктурная конфигурация процесса** | `internal/runtimeconfig` (`defaults` < `runtime.yaml` < `env` < CLI-флаги) | Режим сервера (`local`/`remote`), сеть, `container_mode`, параметры подключения и пула PostgreSQL 17, бэкапы, таймауты интеграций, настройки `rag`, `eval`, `git`, `plugins`, `coordinator`, `logging`. | Доменные данные проектов, роли пользователей, политики автономии, незашифрованные долгоживущие секреты в репозитории. |
| **Слой 2. Доменное и командное состояние** | PostgreSQL 17 (`internal/desk/sql`, `internal/desk/auth`, `internal/plugins`) | Настройки проектов, членство и RBAC (`ADR-0050`), политика автономии, привязки Git-аккаунтов (`ADR-0052`), AEAD-зашифрованные секреты плагинов и интеграций (`ADR-0064`), доверенные пины плагинов. | Инфраструктурные флаги запуска бинарника, пути сокетов процесса, временные каталоги `eval`. |
| **Слой 3. Внутренний IPC-контракт процессов** | `internal/processenv` | Типизированный реестр переменных окружения для обмена между процессами Vernier (`vrn-desk` <-> `vrn` / хуки / раннеры / плагины: `VRN_PORT`, `VRN_DISPATCH_ID`, `VRN_AGENT_STATE_DIR`, `VRN_HOOK_LEASE_SECRET`, `VRN_PLUGIN_ID`, `VRN_SECRETS_FD`, allowlist системных переменных `PATH`/`HOME`/`TMPDIR`/`LC_ALL`). | Пользовательские настройки бизнес-логики, произвольные ad-hoc переменные без регистрации в контракте. |

Жёсткий порядок приоритета для Слоя 1 (каждый следующий уровень перекрывает предыдущий):

```text
1. Типизированные Defaults (в коде internal/runtimeconfig)
2. Файл runtime.yaml (--config или VRN_CONFIG_FILE, иначе ~/.vernier/runtime.yaml; с учётом projects.<id> override)
3. Переменные окружения (только зарегистрированные в compat-реестре internal/runtimeconfig)
4. Явно переданные CLI-флаги процесса (cmd/vrn-desk, cmd/vrn)
```

### 2. Единая схема `internal/runtimeconfig`, `ConfigSnapshot` и provenance

Пакет `internal/runtimeconfig` становится единственной точкой загрузки, слияния и валидации конфигурации процесса:

- **Единая схема поверх `koanf/v2`:** существующие секции (`backup`, `startup`, `integrations`, `server`, `auth`) расширяются секциями `database`, `rag`, `eval`, `git`, `plugins`, `coordinator`, `logging`. Парсинг YAML сохраняет строгую проверку неизвестных ключей (`KnownFields(true)`) и режим безопасности файла (`0600` владельца в `local`, контейнерно-безопасное чтение ConfigMap/Secret без world-writable прав в `container_mode`/`remote`).
- **Fail-fast без тихих откатов:** любая синтаксическая ошибка `runtime.yaml`, невалидное значение env или нарушение диапазона приводит к немедленной ошибке запуска с указанием конкретного ключа и источника. Проглатывание ошибок `Load()` (как ранее в `cmd/vrn-desk/remote_config.go`) запрещено.
- **Кэшированный неизменяемый `ConfigSnapshot` с provenance:**
  - Точка входа (`cmd/vrn-desk`, `cmd/vrn`) загружает конфигурацию один раз (с поддержкой флага `--config`) и получает неизменяемый снимок `ConfigSnapshot`.
  - Для каждого поля фиксируется происхождение (`default`, `runtime.yaml`, `projects.<id>`, `env:<NAME>`, `flag:<--name>`), включая статус устаревших алиасов из compat-реестра.
  - Диагностическая сериализация `ConfigSnapshot` автоматически маскирует секретные поля (пароли в `DATABASE_URL`, токены, ключи шифрования) перед выводом в CLI или HTTP API.
- **Compat-реестр переменных окружения:** все поддерживаемые переменные `VRN_*` (и стандартизированные исключения вроде `DATABASE_URL`) описываются декларативно в одном реестре с метаданными: канонический ключ схемы, тип, статус (`active` / `deprecated`), целевая замена и флаг секретности. Дублирующиеся алиасы сводятся к одному каноническому полю, а мёртвые переменные удаляются.

### 3. Внутренний IPC-контракт `internal/processenv`

Чтобы отделить пользовательскую конфигурацию от межпроцессного протокола, выделяется листовой пакет `internal/processenv`:

- Содержит явные константы, структуры и функции сборки/разбора окружения дочерних процессов (раннеры Координатора, хуки `vrn hook`, плагины, вызовы `git`).
- Гарантирует нулевую утечку операторских секретов при порождении процессов (согласовано с Zero-Trust Env Allowlist из [ADR-0064](ADR-0064-out-of-process-plugin-platform.md)).
- Исключает использование `os.Setenv` для передачи параметров внутри одного Go-процесса: вместо мутации глобального окружения параметры передаются явно в аргументах или через `cmd.Env` конкретного дочернего процесса.

### 4. DI-контракт для доменных пакетов и границы C4

Доменные пакеты обязаны получать конфигурацию через Dependency Injection (узкие типизированные субконфиги или структуры опций в конструкторах), а не обращаться к глобальному окружению:

- **Компоненты с существующей исходящей связью на `security` в `openspec/architecture.yaml`** (`desk`, `desk-orchestration`, `desk-transaction`, `desk-shared`, `knowledge`, `rag`, `gitcheck`, `jira`, `agent`) принимают соответствующие субконфиги `internal/runtimeconfig` (например, `runtimeconfig.RAG`, `runtimeconfig.Database`, `runtimeconfig.Git`) через конструкторы и поля сервисов.
- **Компоненты без исходящей связи на `security`** (`eval` — `internal/eval`, `coordinator` — `internal/coordinator`):
  - Не обязаны добавлять новую статическую C4-зависимость на `security` ради чтения конфигурации.
  - Вместо этого они принимают листовые структуры опций/параметров (например, `TempDir`, `ContainerMode`, таймауты и пути), которые заполняются композиционным корнем (`cmd/vrn-desk`, `internal/desk`, `internal/desk/orchestration`, `internal/agentcli`) из `ConfigSnapshot`.
  - Если при реализации R2/R3 потребуется прямое переиспользование общих хелперов безопасности чтения файлов между `coordinator` и `runtimeconfig`, такое ребро C4 должно быть явно согласовано и отражено в `openspec/architecture.yaml` (без скрытых обходов `reflexion`).

### 5. AST-страж гигиены окружения (`internal/openspec/env_hygiene.go`)

Чтобы предотвратить возврат ad-hoc вызовов `os.Getenv`, `os.LookupEnv` и `os.Setenv` в доменных пакетах, в библиотеку `internal/openspec` добавляется детерминированный Go AST-страж (правило `arch.env-hygiene`):

- **Область проверки (`IsEnvHygieneCheckedPath`):** все production Go-файлы в `internal/**` (кроме `*_test.go` и служебных каталогов `testdata/`, `desktest/`, `dbgen/`, `ui/`).
- **Разрешённые граничные пакеты (allowlist):**
  - `internal/runtimeconfig/` — единый слой загрузки конфигурации;
  - `internal/processenv/` — единый слой IPC-контракта процессов;
  - `internal/agentcli/` и `internal/hook/` — граничные адаптеры CLI и хуков;
  - `cmd/**` — композиционные корни бинарников (находятся вне `internal/`).
- **Что обнаруживается:** любые прямые вызовы `os.Getenv(...)`, `os.LookupEnv(...)` и `os.Setenv(...)` (включая алиасы импорта пакета `"os"` и dot-import).
- **Brownfield ratchet (`CompareEnvHygieneFS` / `CompareEnvHygieneReports`):** по аналогии с `arch.desk-inline-sql` ([`sql_hygiene.go`](../../internal/openspec/sql_hygiene.go)) сравнение с базовым деревом `baseFS` сопоставляет нарушения по ключу `(файл, вызов, переменная)` независимо от сдвига номеров строк:
  - существующие до миграции вызовы учитываются в `BaselineViolations` (`status: "existing"`);
  - любой **новый** или продублированный вызов в доменном пакете немедленно переводит отчёт в `OK = false` (`status: "new"`) с `Remediation` (`RuleEnvHygiene = "arch.env-hygiene"`).
  - по мере выполнения волн R2–R5 счётчик `BaselineCount` монотонно сокращается (`ResolvedCount` растёт), пока не достигнет нуля.

### 6. Диагностика конфигурации и поэтапное внедрение

Внедрение выполняется поэтапно (волны R1–R6 задачи `VRN-1302`):

1. **R1 (данная ADR и AST-страж):** фиксация архитектуры в ADR-0065, обновление `docs/adr/README.md`, добавление AST-стража `internal/openspec/env_hygiene.go` и модульных тестов.
2. **R2 (ядро конфигурации и IPC):** расширение `internal/runtimeconfig` (единая схема поверх `koanf/v2`, кэшированный `ConfigSnapshot` с provenance, compat-реестр) и выделение `internal/processenv`.
3. **R3 (точки входа и Координатор):** подключение `--config` и `ConfigSnapshot` в `cmd/vrn-desk`, устранение пропуска `server.*`/`auth.*` и проглатывания ошибок в `remote_config.go`, удаление `os.Setenv` и добавление `container_mode` в `internal/coordinator/config.go`.
4. **R4 (БД и RAG):** перевод `internal/desk/db.go`, `internal/desk/pgops/*`, `internal/desk/knowledge/*` и `internal/rag/*` на DI-субконфиги `runtimeconfig`, устранение тихих откатов и дублей алиасов.
5. **R5 (Eval, Git, Plugins, Coordinator):** перевод `internal/eval/tmpdir.go`, `internal/desk/runtime/worktree.go`, `internal/gitcheck/merge/*`, `internal/desk/plugindesk/*` и раннеров Координатора на DI-субконфиги и `internal/processenv`, удаление мёртвых переменных.
6. **R6 (диагностика):** добавление `vrn config show` / `vrn config validate` (с provenance и маскировкой секретов), проверок неизвестных и deprecated `VRN_*` в `vrn doctor`, а также операторского эндпоинта `GET /api/config/effective`.

## Рассмотренные альтернативы

1. **Чистый 12-factor только через переменные окружения без `runtime.yaml`.**
   - Отклонено: не покрывает иерархические настройки (`integrations.pr_hosts`, per-project `projects.<id>.backup`, списки origins/proxies) и ухудшает локальный UX (`~/.vernier/runtime.yaml`).
2. **Использование `spf13/viper` вместо `koanf/v2`.**
   - Отклонено: `koanf/v2` уже используется в `internal/coordinator/config.go` (`ADR-0059`), не тащит тяжёлые транзитивные зависимости, не страдает от глобального синглтона и регистронезависимого искажения ключей YAML.
3. **Мгновенный строгий запрет `os.Getenv` без ratchet-режима.**
   - Отклонено: в кодовой базе более 100 существующих вызовов, разносимых по волнам R2–R5. Без ratchet страж заблокировал бы все параллельные задачи до окончания полной миграции; ratchet же немедленно останавливает рост долга и гарантирует монотонное снижение к нулю.

## Последствия

- **Положительные:**
  - Единый источник истины для настроек процесса, предсказуемый приоритет и fail-fast валидация при старте.
  - Прозрачная тестируемость доменных пакетов через DI без гонок на глобальном `os.Setenv` (чистые параллельные `go test -race`).
  - Чёткая граница между операторской конфигурацией (`runtimeconfig`), состоянием в PostgreSQL 17 и межпроцессным контрактом (`processenv`).
  - Механическая защита от регрессий через AST-страж `arch.env-hygiene` и диагностика через `vrn config` / `vrn doctor` / `GET /api/config/effective`.
- **Ограничения и компромиссы:**
  - Временное существование compat-реестра для устаревших алиасов `VRN_*` до завершения цикла предупреждений.
  - Необходимость аккуратного проектирования DI-опций для `internal/eval` и `internal/coordinator`, чтобы не нарушать границы C4 в `openspec/architecture.yaml`.

## Проверка

- Валидация спецификаций и ADR: `vrn agent spec validate`
- Тесты AST-стража гигиены окружения: `go test -race ./internal/openspec/...`
- Проверка C4-границ и эрозии: `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion -base main`
- По волнам R2–R6: модульные и интеграционные тесты `internal/runtimeconfig`, `internal/processenv`, `cmd/vrn-desk`, `internal/coordinator`, `internal/desk/pgops`, `internal/desk/knowledge`, `internal/rag`, `internal/eval`, `internal/gitcheck/merge`, `internal/desk/plugindesk`, `cmd/vrn` и `internal/agentcli/ops`.
