---
status: superseded
affects_c4: [coord, desk-transaction, desk-orchestration, ui-hq]
capabilities: [coordinator-waves, work-review]
---

# ADR-0043: Динамическая калибровка `A0–A4` (*Hedwig*) и адаптивный Anti-Rubber-Stamp Guard

> **Superseded by [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md).** Принцип *No Human Surveillance / Agent-First Deterministic Observability* полностью исключает отслеживание темпа кликов, усталости и «риска штамповки» человека. Калибровка Hedwig и `hedwig_policy` переориентированы на объективную надёжность агентов и проверок кода (`EvaluateAgentReliabilityGuard`).

## Контекст

Кумулятивная шкала управления `A0–A4` ([ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md)) и телеметрия Review Fatigue в `TodayShiftOverlay` ([ADR-0034](ADR-0034-human-oversight-and-diff-flow.md)) решают задачу прозрачного контроля, но до этого изменения работали раздельно: базовая калибровка `ComputeAutonomyCalibration` учитывала только счётчики делегированных решений и переопределений, не реагируя на инциденты `Evaluator`/`test-guard`, всплески конфликтов спецификаций и тестов (`spec_test_conflict`), высокую долю возвратов и усталость оператора (`rubber_stamp_risk`, `cooldown_recommended`).

При накоплении усталости (быстрая серия одобрений без вмешательств) наибольший риск представляет автоматическое или машинальное прохождение критичных решений (`risk=high`, гейт `A3`, спецификации OpenSpec, ADR, Evaluator, безопасность, миграции БД и `testguard`). Нужен детерминированный механизм, который поэтапно калибрует рекомендации по уровню контроля и fail-closed тормозит авто-делегирование при риске штамповки без автоэскалации `control_level` без согласия оператора.

Данное решение развивает [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md) и [ADR-0034](ADR-0034-human-oversight-and-diff-flow.md).

## Решение

### 1. Детерминированная пошаговая калибровка *Hedwig* (`EvaluateHedwigCalibration`)

В пакете `internal/desk/coord` (`internal/desk/coord/hedwig.go`) введены структуры `HedwigSignals`, `HedwigCalibrationAdvice` и функция `EvaluateHedwigCalibration(sig HedwigSignals)`, вычисляющая рекомендацию строго с шагом `+/-1` уровень в пределах `a0..a4` без автоматического изменения сохранённого `control_level`:

| Приоритет | Условие сигналов (`HedwigSignals`) | Направление (`Direction`) | Код причины (`ReasonCode`) |
| :--- | :--- | :--- | :--- |
| `1` | `EvalFailures > 0` или `TestGuardFindings > 0` | `demote` (на `a0` — `hold`) | `eval_or_guard_incident` |
| `2` | `SpecTestConflicts >= 2` | `demote` (на `a0` — `hold`) | `spec_conflict_spike` |
| `3` | `RecentDecisions >= 4` и доля возвратов `RecentReturns / RecentDecisions >= 35%` | `demote` (на `a0` — `hold`) | `high_return_rate` |
| `4` | Активен тормоз штамповки (`RubberStampRisk == "high"` или `CooldownRecommended == true`) | На `a3`/`a4` — `demote` на 1 ступень; на `a0..a2` — `hold` с блокировкой повышения (`AntiRubberStampActive = true`) | `rubber_stamp_brake` |
| `5` | `CleanStreak >= 8`, нулевые возвраты, ошибки Evaluator, находки `test-guard` и конфликты, `RubberStampRisk == "low"` | `promote` на 1 ступень (на `a4` — `hold`) | `clean_streak_ready` |
| `6` | Все остальные стабильные сочетания | `hold` | `balanced` |

Некорректный или пустой `CurrentLevel` нормализуется fail-closed в `a0`.

### 2. Адаптивный Anti-Rubber-Stamp Guard и композиция с гейтом автономии

Функция `EvaluateAntiRubberStamp(sig, risk, gate, touchedPaths)` (`internal/desk/coord/hedwig.go`) возвращает `AntiRubberStampCheck{RequireDeliberateConfirm, BlockAutoDelegation, PromptReason}`. Страж активируется только когда одновременно:

