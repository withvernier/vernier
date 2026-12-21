---
status: accepted
affects_c4: [spec-catalog]
capabilities: [spec-governance]
---

# ADR-0037: Двухконтурная неблокирующая оценка рисков и антифрагментация в `arch check`

## Контекст

Жёсткие лимиты эрозии (`max_file_lines = 600`, `max_func_lines = 120`, `max_nesting`, `max_clone_ratio`) защищают кодовую базу от монолитного разрастания, однако одних верхних порогов недостаточно. На практике и в исследованиях агентных кодовых баз 2025–2026 гг. (*FORGE 2026*, *CODESTRUCT*, *CABRA 2026*) проявляются две противоположные аномалии:

1. **Контур деградации автономных правок (Agent Contour).** Файлы, вплотную приближающиеся к потолку длины (`>= 90%` от `max_file_lines`), глубоко вложенные функции (`max_nesting - 1`) и архитектурные хабы, одновременно имеющие высокий `fan_in` и высокий `fan_out`, формально проходят базовые пороги, но резко повышают риск каскадных ошибок при автономных правках агентов.
2. **Ловушка микрофрагментации (Human Contour / Fragmentation Trap).** Механическое дробление кода ради обхода `max_file_lines` порождает каталоги с россыпью микрофайлов по 10–30 строк и C4-компоненты, распылённые на множество слабосвязанных путей. Такая структура разрушает когнитивную карту человека-разработчика, хотя не нарушает ни один верхний лимит размера.

Данное решение развивает [ADR-0009](ADR-0009-spec-traceability-ambiguity-and-decay.md), [ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md), [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md) и [ADR-0031](ADR-0031-desk-package-boundaries.md).

## Решение

### 1. Двухконтурная телеметрия `DualContourSummary` в `arch check -erosion`

Пакет `internal/openspec/erosion` (`internal/openspec/erosion/dual_contour.go`, `internal/openspec/erosion/erosion.go`, `internal/openspec/erosion/erosion_policy.go`) вычисляет неблокирующую сводку `ErosionReport.DualContour` (`*DualContourSummary`, JSON-ключ `dual_contour`) без изменения булевого вердикта `ErosionReport.OK`:

| Контур | Структура и JSON-поля | Правила расчёта и пороги |
| :--- | :--- | :--- |
| **Контур 1: Agent Risk** | `AgentRisk` (`AgentContourRisk`): `deep_nesting_files`, `near_limit_files`, `clone_ratio`, `risk_level` (`low`/`elevated`/`high`) | Считает файлы с вложенностью `>= max(1, max_nesting - 1)` (или `4` при не заданном `max_nesting`) и длиной `>= 90%` от `max_file_lines`; оценивает близость `clone_ratio` к `0.70`/`0.90` от бюджета. |
| **Контур 2: Human Risk и антифрагментация** | `HumanRisk` (`HumanContourRisk`): `micro_files_count`, `over_fragmented_dirs` (`[]FragmentationHotspot`), `fragmentation_ratio`, `risk_level` (`low`/`elevated`/`high`) | Анализирует продакшен-файлы (исключая тесты, сгенерированные файлы и легитимные маркеры `doc.go`, `embed.go`, `main.go`, `index.{ts,tsx,js,jsx}`, `types.ts`, `types.d.ts`, `__init__.py`, `mod.rs`, `lib.rs`). Каталог попадает в `over_fragmented_dirs`, если содержит `>= min_dir_files` (по умолчанию `4`) и либо медиана строк `< dir_median_lines` (`40`), либо доля микрофайлов (`< 35` строк и `<= 2` функций) составляет `>= dir_micro_share` (`0.50`). |

Пороги антифрагментации настраиваются в `.vernier/policy.yaml` через опциональный блок `erosion.anti_fragmentation` (`micro_file_lines`, `min_dir_files >= 2`, `dir_median_lines`, `dir_micro_share` в `(0, 1]`, `micro_file_max_funcs >= 1`) с валидацией при загрузке политики (`resolveAntiFragmentationPolicy`).

### 2. Структурные диагностики `hub_autonomy_risk` и `over_fragmentation` в `arch check -reflexion`

Пакет `internal/openspec/reflexion` (`internal/openspec/reflexion/diagnostics_structural.go`) расширяет набор неблокирующих структурных диагностик `ReflexionReport.StructuralDiagnostics` двумя новыми значениями `Kind` без изменения OpenAPI-схемы структуры `StructuralDiagnostic`:

