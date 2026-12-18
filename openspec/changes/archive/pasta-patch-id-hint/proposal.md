---
task: CTX-186
adrs: [ADR-0001, ADR-0007]
---
# PaStA / git patch-id подсказка в письме слияния после squash или rebase

## Why

Когда принятый коммит `sha` был перенесён в целевую ветку (`main`) через `git rebase` или `git squash` (новый SHA), строгий L0 `git_proof` закономерно не закрывает задачу (так как точный `sha` не является предком `main`), но разработчик в письме слияния видит лишь «Не найдена ветка» или «Разошлась история» без подсказки, что семантически эквивалентный патч уже попал в `main`.

## What Changes

- Реализовать в `internal/gitcheck/patchid.go` вычисление стабильного `git patch-id --stable` для принятого коммита и сопоставление с недавними коммитами целевой ветки (до 50 последних коммитов на `targetHead`), возвращая структуру `PatchHint` (`Commit`, `Subject`, `PatchID`, `Method`, `Note`).
- Подключить read-only расчёт `PatchMatch *PatchHint` в `Repository.Integrations` (`internal/gitcheck/integration.go`) только для незакрытых кандидатов, строго сохраняя L0-инвариант (`PatchMatch` никогда не создаёт `git_proof` и не разрешает `CanMerge`).
- Отобразить информационную подсказку `patchMatch` в письме слияния в Почте (`web/src/model.ts`, `web/src/merge-mail.tsx`) с коротким SHA совпавшего коммита и явным пояснением, что строгий L0 `git_proof` всё равно требует точного принятого SHA.
- Покрыть Go и Bun тестами (`internal/gitcheck/patchid_test.go`, `internal/gitcheck/integration_test.go`, `web/test/merge-mail-patch-hint.test.tsx`).

## Impact

Затронутые компоненты C4: `gitcheck`, `mail-ui`. Обратная совместимость: поле `patchMatch` опционально, правила L0 `git_proof` и `FastForward`/`ThreeWay` не ослабляются.