1. зафиксирован риск штамповки (`RubberStampRisk == "high"`) либо рекомендована пауза (`CooldownRecommended == true`);
2. решение несёт повышенный риск: `risk == "high"`, гейт `A3` или изменение критичных путей (`openspec`, `docs/adr`, `internal/eval`, `internal/security`, сегменты `sql/migrations`, `testguard`).

В `internal/desk/coord/autonomy.go` добавлена композиционная точка входа `EvaluateAutonomyGateWithHedwig(cfg, in, sig, touchedPaths) (AutonomyDecision, AntiRubberStampCheck)`:

- сначала выполняется стандартный `EvaluateAutonomyGate(cfg, in)` со всеми обязательными проверками `A0`;
- пути из `in.Paths` и `touchedPaths` объединяются, для `item_kind == "critical"` этап принудительно классифицируется как `A3`;
- если базовый гейт вернул `Allowed == true`, но `AntiRubberStampCheck.BlockAutoDelegation == true`, решение fail-closed переводится в `Allowed = false` с добавлением блокера `anti_rubber_stamp_guard` в `Reason`, `Blockers` и `GateSnapshot.Blockers`;
- на низкорисковых некритичных решениях авто-делегирование не блокируется, а при неактивном риске штамповки поведение полностью совпадает с `EvaluateAutonomyGate`.

### 3. Боевое подключение живых сигналов в транзакционные гейты A2/A3 (`hedwig_signals.go`)

В транзакционном слое Desk (`internal/desk/transaction/hedwig_signals.go`, `autonomy.go`, `work_plan.go`, `work_submit.go`) функция `loadLiveHedwigSignals` собирает историю операторских решений за активное окно смены (best-effort, без блокировки при недоступности выборки), вычисляет длительность ревью, серию быстрых одобрений, `RubberStampRisk` и `CooldownRecommended` и передаёт живой `coord.HedwigSignals` в `evaluateAutonomyGateWithLiveHedwig` -> `coord.EvaluateAutonomyGateWithHedwig`. Таким образом, Anti-Rubber-Stamp Guard работает в боевых гейтах одобрения планов (A2) и критичных/высокорисковых результатов (A3), что подтверждено интеграционным тестом PG17 `TestHedwigEvaluateAutonomyGateWithLiveSignalsPG17` в `internal/desk/transaction/hedwig_signals_test.go`.

### 4. Живая сводка калибровки в `GET /api/coordinator/autonomy` и размещение в UI

В слое оркестрации Desk (`internal/desk/orchestration/coordination/autonomy_hedwig.go`, `internal/desk/orchestration/coordination/autonomy.go`) ответ `GET /api/coordinator/autonomy` расширен полем `hedwig` (`HedwigLiveSummary`):