| `Kind` | Условие обнаружения | Смысл сигнала |
| :--- | :--- | :--- |
| `hub_autonomy_risk` | `fan_in >= 3`, `fan_out >= 3` и (`fan_in + fan_out >= 7` или `share >= 0.50`) при `totalEdges >= 4` | Компонент является двусторонним хабом: автономные правки в нём несут повышенный каскадный риск. |
| `over_fragmentation` | Компонент объявляет `>= 4` путей в `code:` при низкой наблюдаемой связности (`fan_in + fan_out <= 1`) | Компонент избыточно распылён по путям без структурной связности; вероятна искусственная фрагментация. |

Все диагностики сортируются детерминированно (`sortStructuralDiagnostics`) и никогда не переводят `ReflexionReport.OK` в `false`, сохраняя обратную совместимость контракта и OpenAPI.

### 3. Телеметрия когнитивной сложности и ratchet-бюджет (`goFuncCognitiveComplexity`, `treeSitterFuncCognitiveComplexity`)

В развитие агентного и человеческого контуров модуль `internal/openspec/erosion/erosion_complexity.go` вычисляет SonarSource-совместимую когнитивную сложность функций Go (`go/ast`) и TypeScript/TSX (`gotreesitter`), учитывая ветвления, глубину вложенности, смену логических операторов и прямую рекурсию:

- При значении по умолчанию `MaxCognitiveComplexity == 0` метрика публикуется как неблокирующая телеметрия (`Metrics.MaxCognitiveComplexity`, `Breakdown.Main.MaxCognitiveComplexity`).
- При включении порога через флаг `--max-cognitive-complexity` или политику `.vernier/policy.yaml` (`erosion.max_cognitive_complexity`) превышения порождают нарушение `arch.func-too-complex` с рекомендацией по декомпозиции, а `CompareErosionFS` применяет ratchet-правило: существующий неизменённый долг фиксируется в `BaselineViolations`, тогда как новые или выросшие (`new`/`grown`) нарушения блокируют проход. Проверка покрыта `internal/openspec/erosion/complexity_test.go`.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Сделать антифрагментацию и `hub_autonomy_risk` блокирующими гейтами A0 | Легитимные пакеты с небольшими адаптерами или центральные координаторы дали бы ложные блокировки и подтолкнули бы к формальному обходу правил. | Строго неблокирующая двухконтурная телеметрия (`OK` остаётся `true`) для планирования и ревью. |
| Добавить новые поля в `StructuralDiagnostic` и менять OpenAPI-схему | Ломает совместимость клиентов UI и требует синхронной генерации контрактов ради двух новых видов диагностики. | Использование существующей схемы `StructuralDiagnostic` (`kind`, `component`, `fan_in`, `fan_out`, `share`, `detail`, `samples`). |
| Считать все короткие файлы микрофрагментацией без исключений | Создаёт ложные срабатывания на `doc.go`, `embed.go`, `index.ts`, `types.ts`, тестах и сгенерированных файлах. | Явный список исключений `isExemptMicroFile`, пропуск `scope == "test"` и сгенерированного кода. |

## Последствия и проверка

- **Положительные:** `arch check -erosion` и `arch check -reflexion` дают одновременную видимость рисков для автономных агентов и для когнитивной эргономики человека, предотвращая «ловушку фрагментации» без новых блокирующих барьеров и без изменений OpenAPI-схемы `StructuralDiagnostic`.
- **Компромиссы:** пороги по умолчанию калиброваны под Go/TS-репозитории среднего размера; команды с иным стилем модульности настраивают `erosion.anti_fragmentation` в `.vernier/policy.yaml`.
- **Способ проверки:**
  - `internal/openspec/erosion/dual_contour_test.go` — тесты `TestDualContourCleanRepoLowRisk`, `TestDualContourOverFragmentationAndNonBlocking`, `TestDualContourMicroFileExemptions`, `TestDualContourAgentRiskSignalsAndNonBlocking`, `TestDualContourAntiFragmentationPolicyAndJSON`;
  - `internal/openspec/reflexion/diagnostics_archify_test.go` — тесты `TestReflexionHubAutonomyRiskNonBlocking` и `TestReflexionOverFragmentationDiagnostic`;
  - `go test -race -count=1 ./internal/openspec/...`, `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.

## Исследовательские основания

Эмпирическая база (*FORGE 2026*, *CODESTRUCT*, *CABRA 2026* и анализ «ловушки фрагментации» при совместной работе людей и агентов) зафиксирована в досье [Модульность, context rot и агентные кодовые базы](../research/modularity-context-rot-and-agent-codebases.md).
