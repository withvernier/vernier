## ADDED Requirements

### Requirement: Read-only подсказка совпадения patch-id после rebase или squash

Система SHALL вычислять `git patch-id --stable` для непринятого в целевую ветку коммита и при обнаружении совпадающего патча в недавней истории целевой ветки показывать read-only подсказку `patchMatch` в письме слияния, НЕ ослабляя строгий L0 `git_proof` по точному SHA.

#### Scenario: Совпадение patch-id после rebase/cherry-pick показывается как подсказка без закрытия L0

- **WHEN** принятый коммит перенесён в `main` через `cherry-pick`/`rebase` с новым SHA
- **THEN** `Integrations` возвращает `patchMatch` с новым SHA и совпадающим `patch_id`, оставляет `canMerge: false`, не записывает `git_proof`, а Почта отображает информационную подсказку в `MergeMail`
