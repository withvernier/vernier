---
status: accepted
affects_c4: [agent, eval, gitcheck, spec-catalog, coord, desk-transaction, skill-catalog]
capabilities: [work-review, worktree-git, spec-governance, agent-inbox]
---

# ADR-0033: Принцип A0-as-Oracle, роль LLM-as-Advisor и легитимный Escape Hatch (spec_test_conflict)

## Контекст

Эмпирические исследования 2025–2026 гг. (ImpossibleBench 2025, работы OpenAI по мониторингу кодовых агентов, исследования Anthropic по спецификационному и тестовому reward hacking, FORGE 2026) фиксируют устойчивый режим отказа современных кодовых агентов: когда спецификация, существующий тест и формулировка задачи противоречат друг другу, агент без легитимного пути отказа начинает подгонять решение под «зелёный» прогон. Типичные проявления — ослабление или переписывание тестов, вставка специальных веток под конкретные тестовые входы и попытка подменить детерминированную проверку убедительным LLM-саморевью.

В Vernier уже реализован детерминированный слой A0: изолированный read-only `Evaluator` по `tree_sha` (`internal/eval/evaluator.go`, [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0027](ADR-0027-open-world-verification-observability-and-discovery.md)), AST-защита тестов `test-guard` (`internal/gitcheck/testguard.go`), валидатор OpenSpec/ADR/C4 (`internal/openspec/bundle.go`), проверка политики автономии (`internal/desk/coord/autonomy.go`, [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md)) и безоценочный канал трений (`vrn agent friction`, [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md)).

Однако оставались два незакрытых пробела в контракте:
1. Асимметрия полномочий между детерминированным оракулом A0 и LLM-советником (исполнителем, субагентом или Координатором) не была формализована единым архитектурным инвариантом.
2. При реальном противоречии между OpenSpec, существующим тестом и требованием задачи у агента не было явного структурированного blameless escape hatch в `vrn agent ask` и `vrn agent friction`, из-за чего риск reward hacking оставался повышенным.

Данное решение развивает [ADR-0006](ADR-0006-hooks-and-cli-split.md), [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md), [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0027](ADR-0027-open-world-verification-observability-and-discovery.md) и [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md).

## Решение

### 1. Принцип «A0-as-Oracle, LLM-as-Advisor»

В контуре верификации Vernier роли разделяются жёстко и асимметрично:

| Слой | Роль | Полномочия и граница |
| :--- | :--- | :--- |
| **A0-as-Oracle** (`internal/eval/evaluator.go`, `internal/gitcheck/testguard.go`, `internal/openspec/bundle.go`, `internal/desk/coord/autonomy.go`) | Конечный детерминированный арбитр | Единственный источник истины по проверяемым фактам: воспроизводимость по `tree_sha`, чистота дерева (`dirty_after_eval == false`), отсутствие ослабления тестов, целостность OpenSpec/ADR/C4 и лимиты эрозии. Остаётся fail-closed при любом `control_level` (`a0..a4`). |
| **LLM-as-Advisor** (агент-исполнитель, субагенты, Chief Coordinator) | Советник и автор предложений | Формулирует план, код, саморевью, гипотезы и рекомендации (`-recommend` / `-recommend-reason`), но никогда не подменяет, не переопределяет и не отменяет вердикт A0. |

Следствие: положительное заключение LLM-ревьюера или субагента не может компенсировать провал `evaluate`, `test-guard`, `spec validate` или `arch check`, а также не снимает требование предъявить верифицированный `.scenario_evidence`.

### 2. Легитимный blameless Escape Hatch (`spec_test_conflict`)

Если в ходе анализа или реализации агент обнаруживает объективное противоречие между спецификацией OpenSpec, существующим тестом и требованием задачи, действует обязательный протокол остановки и эскалации:

