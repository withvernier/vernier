# План обновления ADR

1. Сверяем фактическую реализацию `main` (`44d307a`) с текстами `ADR-0001..0005`, обновляем разделы «Решение», «Последствия» и «Реализация и проверка» без потери исходной сути каждого ADR, переводим `ADR-0001..0005` в статус `accepted` (по утверждению этого плана).
2. Добавляем `ADR-0006-hooks-and-cli-split.md` и `ADR-0007-contactless-merge-and-sync.md` в статусе `proposed` с валидным YAML frontmatter (`status`, `affects_c4`, `capabilities`).
3. Обновляем `docs/adr/README.md`.
4. Проверяем каталог командой `./bin/ctx-agent spec validate` и `go test ./internal/openspec/...`.
