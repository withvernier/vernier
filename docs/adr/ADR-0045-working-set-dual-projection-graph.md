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
  - возвращает `WorkingSetProjection` (`visibleNodeIds`, `hiddenNodeCount`, `totalNodeCount`, `seedCount`, `countsByKind`, `hasSeeds`, `emptyReason`). При отсутствии валидных seeds выставляется `emptyReason: "no_seeds"`, что позволяет UI показать честное пустое состояние вместо ложного бейджа полного графа.
- `filterGraphToWorkingSet(graph, projection)`:
  - строит новый экземпляр `RealityGraph`, не мутируя исходный граф;
  - сохраняет только узлы из `projection.visibleNodeIds` и внутренние рёбра, у которых оба конца принадлежат рабочему набору, пересчитывая `adjByNodeId`, `outDegreeByNodeId`, `activeDegreeByNodeId` и `c4Nodes` при сохранении `adrMediation`.

### 2. Интеграция в модульный `GraphOverlay` и локализация на 9 языках

В компоненте `ui-desk` (`web/src/features/desk/graph-overlay.tsx`, `use-graph-archify.ts`, `graph-overlay-controls.tsx`, `graph-node-inspector.tsx`, `graph-floating-hud.tsx`, `graph-overlay-canvas.tsx`) проекция подключена перед фильтром `Kind Lens` и раскладкой сцены:

- якорный узел выбирается в порядке `inspectedNodeId` -> `preferredAnchorId` (активный открытый лист) -> автоподбор активных задач; при `emptyReason: "no_seeds"` отображается честный баннер пустого рабочего набора с одношаговым переходом к полному графу;
- панель управления переведена на 2-строчный chrome с поповером `Kind Lens`, быстрым поиском узлов по `/`, ступенчатым `Esc` и переключателем Working Set с кликабельным бейджем скрытых узлов (`[data-working-set-toggle]`, `[data-working-set-hidden-badge]`);
- одиночный клик открывает правый 340 px `GraphNodeInspector` (`graph-node-inspector.tsx`) с BFS-окружением, закреплением в Working Set и встроенным `PinnedCodeExcerpt`, а управление масштабом/легендой вынесено в плавающий `GraphFloatingHud` (`graph-floating-hud.tsx`) с перетаскиванием сцены, `Cmd/Ctrl+wheel` зумом, авто-вписыванием в режиме `layers` и направленными SVG-стрелками рёбер;
- словарь `WORKING_SET_DICTIONARY`, помощник `getWorkingSetCopy(locale)` и ключи `GraphOverlay` полностью покрывают все 9 локалей Vernier (`en`, `ru`, `de`, `es`, `fr`, `ja`, `ko`, `pt-BR`, `zh-CN`).

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Строить отдельный серверный эндпоинт для графа рабочего набора | Добавляет сетевую задержку и дублирует логику `RealityGraph` между клиентом и сервером. | Чистая клиентская Dual Projection поверх уже загруженного `RealityGraph` за `O(V + E)`. |
| Ограничиваться строго 1-hop соседями без 2-го шага на ADR/OpenSpec | При фокусе на задаче, связанной с C4-компонентом, управляющие ADR и спецификации OpenSpec исчезают из поля зрения. | Автоматическое включение смежных `adr` и `openspec` для каждого затронутого `c4_component` при `hops >= 1`. |
| Скрывать фоновые узлы без индикации их количества | Нарушает принцип честной формы ([ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)): оператор может принять усечённый граф за полный. | Явный бейдж `hiddenNodeCount` с возвратом полного графа по клику. |

## Последствия и проверка

- **Положительные:** оператор мгновенно переключается между сфокусированным рабочим набором и полным графом реальности без мутации исходных данных, с сохранением видимости C4/ADR/OpenSpec и полной поддержкой 9 локалей без новых C4-рёбер.
- **Компромиссы:** если в проекте нет ни выбранного узла, ни активных незакрытых задач (`emptyReason: "no_seeds"`), режим Working Set честно сообщает об отсутствии якорных узлов и предлагает переключиться на полный граф в один клик.
- **Способ проверки:**
  - `web/src/lib/reality-graph/working-set.test.ts` — тесты Vitest на BFS + 2-й шаг ADR/OpenSpec, автовыбор активных задач, `emptyReason: "no_seeds"`, граничные случаи (`hops=0`, циклы, дубли, неизвестные seeds), немутируемость графа и паритет 9 локалей;
  - `web/src/features/desk/graph-overlay.test.tsx` — тесты на 2-строчный chrome, поповер Kind Lens, `/` поиск, `GraphNodeInspector` + `PinnedCodeExcerpt`, `GraphFloatingHud`, SVG-стрелки, честный баннер пустого Working Set и ступенчатый `Esc`;
  - `bun test` в `web/`, `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Визуальная модель Dual Projection и эгоцентрической фокусировки опирается на досье [Эгоцентрическая и стратифицированная визуализация графа](../research/ego-centric-and-stratified-graph-viz.md) и [ADR-0015](ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md).
