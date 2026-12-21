---
status: accepted
affects_c4: [spec-catalog]
capabilities: [spec-governance]
---

# ADR-0040: Потокобезопасный content-addressed Blob-OID LRU-кэш для AST-анализа в `internal/langast`

## Контекст

Полиглотный AST-слой `internal/langast` ([ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md), [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md)) выполняет разбор исходных файлов Go, TypeScript/JavaScript, Java 21, Kotlin, Swift, Python и Rust для `OutlineFile`, `BuildRepoMap`, `FindRefs` и `impact`. При повторных запросах `vrn agent code map|outline|refs|impact` и фоновых проверках подавляющее большинство файлов между шагами не меняется, но без кэширования каждый запуск повторно разбирает весь репозиторий через `go/parser` и `gotreesitter`.

Кэширование по пути и `mtime` уязвимо к переключениям веток, совпадению гранулярности меток времени и разбору байтов в памяти без файловой системы. Исследования графового анализа кода (*RepoGraph*, *LocAgent*, *Reliable Graph-RAG*) показывают, что content-addressed кэширование по криптографическому идентификатору содержимого файла (blob OID) устраняет гонки инвалидации и ускоряет повторные запросы без расхождения с холодным разбором.

Данное решение развивает [ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md), [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md) и [ADR-0027](ADR-0027-open-world-verification-observability-and-discovery.md).

## Решение

### 1. Content-addressed ключ по Git SHA-256 blob OID

В модуле `internal/langast/blob_cache.go` реализована адресация по содержимому файла:

- `GitBlobOID(content []byte)` вычисляет канонический Git SHA-256 blob OID от `"blob <len>\x00" + content` в нижнем регистре hex;
- `BlobCacheKey{Language, Scope, BlobOID}` (`NewBlobCacheKey(lang, relPathOrMode, content)`) объединяет язык, нормализованный POSIX-путь (или режим `"idents"` для токенов идентификаторов) и `BlobOID`. Изменение даже одного байта исходного кода даёт новый `BlobOID` и автоматически отсекает устаревшую запись без ручной инвалидации.

### 2. Потокобезопасный ограниченный LRU-кэш `BlobOutlineCache` с глубоким клонированием

Структура `BlobOutlineCache` (`NewBlobOutlineCache(maxEntries)`, ёмкость по умолчанию `DefaultBlobCacheMaxEntries = 4096`) защищена `sync.Mutex` и содержит два независимых ограниченных LRU-хранилища (`container/list` + `map`):

| Хранилище | Назначение | Изоляция и контракт |
| :--- | :--- | :--- |
| `outlines` (`FileOutline`) | Кэш результатов `OutlineFileWithCache` / `OutlineFile` | Глубокое клонирование (`cloneFileOutline`, `cloneSymbolOutlines`) при `Put` и `Get`: мутация `Imports`, `Annotations`, `Symbols` и `Children` вызывающей стороной не повреждает кэш. |
| `idents` (`[]identToken`) | Кэш токенов идентификаторов в `scanIdentifiersCached` (`internal/langast/codemap.go`) | Клонирование `slices.Clone` при записи и чтении; ключ строится с `Scope = "idents"`. |

Ошибочные разборы (неподдерживаемое расширение файла, синтаксическая ошибка Go) в кэш не записываются. Методы `Stats()` (`BlobCacheStats`: `hits`, `misses`, `evictions`, `entries`), `MaxEntries()` и `Reset()` предоставляют детерминированную телеметрию кэша.

### 3. Прозрачная интеграция через `DefaultBlobCache` в `OutlineFile` и `codemap`

Процессный кэш по умолчанию хранится в `atomic.Pointer[BlobOutlineCache]` и доступен через `DefaultBlobCache()` и `SetDefaultBlobCache(cache)`:

- `OutlineFile(filePath, src)` (`internal/langast/outline.go`) делегирует в `OutlineFileWithCache(filePath, src, DefaultBlobCache())`, сохраняя возможность прямого обхода кэша при `cache == nil`;
- `BuildRepoMap` и `FindRefs` (`internal/langast/codemap.go`) автоматически переиспользуют кэшированные `FileOutline` и токены идентификаторов; результат при попадании в кэш побайтово идентичен холодному прогону по JSON и текстовому представлению (`FormatOutlineText`, `RepoMap.Text`).

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Инвалидировать кэш по `(path, mtime, size)` | Ненадёжно при переключении веток, быстрой записи в ту же секунду и работе с `[]byte` из Git-дерева. | Content-addressed ключ `GitBlobOID` (SHA-256 с заголовком Git blob). |
| Хранить записи в неограниченной `map` без вытеснения | Рост потребления памяти в долгоживущем процессе при смене веток и множестве редакций. | Ограниченный LRU с `DefaultBlobCacheMaxEntries = 4096` и учётом `evictions`. |
| Возвращать исходные срезы `FileOutline` без копирования | Гонка данных и скрытая порча кэша при последующей модификации `Symbols` или `Imports`. | Глубокое клонирование на границах `Put` и `Get`, проверенное под `-race`. |

## Последствия и проверка

- **Положительные:** повторные запуски `OutlineFile`, `BuildRepoMap` и `FindRefs` избегают повторного парсинга неизменённых файлов, правка одного файла вызывает ровно `1` промах и `N - 1` попаданий, а вывод остаётся байтово-идентичным холодному разбору без новых C4-рёбер.
- **Компромиссы:** вычисление SHA-256 и глубокое клонирование добавляют линейный по размеру файла накладной расход в памяти, пренебрежимо малый по сравнению с повторным парсингом `gotreesitter` и `go/parser`.
- **Способ проверки:**
  - `internal/langast/blob_cache_test.go` — тесты `TestGitBlobOIDMatchesGitFormat`, `TestBlobCacheOutlineHitMissAndByteIdenticalOutput`, `TestBlobCacheBuildRepoMapAndFindRefsReuse`, `TestBlobCacheOneByteChangeInvalidatesEntry`, `TestBlobCacheMutationIsolation`, `TestBlobCacheLRUEvictionAndReset`, `TestBlobCacheConcurrentRaceSafety`;
  - `go test -race -count=1 ./internal/langast/... ./internal/openspec/...`, `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Подход опирается на исследования структурной индексации кода (*RepoGraph*, *LocAgent*, *Reliable Graph-RAG*) и требования к полиглотному анализу из [ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md) и досье [Модульность, context rot и агентные кодовые базы](../research/modularity-context-rot-and-agent-codebases.md).
