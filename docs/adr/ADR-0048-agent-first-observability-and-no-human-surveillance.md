---
status: accepted
affects_c4: [coord, desk-transaction, desk-orchestration, model, ui-api, ui-desk, ui-hq, ui-kit]
capabilities: [coordinator-waves, desk-workbench, work-review]
---

# ADR-0048: Принцип *No Human Surveillance* и агент-ориентированная детерминированная наблюдаемость (*Agent-First Deterministic Observability*)

> **Supersedes [ADR-0043](ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)** и выводит из эксплуатации раздел 1 [ADR-0034](ADR-0034-human-oversight-and-diff-flow.md).

## Контекст

Ранее [ADR-0034](ADR-0034-human-oversight-and-diff-flow.md) (раздел 1) и [ADR-0043](ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md) ввели метрики скорости операторских кликов (`median_review_sec`, `fast_streak_max`), классификацию «риска штамповки» человека (`rubber_stamp_risk`), рекомендации паузы (`cooldown_recommended`) и привязанный к ним `Anti-Rubber-Stamp Guard`.

На практике слежка за темпом действий человека-оператора противоречит философии Vernier ([ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0046](ADR-0046-orthogonal-autonomy-axes.md), [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md)):

1. **Vernier — измерительный прибор для агентов и кода, а не система наблюдения за человеком.** Быстрое одобрение человеком очевидного низкорискового изменения после зелёного оракула `A0` — штатный рабочий сценарий, а не дефект внимания.
2. **Ложные срабатывания и подмена объекта контроля.** Измерение времени между кликами оператора в браузере смешивает реальные сбои качества кода с рабочим ритмом владельца репозитория, подталкивая к обходу инструмента.
3. **Истинный источник риска — поведение агентов и верифицируемые артефакты.** Исследовательские концепты контроля надёжности имеют практическую ценность тогда, когда применяются строго к агентам, их коду, диффам и проверкам `A0`.

Данное решение заменяет (*supersedes*) [ADR-0043](ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md), выводит из эксплуатации раздел 1 [ADR-0034](ADR-0034-human-oversight-and-diff-flow.md) (сохраняя разделы 2 и 3 — Architectural Flow Order и Intent vs. Diff Drift) и развивает [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0033](ADR-0033-a0-oracle-and-escape-hatch.md), [ADR-0046](ADR-0046-orthogonal-autonomy-axes.md) и [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md).

## Решение

### 1. Принцип *No Human Surveillance*

Vernier **никогда** не измеряет, не хранит и не интерпретирует поведенческую телеметрию человека-оператора: скорость кликов, длительность чтения диффа, серии быстрых одобрений, субъективную «усталость» или «риск штамповки» человека. Из кодовой базы, SQL-запросов (`internal/desk/sql/queries/activity_timeline.sql`), OpenAPI (`web/openapi.json`), веб-интерфейса (`web/src/features/desk/today-shift-overlay.tsx`) и локалей удаляются все структуры, SQL-выборки и карточки UI, собиравшие тайминги решений человека.

### 2. Перенос исследовательских концептов строго на агентов и артефакты (*Agent-First Deterministic Observability*)

| Исследовательский концепт | Запрещённая проекция на человека | Каноническая агент-ориентированная проекция в Vernier |
| :--- | :--- | :--- |
| **Rubber-stamping** | Оценка скорости кликов оператора | Выявление blind-edits, ослабления тестов (`test-guard`) и формального саморевью агента |
| **Fatigue / Cooldown** | Таймер перерыва и «усталость» ревьюера | Детекция *context rot* и *thrashing* агента (`LoopDetector`, провалы диспатчей) + авто-компакция сессии |
| **Claim-to-Evidence** | Проверка «внимательности» человека | Детерминированная сверка заявлений агента с фактами Git, `tree_sha`, AST и изолированного `Evaluator` (`A0`) |
| **Trust Calibration** | «Рейтинг» или тормоз оператора | Объективная калибровка надёжности профилей агентов и сдвигов кода (возвраты, провалы проверок, конфликты спецификаций и чистые серии) |

### 3. Объективная калибровка Hedwig и `EvaluateAgentReliabilityGuard`

В пакете `internal/desk/coord` (`internal/desk/coord/hedwig.go`, `internal/desk/coord/autonomy.go`, `internal/desk/coord/autonomy_orthogonal.go`) калибровка *Hedwig* очищается от человеческих метрик и работает исключительно по объективным сигналам агента и кода (`HedwigSignals`):

- `EvalFailures` — провалы проверок и сбои агентских запусков в окне смены;
- `TestGuardFindings` — непокрытые waiver-ом срабатывания AST `test-guard`;
- `SpecTestConflicts` — открытые конфликты `spec_test_conflict`;
- `RecentDecisions`, `RecentReturns` — объём недавних решений и доля возвратов результатов агента;
- `CleanStreak` — чистая серия без возвратов, переопределений и инцидентов проверок.

