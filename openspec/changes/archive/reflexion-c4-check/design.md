# Проектирование: Reflexion Check в arch check и карте C4

## Контекст

Модель Reflexion (Murphy, Notkin, Sullivan) сравнивает высокоуровневую архитектурную модель (declared `relations` между компонентами в `openspec/architecture.yaml`) с исходной моделью, извлечённой статически из кода (`components[].code`).

## Решения

1. **Отображение файлов в компоненты (`internal/openspec/reflexion.go`):**
   - Для каждого компонента C4 используются префиксы `component.Code`. Файл относится к компоненту с наиболее длинным совпадающим префиксом (longest prefix match).
   - Для Go-файлов (`*.go`, кроме `*_test.go`) используется `go/parser.ParseFile(..., parser.ImportsOnly)`. Модуль читается из `go.mod`; импорты с префиксом `<module>/` сопоставляются с каталогом целевого пакета и его компонентом.
   - Для TypeScript/TSX-файлов (`*.ts`, `*.tsx`, кроме `*.test.ts`/`*.test.tsx`) извлекаются статические `import ... from "..."` и `export ... from "..."`; относительные пути разрешаются относительно директории файла и сопоставляются с компонентами C4.
2. **Классификация связей (только между двумя компонентами C4):**
   - Связи с внешними системами, людьми и контейнерами не считаются `absences` (их невозможно подтвердить Go/TS-импортом).
   - Для пар `(fromComponent, toComponent)` где `fromComponent != toComponent`:
     - Есть в `relations` И в коде -> `convergences`.
     - Есть в коде, НО нет в `relations` -> `divergences` (с примерами файлов `samples`).
     - Есть в `relations` (оба конца — кодовые компоненты с Go/TS-исходниками), НО нет прямого импорта в коде -> `absences` (информационное предупреждение, например HTTP-связь `mail-ui -> desk` или SQL-связь `desk -> model`).
3. **CLI и API:**
   - `ctx-agent arch check -reflexion [-strict] [-dir .]` печатает JSON (`ok`, `convergences`, `divergences`, `absences`, `observed_edges`). При `-strict` и `len(divergences) > 0` возвращает ненулевой код выхода.
   - `GET /api/knowledge` добавляет опциональное поле `reflexion` (вычисляется по рабочей копии репозитория `repo.Path` без падения, если анализ недоступен).
   - На карте C4 (`web/src/knowledge-map.tsx`) отображается компактная сводка Reflexion Check с бейджами `convergences`, `divergences`, `absences` и раскрываемым списком расхождений.

## Риски и компромиссы

- Межпроцессные связи (`mail-ui -> desk` по HTTP, `agent -> desk` по HTTP, `desk -> model` через SQL) закономерно попадают в `absences`, поэтому `absences` информативны, а строгим сигналом эрозии (`ok: false` при `-strict`) являются именно необъявленные импорты (`divergences`).