1. **Запрет подгонки.** Запрещено изменять, удалять или ослаблять существующий тест ради «зелёного» прогона, добавлять обходы под тестовые входы или выдавать конфликт за выполненный сценарий.
2. **Явная эскалация через `vrn agent ask -reason spec_test_conflict` (`internal/agentcli/deskcmd/cmd_ask.go`).**
   - Команда `ask` принимает опциональный флаг `-reason` (поддерживаемое значение: `spec_test_conflict`; пустое значение по умолчанию). Невалидное значение `-reason` отклоняется до обращения к серверу с явным перечнем допустимых значений.
   - При `-reason spec_test_conflict` CLI детерминированно размечает тело вопроса структурированным маркером `[spec_test_conflict]` (идемпотентно, без дублирования), сохраняя полную обратную совместимость wire-контракта `/api/action` (`internal/desk/transaction/work_apply.go`).
   - В вариантах `-option` агент обязан предложить явные пути разрешения конфликта (например: обновить OpenSpec и тест, скорректировать требование задачи или сохранить текущий контракт) и остановить запись до ответа оператора.
3. **Фиксация системного конфликта через `vrn agent friction -category spec_test_conflict` (`internal/agentcli/deskcmd/friction_cmd.go`).**
   - В перечень blameless-категорий CLI добавлена категория `spec_test_conflict` для безоценочного учёта противоречий между спецификацией и тестами без штрафа для исполнителя (в развитие [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md)).

### 3. Закрепление во встроенном скилле `skills/vernier/`

Правила принципа `A0-as-Oracle` и протокола `spec_test_conflict` включаются непосредственно в каталог встроенных инструкций:
- `skills/vernier/SKILL.md` — каскад блокеров, синтаксис `ask -reason spec_test_conflict` и категория `spec_test_conflict` в `friction`;
- `skills/vernier/references/verification-and-security.md` — разграничение `A0-as-Oracle` vs `LLM-as-Advisor` и пошаговый протокол escape hatch;
- `skills/vernier/references/openspec-and-adr.md` — порядок эскалации противоречий между OpenSpec, существующими тестами и задачей.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Разрешить LLM-ревьюеру переопределять красный вердикт A0 при «обосновании» в тексте | Воспроизводит уязвимость reward hacking и Self-Correction Illusion; размывает гарантии `tree_sha` и `test-guard`. | Жёсткий инвариант `A0-as-Oracle, LLM-as-Advisor`: A0 не переопределяется LLM. |
| Эскалировать конфликт обычным `ask` без флага `-reason` и отдельной категории `friction` | Конфликты спецификации и тестов смешиваются с обычными уточнениями, их невозможно детерминированно отфильтровать и аудировать. | Валидируемый `-reason spec_test_conflict` с маркером `[spec_test_conflict]` и blameless-категория `spec_test_conflict`. |
| Расширять wire-схему `/api/action` новым обязательным полем в этой же волне | Требует одновременной миграции сервера, OpenAPI и UI, повышая риск несовместимости клиентов. | Детерминированная разметка `[spec_test_conflict]` поверх существующего контракта `/api/action`. |

## Последствия и проверка

- **Положительные:** агент получает явный, нештрафуемый и машиночитаемый способ остановить работу при конфликте спецификации и тестов вместо обхода проверок; граница между детерминированным оракулом A0 и LLM-советником зафиксирована в ADR, C4-трассах и встроенном скилле.
- **Компромиссы:** разметка `[spec_test_conflict]` передаётся в теле вопроса `ask` для сохранения совместимости wire-контракта; серверный allowlist и CHECK-ограничение PostgreSQL для `friction` синхронизируются с новой CLI-категорией `spec_test_conflict` отдельной миграцией БД.
- **Способ проверки:**
  - `internal/agentcli/cmd_ask_test.go` — юнит-тесты на `-reason spec_test_conflict`, отказ на невалидном `-reason` и `friction -category spec_test_conflict`;
  - `internal/eval/evaluator_test.go` и `internal/gitcheck/testguard_test.go` — инварианты детерминированного слоя A0;
  - `go test -race -count=1 ./internal/agentcli/... ./skills/...`, `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Эмпирическая база (ImpossibleBench 2025, OpenAI Monitoring, Anthropic reward-hacking / sabotage evaluations, FORGE 2026) и смежные обзоры зафиксированы в досье [Фундамент харнесса: изолированная оценка, трассируемость, память и IFC-безопасность](../research/harness-eval-memory-and-ifc-foundations.md) и [Верификация человек-ИИ и criteria drift](../research/human-ai-verification-and-criteria-drift.md).
