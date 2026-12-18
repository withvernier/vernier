# Архитектура IFC Taint Tracking, erosion-бюджетов и бэкапа PostgreSQL

## Компоненты C4 и границы

1. **IFC Taint Tracking (`internal/hook/`, `internal/desk/`, `model`)**:
   - `internal/hook/taint.go` (новый пакет на `main`) — модель уровней доверия (`TrustTrustedLocal`, `TrustUntrustedExternal`), классификация инструментов/действий (`ToolClassReadOnly` vs `ToolClassSideEffect`, по умолчанию неизвестные действия считаются side-effect — fail-closed) и чистая функция политики `Evaluate(state TaintState, action string) Decision`.
   - `internal/desk/extensions.sql` — идемпотентное расширение `work_run` обратно совместимыми колонками:
     - `tainted boolean NOT NULL DEFAULT false`
     - `taint_source text NOT NULL DEFAULT ''`
     - `tainted_at timestamptz`
     - `taint_endorsed_at timestamptz`
     - `taint_endorsed_by text NOT NULL DEFAULT ''`
   - `internal/desk/taint.go`, `internal/desk/writecheck.go`, `internal/desk/work.go` — фиксация taint на активном `work_run` при чтении `untrusted_external` (`taint_run`), явное снятие блокировки человеком (`endorse_run`, фиксирующее `taint_endorsed_at` и `taint_endorsed_by`), и fail-closed проверка в `checkWrite` и `activeRun`: если `tainted == true && taint_endorsed_at == nil`, любая side-effect операция (запись файлов через `check-write`, `submit`, публикация) отклоняется с кодом 422/403 и явным требованием `Endorsed`, тогда как read-only команды (`next`, `show`, `context`, `search`, `spec`) продолжают работать.

2. **`.ctxignore` и `erosion_fitness` (`internal/openspec/`, `cmd/ctx-agent/`)**:
   - `internal/openspec/ctxignore.go` — парсер файла `.ctxignore` в корне репозитория (поддержка комментариев `#`, пустых строк, шаблонов путей/каталогов и `filepath.Match` / префиксных масок; стандартные исключения `.git/`, `vendor/`, `.worktrees/`, `node_modules/`).
   - `internal/openspec/erosion.go` — анализатор `CheckErosion(dir string, budget ErosionBudget) (ErosionReport, error)`:
     - обходит исходные файлы Go проекта с фильтрацией по `.ctxignore`;
     - **длина функций**: разбор `go/parser` + `go/ast`, измерение строк каждой функции (`FuncDecl`) относительно лимита `MaxFuncLines` (по умолчанию, например, `120`, настраивается параметрами);
     - **размер файлов**: подсчёт строк каждого файла относительно `MaxFileLines` (по умолчанию `600`);
     - **clone ratio**: скользящее окно нормализованных строк кода (без пустых строк и комментариев, окно `k = 6` строк, хеширование SHA-256) для вычисления доли дублирующихся строк относительно `MaxCloneRatio` (по умолчанию `0.15`);
     - возвращает структурированный отчёт (`ok`, метрики, перечень конкретных нарушений `file`, `symbol`, `metric`, `actual`, `limit`).
   - `cmd/ctx-agent/catalog.go`, `cmd/ctx-agent/main.go` — добавление подкоманды `ctx-agent arch check [-erosion] [-max-func-lines N] [-max-file-lines N] [-max-clone-ratio F]`, возвращающей JSON-отчёт и ненулевой код выхода при нарушении erosion-бюджета.

