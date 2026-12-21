---
status: accepted
affects_c4: [ui-api, ui-desk]
capabilities: [desk-workbench]
---

# ADR-0045: Виртуальный Working-Set View (Dual Projection) поверх `RealityGraph`

## Контекст

`RealityGraph` ([ADR-0014](ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0015](ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md)) объединяет все 24 компонента C4, 45 ADR, 8 спецификаций OpenSpec, задачи, планы, диффы, сигналы и тезисы. По мере роста проекта полный граф в `GraphOverlay` становится визуально перегруженным: во время работы над конкретной задачей оператору важно мгновенно видеть локальный рабочий контекст — саму задачу, её непосредственных 1-hop соседей, затронутые C4-компоненты и управляющие ими ADR и OpenSpec — без разрушения или потери полного графа проекта.

Подход *Dual Projection* (двойная проекция: полный граф реальности как неизменяемый источник истины и лёгкая виртуальная проекция рабочего набора поверх него) позволяет мгновенно переключаться между фокусом задачи и панорамой архитектуры, сохраняя честный счётчик скрытых фоновых узлов.

Данное решение развивает [ADR-0014](ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0015](ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md) и [ADR-0028](ADR-0028-i18n-and-multilingual-docs.md).

## Решение

### 1. Чистая BFS-проекция рабочего набора (`web/src/lib/reality-graph/working-set.ts`)

В компоненте `ui-api` добавлен детерминированный модуль `web/src/lib/reality-graph/working-set.ts` с двумя ключевыми функциями:

- `computeWorkingSetProjection(graph, seedNodeIds, opts)`:
  - определяет начальные узлы (`seeds`): использует валидные переданные `seedNodeIds` (в отсортированном порядке) либо, при пустом списке и `includeActiveWork !== false`, автоматически собирает все активные неархивированные и незакрытые узлы `task`/`work` (исключая терминальные статусы `archived`, `closed`, `completed`, `done`, `merged` и др.);
  - выполняет детерминированный ненаправленный BFS на глубину `hops` (по умолчанию `1`) по отсортированным спискам смежности без зацикливания;
  - при `hops >= 1` выполняет 2-й шаг архитектурного обогащения: для каждого попавшего в рабочий набор узла `c4_component` включает всех его непосредственных соседей видов `adr` и `openspec`, чтобы архитектурные ограничения оставались видимыми рядом с задачей;
  - возвращает `WorkingSetProjection` (`visibleNodeIds`, `hiddenNodeCount`, `totalNodeCount`, `seedCount`, `countsByKind`, `hasSeeds`).
- `filterGraphToWorkingSet(graph, projection)`:
  - строит новый экземпляр `RealityGraph`, не мутируя исходный граф;
  - сохраняет только узлы из `projection.visibleNodeIds` и внутренние рёбра, у которых оба конца принадлежат рабочему набору, пересчитывая `adjByNodeId`, `outDegreeByNodeId`, `activeDegreeByNodeId` и `c4Nodes` при сохранении `adrMediation`.

### 2. Интеграция в `GraphOverlay` и локализация на 9 языках

В компоненте `ui-desk` (`web/src/features/desk/graph-overlay.tsx`, `web/src/features/desk/graph-overlay-controls.tsx`) проекция подключена в `useGraphArchifyTools` перед фильтром `Kind Lens` и раскладкой сцены:

- якорный узел выбирается в порядке `inspectedNodeId` -> `preferredAnchorId` (активный открытый лист) -> автоподбор активных задач;
- в `GraphArchifyToolbar` добавлены переключатель `[data-working-set-toggle]` и кликабельный бейдж скрытых фоновых узлов `[data-working-set-hidden-badge]`, одним кликом возвращающий полный граф;
- словарь `WORKING_SET_DICTIONARY` и помощник `getWorkingSetCopy(locale)` полностью покрывают все 9 локалей Vernier (`en`, `ru`, `de`, `es`, `fr`, `ja`, `ko`, `pt-BR`, `zh-CN`) с обязательным плейсхолдером `{count}` в `hiddenBadgeTemplate`.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Строить отдельный серверный эндпоинт для графа рабочего набора | Добавляет сетевую задержку и дублирует логику `RealityGraph` между клиентом и сервером. | Чистая клиентская Dual Projection поверх уже загруженного `RealityGraph` за `O(V + E)`. |
| Ограничиваться строго 1-hop соседями без 2-го шага на ADR/OpenSpec | При фокусе на задаче, связанной с C4-компонентом, управляющие ADR и спецификации OpenSpec исчезают из поля зрения. | Автоматическое включение смежных `adr` и `openspec` для каждого затронутого `c4_component` при `hops >= 1`. |
| Скрывать фоновые узлы без индикации их количества | Нарушает принцип честной формы ([ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)): оператор может принять усечённый граф за полный. | Явный бейдж `hiddenNodeCount` с возвратом полного графа по клику. |

## Последствия и проверка

- **Положительные:** оператор мгновенно переключается между сфокусированным рабочим набором и полным графом реальности без мутации исходных данных, с сохранением видимости C4/ADR/OpenSpec и полной поддержкой 9 локалей без новых C4-рёбер.
- **Компромиссы:** если в проекте нет ни выбранного узла, ни активных незакрытых задач (`hasSeeds == false`), проекция честно оставляет видимым полный граф, не показывая пустой холст.
- **Способ проверки:**
  - `web/src/lib/reality-graph/working-set.test.ts` — 6 тестов Vitest на BFS + 2-й шаг ADR/OpenSpec, автовыбор активных задач, граничные случаи (`hops=0`, циклы, дубли, неизвестные seeds), немутируемость графа, паритет 9 локалей и рендеринг `GraphArchifyToolbar`/`GraphOverlay`;
  - `bun test` в `web/`, `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Визуальная модель Dual Projection и эгоцентрической фокусировки опирается на досье [Эгоцентрическая и стратифицированная визуализация графа](../research/ego-centric-and-stratified-graph-viz.md) и [ADR-0015](ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md).
