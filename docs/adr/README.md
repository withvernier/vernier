# Архитектурные решения Vernier

Номера действуют в пределах репозитория. Совпадение номера с другой системой не означает преемственности решения. В реестре 35 решений: все 35 в статусе `accepted`, 0 в статусе `proposed` (ADR-0012, ADR-0017, ADR-0021 и ADR-0024 дополнены решениями ADR-0018, ADR-0025, ADR-0029, ADR-0031, ADR-0032, ADR-0033, ADR-0034 и ADR-0035). Приёмка реализации задачи сама по себе не меняет статус ADR.

| Решение | Статус | Какой вопрос закрывает |
|---|---|---|
| [ADR-0001](ADR-0001-git-and-decisions.md) | `accepted` | Почему приёмка и включение в Git проверяются раздельно |
| [ADR-0002](ADR-0002-part-review.md) | `accepted` | Как сохранить принятую часть при пересмотре соседней |
| [ADR-0003](ADR-0003-worktree-boundary.md) | `accepted` | Кто останавливает запись и что гарантирует сервер |
| [ADR-0004](ADR-0004-inbox-recovery.md) | `accepted` | Как возобновить работу без потери полученных ответов |
| [ADR-0005](ADR-0005-versioned-contracts.md) | `accepted` | Как доказать совпадение требований в письме и коммите |
| [ADR-0006](ADR-0006-hooks-and-cli-split.md) | `accepted` | Контур хуков безопасности, AST-guard и разделение `vrn` и `vrn agent` |
| [ADR-0007](ADR-0007-contactless-merge-and-sync.md) | `accepted` | Бесконтактное 3-way слияние, `updateCheckout` и `merge-sync` |
| [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md) | `accepted` | Изолированный Evaluator по `tree_sha`, Spec-Driven PBT и RETRACE против reward hacking |
| [ADR-0009](ADR-0009-spec-traceability-ambiguity-and-decay.md) | `accepted` | Иерархическая трассировка `REQ-*`/`SCN-*`, L1-линтер неоднозначностей и анти-decay |
| [ADR-0010](ADR-0010-context-folding-and-bitemporal-memory.md) | `accepted` | Effective Context Budget, Context-Folding, Provenance-память и би-темпоральный граф |
| [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md) | `accepted` | Двумерный IFC (`integrity × confidentiality`), монотонное `PreToolUse` и карантинные spokes |
| [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md) | `accepted` | Risk-Proportional Decision Cockpit: калибровка доверия L0–L4 и захват criteria drift |
| [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md) | `accepted` | Как принимать внешние письма и сообщения AI, не отравляя контекст и не теряя противоречия |
| [ADR-0014](ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md) | `accepted` | Единый двунаправленный граф реальности (`RealityGraph`), эпистемические уровни рёбер и анти-хаб прунинг |
| [ADR-0015](ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md) | `accepted` | Вход с любой вершины графа, прогрессивная полнота в Sliding Desk, интерактивный C4 и двухлинзовый граф (`G`) |
| [ADR-0016](ADR-0016-temporal-reality-drift-and-collision-radar.md) | `accepted` | Временная модель графа: событийный дрейф, эволюция имён, охлаждение `≠`, compaction и радар коллизий |
| [ADR-0017](ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md) | `accepted` | Настоящий догфудинг (`agy` protojson и Git-хуки), операторский `vrn pair` и внеполосный наблюдатель `main` |
| [ADR-0018](ADR-0018-vernier-rebrand.md) | `accepted` | Полный жёсткий ребрендинг системы в Vernier (`vrn`, `vrn-desk`, `VRN-N`, `X-VRN-*`, `~/.vernier`) без legacy-алиасов |
| [ADR-0019](ADR-0019-zero-config-postgres-and-demo.md) | `accepted` | Zero-config запуск `vrn demo` / `vrn-desk` с 5-уровневым резолвером и верифицированным кэшем PostgreSQL 17 |
| [ADR-0020](ADR-0020-macos-desktop-app-and-dmg.md) | `accepted` | Единое нативное приложение macOS (`Vernier.app`), упаковка в `.dmg` с переносимым PG17 и быстрый контур `macos-sync` |
| [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md) | `accepted` | Трёхконтурная архитектура Агента-Координатора (Chief of Staff), Quarantined Intake Spoke (0 тулов), Event Coalescer и Action Cards |
| [ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md) | `accepted` | Полиглотный AST-движок на `gotreesitter` (Java 21 / Spring, Swift, TS/JS, Kotlin, Python, Rust) и 5-компонентная C4-декомпозиция UI |
| [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md) | `accepted` | Crash-Only устойчивость, телеметрия `skill_sha`, честный friction без Goodhart-гейминга, карантинный `research` и полиглотный `vrn agent code` |
| [ADR-0024](ADR-0024-agent-dx-and-risk-proportional-autonomy.md) | `accepted` | Agent DX без иллюзий, устранение Harness Tax (W1–W3), ускорение PG17 и регулятор автономии Autonomy Dial (LOA 5–7) |
| [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md) | `accepted` | Философия ремесла Vernier: «Без иллюзий», честность формы, тишина интерфейса (Quiet Precision) и нулевой театр безопасности |
| [ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md) | `accepted` | Встроенный гибридный RAG в PostgreSQL 17 заменяет внешний OpenViking SDK и CTX Hub (двухэтапное удаление) |
| [ADR-0027](ADR-0027-open-world-verification-observability-and-discovery.md) | `accepted` | Открытый мир верификации: честная наблюдаемость (`observed/not_observed/unknown`), применимость доказательств и разделение Discovery и Delivery |
| [ADR-0028](ADR-0028-i18n-and-multilingual-docs.md) | `accepted` | Двухуровневая матрица локализации (EN/RU + Tier 2), стабильность машинных полей API и мультиязычный портал VitePress |
| [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md) | `accepted` | Разделение шкал L0-L2 и A0-A4, единый Control Level (A0/A1/A2/A3/A4), opt-in делегирование A3/A4 при обязательных проверках A0 и делегирование решений Chief Coordinator с override и калибровкой доверия |
| [ADR-0030](ADR-0030-guided-onboarding-and-project-bootstrap.md) | `accepted` | Как проверить окружение при открытии проекта и отдельно подтвердить настройку репозитория |
| [ADR-0031](ADR-0031-desk-package-boundaries.md) | `accepted` | Как выделять пакеты Desk, сохраняя общую транзакцию и изоляцию тестовых баз |
| [ADR-0032](ADR-0032-acp-transport-and-coordinator-client.md) | `accepted` | Поэтапное внедрение транспорта Agent Client Protocol (ACP) и листового stdlib-клиента Координатора |
| [ADR-0033](ADR-0033-a0-oracle-and-escape-hatch.md) | `accepted` | Принцип A0-as-Oracle, роль LLM-as-Advisor и blameless Escape Hatch `spec_test_conflict` |
| [ADR-0034](ADR-0034-human-oversight-and-diff-flow.md) | `accepted` | Когнитивная эргономика надзора: телеметрия Review Fatigue в `TodayShiftOverlay`, Architectural Flow Order и баннер `Intent vs. Diff Drift` |
| [ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md) | `accepted` | Протокол координации параллельных волн: `Shared Convention Block`, диагностика перекрытий (`exact`/`nested`/`glob`) и DAG-слои |

