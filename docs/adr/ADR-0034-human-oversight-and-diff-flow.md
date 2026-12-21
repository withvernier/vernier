---
status: accepted
affects_c4: [desk, desk-orchestration, model, ui-api, ui-desk, ui-kit, macos-shell]
capabilities: [desk-workbench, work-review]
---

# ADR-0034: Когнитивная эргономика надзора оператора — телеметрия Review Fatigue, Architectural Flow Order и Intent vs. Diff Drift

## Контекст

При параллельной работе нескольких кодовых агентов узким местом становится не скорость генерации кода, а внимание человека-оператора на этапах ревью `A2`/`A3`. Эмпирические исследования надзора человек–ИИ (automation bias, review fatigue и criteria drift; см. [Верификация человек–ИИ и criteria drift](../research/human-ai-verification-and-criteria-drift.md)) показывают два взаимосвязанных эффекта:

1. **Усталость надзора и «штамповка» одобрений (rubber-stamping).** При длинной серии быстрых одобрений подряд без пауз и без вмешательств оператор теряет чувствительность к дефектам, однако жёсткие блокирующие модальные окна или искусственные «рейтинги внимательности» превращают интерфейс в театр контроля и противоречат философии тишины интерфейса ([ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).
2. **Высокая когнитивная цена алфавитного диффа и скрытого дрейфа области.** Стандартный алфавитный порядок файлов перемешивает контракты, доменную логику, UI-адаптеры, тесты и сгенерированный шум (`*.sql.go`, `api/generated/`, lock-файлы), а выход правок за пределы согласованного плана (`allowed_paths`) или нетронутые плановые файлы остаются неочевидными до ручной сверки каждого пути.

Данное решение развивает [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0015](ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0028](ADR-0028-i18n-and-multilingual-docs.md), [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md) и [ADR-0033](ADR-0033-a0-oracle-and-escape-hatch.md).

## Решение

### 1. Телеметрия Review Fatigue в `TodayShiftOverlay` (`ActivityTimelineOversight`)

Сервер `vrn-desk` вычисляет детерминированную сводку когнитивной нагрузки смены (`ActivityTimelineOversight`) поверх фактических решений оператора в SQL-запросе `ActivityListOperatorDecisions` (`internal/desk/sql/queries/activity_timeline.sql`, кодогенерация `internal/desk/dbgen/activity_timeline.sql.go`) и возвращает её в поле `oversight` маршрута `GET /api/reports/activity-timeline` (`internal/desk/orchestration/reports/activity_timeline.go`, `internal/desk/orchestration/reports/activity_timeline_oversight.go`, схема `web/openapi.json` и `web/src/api/generated/model/activityTimelineOversight.ts`):

| Метрика | Правило расчёта (`ComputeActivityOversight`) |
| :--- | :--- |
| `decisions_total`, `approved_count`, `interventions_count` | Общее число решений смены, разделённое на одобрения (`approve`/`accept`/`merge`) и вмешательства (`return`/`reject`/`edit`/`override`/`veto`). |
| `intervention_rate` | Доля вмешательств `interventions_count / decisions_total` с округлением до `1e-4`. |
| `median_review_sec` | Медианная длительность ревью в секундах (с отсечением межсменных пауз `> 3600s`). |
| `fast_streak_max` | Максимальная серия подряд быстрых одобрений длительностью `< 15s`, обнуляемая любым вмешательством или длительным ревью. |
| `rubber_stamp_risk` | `high` при `fast_streak_max >= 5` либо при `decisions_total >= 8`, `intervention_rate == 0` и `median_review_sec < 20s`; `elevated` при `fast_streak_max >= 3` либо `decisions_total >= 4` и `median_review_sec < 25s`; иначе `low`. |
| `cooldown_recommended` | `true`, если `rubber_stamp_risk == "high"` либо в последние `60m` окна смены зафиксировано `>= 12` решений подряд без паузы `>= 5m`. |

В интерфейсе Sliding Desk (`web/src/features/desk/today-shift-overlay.tsx`, `web/src/features/desk/today-shift-oversight.tsx`) сводка отображается как спокойная неблокирующая карточка внутри оверлея «Сегодня» с полной локализацией во всех 9 языках (`web/src/lib/i18n/locales/en.json`, `web/src/lib/i18n/locales/ru.json` и ещё 7 локалей). Система не блокирует действия оператора, не начисляет штрафов и не строит синтетические «оценки качества человека».

### 2. Architectural Flow Order в дифф-листах Sliding Desk

Модуль `web/src/features/desk/sheets/diff-flow-order.ts` (`orderDiffFiles`, `groupOrderedDiffFiles`, `classifyDiffLayer`, `detectSubsystemGroup`, `isGeneratedNoise`) детерминированно упорядочивает файлы диффа в `DiffSheet` (`web/src/features/desk/sheets/diff-sheet.tsx`) по архитектурному потоку чтения сверху вниз:

1. **`contracts`** — спецификации OpenSpec, ADR, `openapi.json`, SQL-схемы и типы/контракты;
2. **`domain`** — прикладная и транзакционная логика (`internal/desk/orchestration/`, `internal/desk/transaction/`, `internal/desk/runtime/`, `internal/eval/`, `internal/gitcheck/`, `web/src/lib/`);
3. **`adapters`** — точки входа CLI, HTTP-адаптеры, UI-фичи/компоненты, `macos/`, `skills/`;
4. **`tests`** — все тестовые файлы (`_test.go`, `.test.ts/.tsx`, `.spec.ts/.tsx`, `e2e/`, `Tests.swift`, `web/test/`);
5. **`other`** — вспомогательные и прочие файлы, включая маркер механического шума (`*.sql.go`, `api/generated/`, `go.sum`, lock-файлы, минифицированные артефакты) с опцией сворачивания шума.

Внутри каждого слоя файлы группируются по подсистемам C4. Оператор в любой момент может переключить режим между `flow` (по архитектуре) и `alpha` (классический алфавитный порядок).

### 3. Баннер `Intent vs. Diff Drift`

Функция `analyzeIntentDrift` (`web/src/features/desk/sheets/diff-flow-order.ts`) и компонент `DiffDriftBanner` (`web/src/features/desk/sheets/diff-drift-banner.tsx`) сопоставляют фактические пути диффа с путями согласованного плана (`exact`, префикс каталога, glob `*`/`**`):

- При наличии плана (`hasPlan == true`) баннер отображает счётчики `inPlan`, `outOfPlan`, `missingFromDiff` и отдельно подсвечивает критические внеплановые зоны `highRiskOutOfPlan` (`openspec/`, `docs/adr/`, `sql/`, `migrations/`, `.github/workflows/`, сегменты `security`, `testguard`, `transaction`, слова `auth`, `eval`) с раскрытием списка путей и быстрым переходом к файлу.
- При отсутствии плана (`hasPlan == false`) баннер не генерирует ложных тревог дрейфа и показывает нейтральную сводку по архитектурным слоям.
- Подписи и статусы (`DIFF_FLOW_LABELS`) полностью локализованы для всех 9 поддерживаемых локалей (`en`, `ru`, `de`, `es`, `fr`, `ja`, `ko`, `pt-BR`, `zh-CN`) и доступны одинаково в браузере и нативной оболочке `Vernier.app` (`macos`).

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Жёсткая блокировка кнопки `Approve` на таймере cooldown | Создаёт раздражающее трение в экстренных ситуациях и провоцирует обход инструмента; нарушает принцип тихой точности ([ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)). | Неблокирующая информационная карточка `TodayShiftOversight` с прозрачными измеримыми порогами. |
| Переупорядочивание диффа и поиск дрейфа силами LLM | Недетерминировано, добавляет задержку и стоимость токенов, склонно к галлюцинациям по путям. | Детерминированная классификация слоёв и сопоставление glob/префиксов на клиенте. |
| Скрытие внеплановых файлов по умолчанию | Повышает риск пропустить нежелательную правку в критичной зоне. | Все файлы видны; сворачивается только явный механический шум, а внеплановые пути вынесены в `DiffDriftBanner`. |

## Последствия и проверка

- **Положительные:** оператор видит ритм собственной смены и риск «штамповки» без навязчивых барьеров, читает диффы от контрактов и домена к тестам и мгновенно замечает выход изменений за план или касание критичных путей.
- **Компромиссы:** эвристика слоёв опирается на каноническую структуру каталогов репозитория; файлы нестандартных путей попадают в слой `other`, но всегда остаются доступными в обоих режимах сортировки.
- **Способ проверки:**
  - `internal/desk/orchestration/reports/activity_timeline_test.go` — юнит-тесты `ComputeActivityOversight` (пустая смена, нормальный ритм, fast streak, большой объём без вмешательств, непрерывная сессия, отсечение межсменных пауз);
  - `web/src/features/desk/today-shift-chart.test.tsx` — рендеринг `TodayShiftOversight` и интеграция с `TodayShiftOverlay`;
  - `web/src/features/desk/sheets/diff-flow-order.test.tsx` — классификация слоёв, порядок `flow`/`alpha`, `analyzeIntentDrift`, критичные зоны, 9 локалей и рендеринг `DiffDriftBanner`.

## Исследовательские основания

Эмпирическая база по усталости ревью, automation bias и когнитивной эргономике проверки зафиксирована в досье [Верификация человек–ИИ и criteria drift](../research/human-ai-verification-and-criteria-drift.md).
