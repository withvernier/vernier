# Задачи

- [x] Реализовать статический анализатор Reflexion Model (`internal/openspec/reflexion.go`) и unit-тесты (`internal/openspec/reflexion_test.go`).
- [x] Добавить флаг `-reflexion` и `-strict` в `arch check` (`internal/agentcli/catalog.go`) и CLI-тесты (`cmd/ctx-agent/catalog_test.go`).
- [x] Подключить сводку `reflexion` в `GET /api/knowledge` (`internal/desk/knowledge.go`) и добавить проверку в `internal/desk/knowledge_test.go`.
- [x] Отобразить блок Reflexion Check на карте C4 (`web/src/knowledge.ts`, `web/src/knowledge-map.tsx`), написать тест `web/test/c4-reflexion.test.ts` и пересобрать `internal/desk/ui/app.js`.
- [x] Прогнать `go test ./internal/openspec/... ./cmd/ctx-agent/... ./internal/desk/...`, `bun test` и `ctx-agent spec validate`.