Пошаговая калибровка `EvaluateHedwigCalibration` сохраняет ограничение шага `+/-1` в пределах `a0..a4` без автоматического повышения автономности. Новая чистая функция `EvaluateAgentReliabilityGuard(signals HedwigSignals, riskLevel string)` блокирует авто-делегирование (`AgentReliabilityGuardReasonCode = "agent_reliability_guard"`) при наличии объективных сбоев (`EvalFailures > 0`, `TestGuardFindings > 0`, `SpecTestConflicts > 0` или `RecentReturns / RecentDecisions >= 35%` при `RecentDecisions >= 4`) для не-низкорисковых решений, критического гейта `A3` и защищённых/критичных путей (`riskpath.Protected` и критичные префиксы/сегменты).

В композиции `EvaluateAutonomyGateWithHedwig` политика `hedwig_policy` (`off | warn | pause` из [ADR-0046](ADR-0046-orthogonal-autonomy-axes.md)) управляет реакцией именно на `EvaluateAgentReliabilityGuard`: отключение (`off`), запись предупреждения в аудит (`warn`) или fail-closed пауза авто-делегирования (`pause`).

### 4. Живые сигналы и сводка `HedwigLiveSummary`

- В транзакционном слое (`internal/desk/transaction/hedwig_signals.go`, `internal/desk/transaction/autonomy.go`) `LoadLiveHedwigSignals` читает исключительно объективные сигналы агента и кода из существующих SQL-запросов (`ActivityListReturnedDecisions`, `ActivityListTestGuardFailures`, `ActivityListFailedDispatches`, `FrictionListReports`, `ActivityListWorkRuns`, `AutonomyCalibrationCounts`) без чтения таймингов кликов оператора.
- В оркестрации (`internal/desk/orchestration/coordination/autonomy_hedwig.go`, `internal/desk/orchestration/coordination/autonomy_settings.go`) `HedwigLiveSummary` в ответе `GET /api/coordinator/autonomy` возвращает только объективные поля надёжности агента (`decision_count`, `recent_returns`, `eval_failures`, `test_guard_findings`, `spec_test_conflicts`, `clean_streak`, `agreement_rate`, `false_positive_rate`, `suggested_level`, `direction`, `recommendation`, `degraded`, `reasons`).

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Оставить Review Fatigue в UI за флагом настроек | Сохраняет в ядре и SQL-схеме саму механику слежки за человеком, противореча принципу *No Human Surveillance* и [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md). | Полное удаление слежки за человеком из Go, SQL, OpenAPI, UI и локалей. |
| Полностью удалить `hedwig_policy` из контракта API | Ломает совместимость ортогональных осей [ADR-0046](ADR-0046-orthogonal-autonomy-axes.md) и параллельных контрактов управления автономностью. | Сохранить `hedwig_policy` (`off \| warn \| pause`), переориентировав его строго на объективные сигналы надёжности агента и кода (`EvaluateAgentReliabilityGuard`). |

## Последствия и проверка

- **Положительные:** устранены ложные блокировки из-за темпа работы оператора, код и OpenAPI очищены от слежки за человеком, а `hedwig_policy` защищает критичные пути при реальных провалах проверок агента (`test-guard`, сбои запусков, `spec_test_conflict`, серия возвратов).
- **Компромиссы:** удалены устаревшие поля `oversight` в `GET /api/reports/activity-timeline` и человеческие поля в `HedwigLiveSummary`; API-клиенты перегенерированы через `make generate-api`.
- **Способ проверки:**
  - `internal/desk/coord/hedwig_test.go` — `TestEvaluateHedwigCalibrationPromoteAndCeiling`, `TestEvaluateHedwigCalibrationDemoteAndFloor`, `TestEvaluateHedwigCalibrationHoldBoundaries`, `TestEvaluateAgentReliabilityGuard`;
  - `internal/desk/coord/autonomy_test.go` — `TestEvaluateAutonomyGateWithHedwig`, `TestOrthogonalAutonomyAxesAndLease`;
  - `internal/desk/transaction/hedwig_signals_test.go` — `TestHedwigEvaluateAutonomyGateWithLiveSignalsPG17`, `TestMaybeAutoApproveCriticalWiresLiveHedwigAndOrthogonalPolicyPG17`;
  - `internal/desk/orchestration/coordination/autonomy_hedwig_test.go` — `TestComputeHedwigLiveSummaryEmptyNeverDegraded`, `TestComputeHedwigLiveSummaryHealthyAndPromote`, `TestComputeHedwigLiveSummaryDegradedAgentReliabilityAndReturns`, `TestChiefAndA4WireLiveHedwigPolicies`;
  - `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.