## Когда создавать запись

Нужна новая ADR, если решение затрагивает несколько компонентов или меняет границу полномочий, источник истины, модель хранения либо совместимость. Уточнение формулировки в одном письме само по себе этого не требует.

Добавьте обычный файл ADR-NNNN-slug.md по образцу [ADR-0005](ADR-0005-versioned-contracts.md). Укажите статус, компоненты из [манифеста](../../openspec/architecture.yaml) и возможности из [OpenSpec](../../openspec/README.md). Опишите контекст, варианты, выбранный подход, последствия и способ проверки.

Чтобы изменить принятое решение, свяжите новую запись со старой ссылками в тексте. Зафиксируйте решение владельца и обновите статусы в отдельном согласованном изменении. Не удаляйте старый документ. Для чтения доступны `vrn agent adr list`, `vrn agent adr show ADR-0003` и `vrn agent arch trace ADR-0003`.

### Какие границы проверить перед изменением

Во втором столбце даны ссылки на реализацию, в третьем — на тесты. Например, чтобы воспроизвести сбой между обновлением ветки и записью подтверждения в PostgreSQL, выполните из корня проекта `go test ./internal/desk/orchestration/integration -run ^TestMergeRecoversProof$ -count=1`.

| Решение | Где проходит граница | Проверка |
|---|---|---|
| [ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md) | [Конвенции и диагностика волн](../../internal/desk/runtime/wave_convention.go) строят детерминированный `Shared Convention Block`, проверяют перекрытия `exact`/`nested`/`glob` и раскладывают конфликты на DAG-слои до [транзакции волны](../../internal/desk/transaction/wave.go). | [Тесты волн](../../internal/desk/runtime/wave_convention_test.go) и [транзакционные тесты](../../internal/desk/transaction/wave_test.go) проверяют порядконезависимость блока, перекрытия и `SuggestedLayers`. |
| [ADR-0034](ADR-0034-human-oversight-and-diff-flow.md) | [Телеметрия смены](../../internal/desk/orchestration/reports/activity_timeline_oversight.go) вычисляет Review Fatigue без блокирующих модалок; [дифф-поток](../../web/src/features/desk/sheets/diff-flow-order.ts) сортирует слои и выявляет дрейф плана. | [Тесты oversight](../../internal/desk/orchestration/reports/activity_timeline_test.go) и [тесты Diff Flow](../../web/src/features/desk/sheets/diff-flow-order.test.tsx) проверяют пороги `rubber_stamp_risk`, `cooldown_recommended`, слои и `highRiskOutOfPlan`. |
| [ADR-0033](ADR-0033-a0-oracle-and-escape-hatch.md) | [Команда `ask`](../../internal/agentcli/deskcmd/cmd_ask.go) валидирует `-reason` и размечает `[spec_test_conflict]`; [команда `friction`](../../internal/agentcli/deskcmd/friction_cmd.go) принимает blameless-категорию `spec_test_conflict`. | [Тесты CLI](../../internal/agentcli/cmd_ask_test.go) проверяют `-reason spec_test_conflict`, отказ на невалидном `-reason` и `friction` с `spec_test_conflict`. |
| [ADR-0032](ADR-0032-acp-transport-and-coordinator-client.md) | [Листовой ACP-клиент](../../internal/coordinator/acp/client.go) изолирован от Координатора и отклоняет запросы разрешений по умолчанию (fail-closed). | [Тесты клиента и подпроцесса](../../internal/coordinator/acp/client_test.go) проверяют отказ без обработчика, очистку секретов, завершение `-pgid` и отсутствие утечек горутин. |
| [ADR-0030](ADR-0030-guided-onboarding-and-project-bootstrap.md) | [Диагностика проекта](../../internal/desk/orchestration/coordination/onboarding.go) отделена от его настройки. | [Запрос статуса](../../internal/desk/orchestration/coordination/onboarding_test.go) оставляет рабочее дерево чистым и домашний каталог теста пустым. |
| [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md) | [Desk проверяет полномочия координатора](../../internal/desk/coord/autonomy.go) для каждого решения. | [На уровнях A0–A2](../../internal/desk/orchestration/coordination/autonomy_control_test.go) критический вопрос A3 остаётся строго за оператором; при явном выборе оператором A3 или A4 критические гейты A3 могут делегироваться Координатору, тогда как детерминированные проверки A0 остаются обязательными. |
| [ADR-0003](ADR-0003-worktree-boundary.md) | [Разрешение на запись](../../internal/desk/transaction/writecheck.go) привязано к активному запуску и рабочей копии. | [После передачи работы](../../internal/desk/transaction/writecheck_test.go) прежний запуск теряет право записи. |
| [ADR-0005](ADR-0005-versioned-contracts.md) | [Vernier сверяет документы плана](../../internal/gitcheck/pinned.go) по дереву предъявленного коммита. | [Восстановление файлов в рабочей копии](../../internal/desk/transaction/openspec_test.go) не скрывает подмену в коммите. |
| [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md) | [Evaluator](../../internal/eval/evaluator.go) проверяет состояние изолированной копии после команды. | [Новый неотслеживаемый файл](../../internal/eval/evaluator_test.go) делает проверку неуспешной даже при нулевом коде выхода. |
| [ADR-0002](ADR-0002-part-review.md) | [Desk сохраняет решения](../../internal/desk/transaction/decisions.go) для конкретных версий частей. | [Устаревший запрос в наборе](../../internal/desk/orchestration/integration/decisions_test.go) приводит к отказу всей операции `decide`. |
| [ADR-0001](ADR-0001-git-and-decisions.md) | [Наблюдатель Git](../../internal/desk/orchestration/integration/gitwatch.go) подтверждает включение принятого SHA в целевую ветку. | [При сбое записи подтверждения](../../internal/desk/orchestration/integration/merge_test.go) задача остаётся в `merge_due`. Повторная сверка восстанавливает подтверждение без второго слияния. |
| [ADR-0004](ADR-0004-inbox-recovery.md) | [Клиент хранит позицию чтения](../../internal/agentcli/delivery/cursor.go) отдельно для каждого проекта и потребителя. | [Команда `ack`](../../cmd/vrn-agent/inbox_test.go) отклоняет курсор другого потребителя или проекта. |