3. **Резервное копирование PostgreSQL (`internal/desk/backup.go`, `cmd/ctx-desk/main.go`)**:
   - `internal/desk/backup.go`:
     - `SanitizeDSN(raw string) string` — удаляет пароли (`user:***@host`, `password=...`, query-параметры токенов) из любых URL/keyword DSN перед записью в логи, ошибки и манифесты.
     - `BackupCreate(ctx, opts)` — подключается к локальному PostgreSQL 17 в каталоге `-data` (Unix-сокет, без сетевого слушателя), читает текущую `schema_version` из `ctx_next.desk_meta`, запускает `pg_dump` из `pg_config --bindir` в временный файл внутри каталога бэкапа, вычисляет SHA-256 дампа и записывает атомарно `manifest.json` (`version`, `created_at`, `schema_version`, `dump_file`, `sha256`, `size_bytes`, `sanitized_dsn`, `project`).
     - `BackupVerify(ctx, backupDir)` — проверяет наличие `manifest.json` и файла дампа, пересчитывает SHA-256 (сравнение в постоянном времени / точное совпадение), валидирует `schema_version` (поддерживаемая версия `1`) и отсутствие несанитизированных секретов.
     - `BackupRestore(ctx, opts)` — сначала обязательно выполняет `BackupVerify`; в режиме `--dry-run` проверяет совместимость `schema_version`, доступность `psql`/`pg_ctl` и целостность дампа без изменения целевой БД; без `--dry-run` восстанавливает дамп в целевую БД внутри транзакции / чистой схемы `ctx_next`.
     - `BackupPrune(ctx, backupsRoot, keep)` — оставляет последние `keep` валидных бэкапов по времени создания и безопасно удаляет более старые каталоги (никогда не удаляет нераспознанные файлы вне формата бэкапов и требует `keep >= 1`).
   - `cmd/ctx-desk/main.go` — разбор подкоманды `ctx-desk backup create|verify|restore|prune` до запуска HTTP-сервера.

## Граничные случаи и безопасность

- **Fail-closed в IFC Taint**: неизвестное имя инструмента, повреждённая запись taint или ошибка чтения состояния taint в БД всегда трактуются как запрет side-effect операции.
- **Сброс taint после повторного чтения untrusted**: если после `Endorsed` сессия снова читает новый `untrusted_external` источник, `tainted` снова становится активным, а прежний `taint_endorsed_at` сбрасывается (endorsement не является бессрочным индульгентом).
- **Пустые файлы и синтаксические ошибки Go в `erosion_fitness`**: файлы с ошибкой парсинга фиксируются как диагностическая ошибка без паники; сгенерированные файлы, перечисленные в `.ctxignore`, полностью исключаются из всех трёх метрик.
- **Битый или подменённый дамп при `backup verify`/`restore`**: несовпадение SHA-256 или несовместимая `schema_version` (например, `99`) немедленно отклоняются до запуска `psql`.
- **Защита секретов в DSN**: `SanitizeDSN` покрывает и URI-формат `postgres://user:secret@host/db`, и libpq key=value `host=... password=secret`; секрет никогда не попадает в `manifest.json` и stderr.

## План проверки

1. Тесты IFC Taint (`internal/hook/taint_test.go`, `internal/desk/taint_test.go`):
   - чистая сессия допускает и read-only, и side-effect;
   - после пометки `untrusted_external` read-only операции проходят, а `check-write` / side-effect блокируются (fail-closed);
   - после явного `Endorsed` запись снова разрешена; повторный taint вновь блокирует запись.
2. Тесты erosion и `.ctxignore` (`internal/openspec/erosion_test.go`, `cmd/ctx-agent/catalog_test.go`):
   - синтетические файлы с длинной функцией, большим файлом и копипастой ловятся `arch check -erosion`;
   - добавление путей в `.ctxignore` исключает их из отчёта, и проверка проходит.
3. Тесты бэкапа PostgreSQL (`internal/desk/backup_test.go`, `cmd/ctx-desk/backup_test.go`):
   - `SanitizeDSN` на URI и key=value строках с паролями;
   - на реальном временном локальном PostgreSQL 17: `backup create` -> `backup verify` (успех, затем порча байта -> отказ SHA-256, затем подмена `schema_version` -> отказ) -> `backup restore --dry-run` -> `backup prune --keep 1`.
4. Прогон `go test -race ./internal/hook/... ./internal/openspec/... ./internal/desk/... ./cmd/ctx-agent/... ./cmd/ctx-desk/...` и `ctx-agent spec validate ifc-taint-erosion-and-pg-backup`.
