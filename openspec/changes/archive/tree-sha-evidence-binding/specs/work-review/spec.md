## ADDED Requirements

### Requirement: Криптографическая привязка проверок и доказательств к git write-tree SHA

Система SHALL вычислять точный SHA дерева файлов (`git write-tree` / `commit^{tree}`), сохранять `tree_sha` в `run_check_outcome` и `ScenarioEvidence` и проверять совпадение `tree_sha` с деревом подаваемого коммита при `submit`.

#### Scenario: Несовпадение tree_sha блокирует submit

- **WHEN** проверки или `submit -evidence` записаны с `tree_sha`, отличающимся от `git rev-parse <commit>^{tree}` подаваемого коммита
- **THEN** Desk отклоняет подачу с явной ошибкой расхождения дерева файлов и требует повторить проверки на актуальном коммите

#### Scenario: Совпадающий tree_sha принимается и сохраняется в доказательствах

- **WHEN** `tree_sha` проверок и `evidence` совпадает с деревом подаваемого коммита
- **THEN** Desk принимает подачу и сохраняет `tree_sha` в `run_check_outcome` и доказательствах сценариев
