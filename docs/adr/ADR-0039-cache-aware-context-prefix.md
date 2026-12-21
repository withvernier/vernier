---
status: accepted
affects_c4: [agent]
capabilities: [agent-inbox]
---

# ADR-0039: Cache-aware стабильный префикс контекста и метаданные `PromptPrefixCacheMeta`

## Контекст

Команда `vrn agent context` (`internal/agentcli/contextpack`) собирает контекстный пакет задачи из разнородных источников: архитектуры C4, принятых ADR, спецификаций OpenSpec, символов кода, критериев задачи, а также динамического состояния (ревизия `rev`, временные метки `updated_at`, статус свежести `freshness`, комментарии к диффу `diff_comments`, `drift`, письма и текущий Git-дифф). Без жёсткого разделения стабильного префикса и динамического хвоста любые изменения `rev` или нового письма сдвигают начало промпта.

Исследование *PointFive 2026* («Token Reduction Is Not Cost Reduction») показывает, что на современных LLM с prompt prefix caching даже небольшая перестановка секций или вставка динамического поля в префикс инвалидирует кэш и сводит на нет экономию от уменьшения числа токенов. Реальная экономия достигается тогда, когда стабильные проектные артефакты строго предшествуют динамическому хвосту в байтово-детерминированном порядке, а стабильность префикса измеряется явным дайджестом.

Данное решение развивает [ADR-0010](ADR-0010-context-folding-and-bitemporal-memory.md), [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md) и [ADR-0024](ADR-0024-agent-dx-and-risk-proportional-autonomy.md).

## Решение

### 1. Канонический порядок секций и строгое отделение префикса от динамического хвоста

В пакете `internal/agentcli/contextpack` (`internal/agentcli/contextpack/prefix_cache.go`, `internal/agentcli/contextpack/context.go`, `internal/agentcli/contextpack/types.go`) введена детерминированная классификация и сортировка материалов до сериализации пакета:

| Ранг | Секция (`section_order`) | Категория | Виды элементов (`kind` / источники) |
| :--- | :--- | :--- | :--- |
| `0` | `architecture` | Стабильный префикс | `architecture`, `c4`, `component`, `container`, `system`, `relation`, `openspec/architecture.yaml` |
| `1` | `adrs` | Стабильный префикс | `adr`, `adrs`, `decision`, файлы `docs/adr/*` |
| `2` | `specs` | Стабильный префикс | `spec`, `specs`, `usage_spec`, `contract`, `source`, `openspec`, файлы `*/specs/*` |
| `3` | `code_outline` | Стабильный префикс | `symbol`, `outline`, `code_outline`, `trace`, `test` |
| `4` | `task_state` | Стабильный префикс | `criterion`, `task_state`, `plan`, `plan_snapshot`, `task_part` |
| `5` | `dynamic_tail` | Динамический хвост | `diff`, `drift`, `comment`, `mail`, `recent`, `change`, `evidence`, `letters`, `git`, `diff_comments`, `handoffs` |

Функция `CanonicalSectionOrder()` возвращает фиксированный порядок из 6 секций. `ClassifyMaterialSection(item)` определяет секцию, ранг и признак стабильности. `PartitionAndOrderMaterials(items)` разделяет элементы на стабильный префикс и динамический хвост и детерминированно сортирует обе части (`compareMaterialItems`), гарантируя, что каждый стабильный элемент строго предшествует любому динамическому независимо от порядка входного среза. `OrderContextMaterials(materials)` упорядочивает `items`, `usage_specs` и `evidence` на месте в `applyContextPacket`.

### 2. Метаданные `PromptPrefixCacheMeta` и инвариантный дайджест `stable_prefix_sha`

Структура `ContextPacket` дополнена опциональным полем `PromptCache *PromptPrefixCacheMeta` (`json:"prompt_cache,omitempty"`), которое публикуется в ответе `RunTaskContext` под ключом `prompt_cache`:

- `stable_prefix_sha` — 64-символьный hex SHA-256 от `section_order` и отсортированного списка канонических записей стабильного префикса (`canonicalPrefixRecord`);
- `stable_items_count` и `dynamic_items_count` — число стабильных записей и динамических элементов хвоста;
- `stable_bytes` и `dynamic_bytes` — объём в байтах стабильного префикса и динамического хвоста;
- `stable_prefix_ratio` — доля стабильного префикса `stable_bytes / (stable_bytes + dynamic_bytes)` (`0.0` для пустого пакета);
- `section_order` — канонический порядок секций.

Функция `ComputePromptPrefixMeta(packet)` нормализует переводы строк, сортирует стабильные списки (`paths`, `required_checks`, `requirements` и др.) и исключает из хеша волатильные метаданные (`rev`, `updated_at`, `freshness`, `git:`-версии, состояние/причину возврата части, `diff_comments`, `drift`, `handoffs`, `letters`, `git`). Изменение только динамического хвоста между ходами сохраняет `stable_prefix_sha` неизменным, тогда как содержательная правка ADR, OpenSpec, C4 или критерия задачи детерминированно меняет дайджест.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Вычислять SHA-256 от полного JSON-ответа `context` | Любое обновление `rev`, `updated_at`, нового письма или `diff_comments` сбрасывает хеш на каждом ходе. | Канонический `stable_prefix_sha` строго по стабильным секциям `0..4` без волатильных полей. |
| Оставлять порядок материалов таким, каким он пришёл из обхода карты или индекса | Недетерминированный порядок элементов разрушает побайтовое совпадение префикса в LLM-кэше. | Детерминированная сортировка `PartitionAndOrderMaterials` и `OrderContextMaterials` без зависимости от порядка входа. |
| Перенести вычисление `prompt_cache` на сервер `vrn-desk` | Смешивает серверную проекцию состояния с клиентской сборкой промпта и требует новых HTTP-контрактов. | Локальный расчёт в `internal/agentcli/contextpack` в границах компонента `agent` без новых C4-рёбер. |

## Последствия и проверка

- **Положительные:** агент и внешний harness получают байтово-стабильный порядок секций и проверяемую метрику `stable_prefix_sha` / `stable_prefix_ratio` для сохранения prompt prefix cache между итерациями задачи.
- **Компромиссы:** добавление нового вида стабильного материала требует явной регистрации в `ClassifyMaterialSection`, иначе элемент по умолчанию относится в `dynamic_tail` (безопасное поведение fail-closed для кэша).
- **Способ проверки:**
  - `internal/agentcli/contextpack/prefix_cache_test.go` — тесты `TestPartitionAndOrderMaterialsStrictPrefixBeforeDynamic`, `TestComputePromptPrefixMetaInvariantToDynamicTailAndVolatileFields`, `TestComputePromptPrefixMetaChangesWhenStableADRorSpecChanges`, `TestComputePromptPrefixMetaCountsBytesAndRatioEdgeCases`, `TestContextPacketPromptCacheOmitEmptyAndRunTaskContextIntegration`;
  - `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Эмпирическая основа — *PointFive 2026* («Token Reduction Is Not Cost Reduction») и анализ эффективного контекстного бюджета в досье [Фундамент харнесса: изолированная оценка, трассируемость, память и IFC-безопасность](../research/harness-eval-memory-and-ifc-foundations.md).
