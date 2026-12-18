# Проектирование: PaStA / git patch-id подсказка в письме слияния

## Контекст

Подход PaStA (Patch Stack Analysis) использует нормализованный хеш диффа (`git patch-id --stable`), инвариантный к смещению номеров строк, метаданным автора и родительским коммитам. Это позволяет находить перенесённые через `rebase`/`cherry-pick`/`squash` патчи в целевой ветке без ослабления криптографического L0-доказательства.

## Решения

1. **Вычисление `PatchHint` (`internal/gitcheck/patchid.go`):**
   - `CommitPatchID(ctx, sha)` получает diff коммита (`git diff-tree -p --binary --no-ext-diff <sha>`) и прогоняет его через `git patch-id --stable`.
   - `FindPatchMatch(ctx, acceptedSHA, targetHead, maxScan)` (по умолчанию `maxScan = 50`) вычисляет `patch-id` принятого коммита (если не пустой) и просматривает коммиты `git rev-list --max-count=N <targetHead>`. При совпадении `patch-id` (и `candSHA != acceptedSHA`) возвращает `&PatchHint{Commit, Subject, PatchID, Method: "patch_id", Note: ...}`.
   - Если `acceptedSHA` уже является предком `targetHead` (`r.Contains(ctx, acceptedSHA, targetHead)`), подсказка не нужна (возвращается `nil`).
2. **Интеграция без ослабления L0 (`internal/gitcheck/integration.go`):**
   - В `Integration` добавляется опциональное поле `PatchMatch *PatchHint \`json:"patchMatch,omitempty"\``.
   - Вычисляется только когда `entry.CanMerge == false` и `err == nil && shallow == "false"`.
   - `PatchMatch` не изменяет `CanMerge`, не снимает `Warnings` и никогда не записывает `git_proof`.
3. **Отображение в Почте (`web/src/merge-mail.tsx`):**
   - Если `!merged && plan?.patchMatch`, показывается компактный информационный блок (`role="note"`) с `CopyChip` для `patchMatch.commit`, темой коммита и пояснением: «Патч с тем же `patch-id` уже есть в целевой ветке (вероятно, после rebase/squash). Для строгого L0-подтверждения подайте новый SHA или слейте исходный коммит».

## Риски и компромиссы

- Ограничение сканирования `maxScan = 50` коммитов защищает от деградации производительности в больших репозиториях, покрывая практический горизонт недавних `rebase`/`squash`.
