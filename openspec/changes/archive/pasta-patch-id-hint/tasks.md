# Задачи

- [x] Реализовать `CommitPatchID` и `FindPatchMatch` в `internal/gitcheck/patchid.go` и тесты `internal/gitcheck/patchid_test.go` (rebase/cherry-pick/squash и отсутствие ложных совпадений).
- [x] Подключить `PatchMatch` в `Repository.Integrations` (`internal/gitcheck/integration.go`) и проверить сохранение L0-инварианта в `internal/gitcheck/integration_test.go`.
- [x] Добавить тип `PatchHint` в `web/src/model.ts`, отображение подсказки в `web/src/merge-mail.tsx`, написать тест `web/test/merge-mail-patch-hint.test.tsx` и пересобрать `internal/desk/ui/app.js`.
- [x] Прогнать `go test -race ./internal/gitcheck/...`, `bun test` и `ctx-agent spec validate`.