- **12-часовое окно смены:** `loadHedwigLiveSummary` в режиме best-effort запрашивает операторские решения через `ActivityListOperatorDecisions` за последние 12 часов (`hedwigLiveShiftWindow = 12 * time.Hour`) и передаёт выборку вместе с `AutonomyCalibrationStats` в `ComputeHedwigLiveSummary`.
- **Метрики и коды деградации:** `HedwigLiveSummary` возвращает `decision_count`, `return_count`, `agreement_rate`, `false_positive_rate`, `rubber_stamp_rate`, `rubber_stamp_risk`, `median_review_sec`, `cooldown_recommended`, `suggested_level`, `direction`, флаг `degraded` и машинные коды `reasons` (`rubber_stamp_high`, `cooldown_recommended`, `high_return_rate`, `high_override_rate` и коды понижения из `coord.EvaluateHedwigCalibration`).
- **Безопасный fallback при 0 решений:** при пустой истории решений за окно смены или ошибке чтения `ComputeHedwigLiveSummary` возвращает нейтральную сводку (`decision_count: 0`, `degraded: false`, `rubber_stamp_risk: "low"`, `direction: "hold"` и `suggested_level`, равный нормализованному текущему уровню), не создавая ложных тревог деградации.
- **Чистая верхняя панель и диагностика во вкладке «Сегодня»:** верхняя панель `ControlLevelSwitcher` (`web/src/features/coordinator/control-level-switcher.tsx`) намеренно оставлена чистой — без отдельного бейджа *Hedwig* рядом с переключателем `A0-A4`, чтобы не создавать визуальный шум в шапке рабочего стола (рядом с переключателем отображается только компактный счётчик недавних авто-решений при их наличии). Диагностика усталости ревьюера (`Review Fatigue`) и калибровки ревью сосредоточена во вкладке «Сегодня» (`TodayShiftOverlay`), при этом живая сводка `hedwig` (`HedwigLiveSummary`) остаётся доступной через `GET /api/coordinator/autonomy`.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Автоматически переключать `control_level` при рекомендации *Hedwig* | Нарушает операторский суверенитет из [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md) и создаёт непредсказуемые скачки политики. | Чистая рекомендательная функция `EvaluateHedwigCalibration` с шагом `+/-1` и отдельный fail-closed guard в точке принятия решения. |
| Блокировать все делегированные решения (включая `risk=low`) при `CooldownRecommended` | Избыточная блокировка рутинных безопасных решений создаёт дополнительную усталость оператора. | Адресный `EvaluateAntiRubberStamp`, блокирующий авто-делегирование строго на `risk=high`, гейте `A3` и критичных путях. |
| Разрешать скачок сразу с `a4` на `a0` или с `a0` на `a2` | Резкие переходы без пошаговой калибровки приводят к осцилляции уровня контроля. | Жёсткое ограничение шага `stepControlLevel(cur, +/-1)` в границах `a0..a4`. |
| Выносить отдельный бейдж калибровки *Hedwig* в верхнюю панель `ControlLevelSwitcher` | Создаёт постоянный визуальный шум в шапке и дублирует телеметрию смены. | Оставить `ControlLevelSwitcher` чистым, отдавать `HedwigLiveSummary` в `GET /api/coordinator/autonomy`, а диагностику усталости и калибровки ревью сосредоточить в `TodayShiftOverlay`. |

## Последствия и проверка

- **Положительные:** компонент `coord` объединяет сигналы качества проверок (`eval`, `test-guard`, `spec_test_conflict`, возвраты) и телеметрию когнитивной нагрузки в единую детерминированную модель калибровки и fail-closed защиты от штамповки на критичных решениях без новых C4-рёбер.
- **Компромиссы:** пороговые константы (`hedwigPromoteMinStreak = 8`, `hedwigHighReturnRatePct = 35`, `hedwigMinReturnDecisions = 4`, `hedwigSpecConflictSpike = 2`) зафиксированы в коде и требуют согласованного обновления тестов при изменении.
- **Способ проверки:**
  - `internal/desk/coord/hedwig_test.go` — тесты `TestEvaluateHedwigCalibrationPromoteAndCeiling`, `TestEvaluateHedwigCalibrationDemoteAndFloor`, `TestEvaluateHedwigCalibrationRubberStampBrake`, `TestEvaluateHedwigCalibrationHoldBoundaries`, `TestEvaluateAntiRubberStamp`;
  - `internal/desk/coord/autonomy_test.go` — тест `TestEvaluateAutonomyGateWithHedwig`;
  - `internal/desk/orchestration/coordination/autonomy_hedwig_test.go` — тесты `TestComputeHedwigLiveSummaryEmptyNeverDegraded`, `TestComputeHedwigLiveSummaryHealthyAndPromote`, `TestComputeHedwigLiveSummaryDegradedRubberStampAndReturns`, `TestAutonomyStatusEndpointIncludesHedwigSummary`;
  - `go test -race -count=1 ./internal/desk/coord/...`, `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Подход опирается на исследования калибровки доверия, критериального дрейфа и когнитивной нагрузки ревьюера в досье [Верификация человек-ИИ и дрейф критериев](../research/human-ai-verification-and-criteria-drift.md) и [ADR-0034](ADR-0034-human-oversight-and-diff-flow.md).
