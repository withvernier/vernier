---
status: accepted
affects_c4: [spec-catalog, agent, desk, ui-api, ui-desk]
capabilities: [spec-governance, work-review, mail]
---

# ADR-0009: Иерархическая трассировка OpenSpec, L1-фильтр неоднозначностей и защита от spec-decay

> **Статус реализации (v0.5.x):**
> - **Реализовано:** EARS-линтер расплывчатых формулировок (`internal/openspec/ears.go`), трассировка сценариев через `- Test: <path>#<TestName>` (`internal/openspec/evidence.go`) и команда `vrn doctor -garden` (проверяет незаархивированные дельты, `proposed` ADR и непокрытые пакеты; термины `ctx -> vrn` обновлены в [ADR-0018](ADR-0018-vernier-rebrand.md), `L1/L2 -> A1/A2` — в [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md)).
> - **Отложено / не внедрено в код:** стабильные ID `REQ-*`/`SCN-*` и маркеры `// spec:REQ-...`, классификация ADR на `static`/`llm-diff`/`manual`, автогенерация L1-пакета/`Assumptions` и проверка git-свежести spec-файлов в `doctor -garden`.

## Контекст

Корпусные и сравнительные исследования SDD 2025–2026 гг. выявили четыре системных разрыва: (1) постфактум-маппинг трассировки в OpenSpec даёт 0% автоматического обнаружения галлюцинаций против 86–88% (при 0% FPR) при обязательных иерархических ID требований (Panda 2026); (2) 81.5% из 470 тыс. файлов спецификаций на GitHub являются write-once и устаревают после первого коммита (SpecMine, CMU 2026); (3) скрытые неоднозначности снижают Pass@1 до −31.1 п.п., причём сильный кодер не равен сильному аналитику требований (Orchid, ClarifyCodeBench 2026); (4) LLM-проверка соблюдения ADR надёжна (~91%) только для code-inferable решений (Su et al. 2026).

## Решение

1. **Стабильные ID и структурная трассировка (`ReqToCode`):** каждое требование `SHALL` и сценарий `WHEN/THEN` в `openspec/specs/*/spec.md` получает стабильный идентификатор `REQ-<cap>-<NNN>` / `SCN-<cap>-<NNN>`. Тесты помечаются машиночитаемыми маркерами (`// spec:REQ-.../SCN-...`), которые автоматически сверяются в `spec validate` и `submit -evidence`; дифф с новым публичным поведением без привязки к `REQ-*` помечается как ungrounded scope creep.
2. **Контрактные сигнатуры в `design.md`:** для межпакетных изменений `design.md` до утверждения L2 содержит явные сигнатуры интерфейсов, JSON/CLI-схем и кодов ошибок (повышает точность генерации и снижает разброс реализации).
3. **L1-фильтр неоднозначностей и граничная полнота:** `spec validate` проверяет наличие vagueness-формулировок и хотя бы одного негативного/граничного сценария (empty/nil/invalid/error) на ключевые `SHALL`. Перед переходом к L2 формируется компактный L1-пакет (до 3–5 атомарных вопросов) и явная секция `Assumptions`.
4. **Классификация проверяемости ADR и анти-decay в `doctor -garden`:** ADR разделяются по способу проверки (`static` → правила `arch check`, `llm-diff` → семантический консилиум по диффу, `manual` → исключение из авто-алертов). Команда `ctx doctor -garden` дополнительно отслеживает git-свежесть связки «код модуля из `architecture.yaml` ↔ `openspec/specs/<cap>/spec.md`», незаархивированные дельты, `proposed` ADR и непокрытые пакеты `internal/*`.

## Альтернативы и последствия

Свободные текстовые названия сценариев и ручная матрица соответствия в PR снижают входной порог, но не ловят придуманное поведение и быстро протухают. Введение стабильных ID требует лёгкой дисциплины при правке спецификаций; чтобы избежать лишнего upfront-налога, для тривиальных правок сохраняется облегчённый путь плана без избыточного `proposal.md`.

## Проверка

[Валидация OpenSpec](../../internal/openspec/bundle_test.go) и [диагностика свежести](../../internal/agentcli/doctor_test.go) проверяют целостность спецификаций, ADR, C4-покрытие пакетов и режим `ctx doctor -garden`.

## Исследовательские основания

Подробный разбор см. в досье [Фундамент харнесса: изолированная оценка, трассируемость, память и IFC-безопасность](../research/harness-eval-memory-and-ifc-foundations.md) и внутреннем исследовании [Зачем связывать OpenSpec, ADR и C4](../../research/openspec-adr-c4.md).

- Rempel, P., & Mäder, P. (2017). *Preventing Defects: The Impact of Requirements Traceability Completeness on Software Quality*. IEEE TSE, 43(8), 777–797. DOI: [10.1109/TSE.2016.2622264](https://doi.org/10.1109/TSE.2016.2622264).
- Cleland-Huang, J., Gotel, O., Huffman Hayes, J., Mäder, P., & Zisman, A. (2014). *Software Traceability: Trends and Future Directions*. ICSE 2014, 55–69. DOI: [10.1145/2568225.2568329](https://doi.org/10.1145/2568225.2568329).
- Buchgeher, G., et al. (2023). *Using Architecture Decision Records in Open Source Projects*. IEEE Access. DOI: [10.1109/ACCESS.2023.3287654](https://doi.org/10.1109/ACCESS.2023.3287654).
- Отраслевые корпусные препринты 2025–2026 гг. (*SpecMine*, *ClarifyCodeBench*, *Panda*, *Su et al.*) — наблюдения по *spec-decay*, неоднозначности требований и границам LLM-аудита ADR.
