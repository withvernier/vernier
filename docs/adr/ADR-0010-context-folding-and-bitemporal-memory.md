---
status: accepted
affects_c4: [desk, desk-orchestration, knowledge, rag, agent, model]
capabilities: [context-sources, agent-inbox, worktree-git]
---

# ADR-0010: Effective Context Budget, Context-Folding, Provenance-память и централизованная оркестрация

> **Уточнение (v0.5.x):** фактические имена в коде и схеме — `BudgetBytes` / `--tier`, `context_zones.zone` / `blob_sha256`, `claim_evidence.valid_until` и расширенная таблица `run_telemetry` ([ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md)); упоминаемый в тексте внешний OpenViking заменён на встроенный гибридный RAG в PostgreSQL 17 в [ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md).

## Контекст

Исследования 2024–2026 гг. показывают, что номинальный размер окна LLM обманчив: реальная эффективная длина при семантическом выводе составляет 2K–16K токенов (NoLiMa ICML 2025, Chroma Context Rot 2025), multi-turn история увеличивает ненадёжность на +112% за счёт ранних ложных гипотез (Laban et al. ICLR 2026), векторный поиск легко отравляется неверифицированным опытом (MemoryGraft 2025: 48% топ-выдачи), а 47% совместно редактируемых пар файлов не связаны импортами (Stratum 2026). Одновременно независимая мультиагентность усиливает ошибки в 17.2× против 4.4× при централизованной проверке (Kim et al. 2025), выбор харнесса даёт до 40× разброс токенов (Vats & Golev 2026), а локализация ошибки по текстовым логам удаётся моделям лишь в 14.2% случаев (Who&When ICML 2025).

## Решение

1. **Single-agent по умолчанию и централизованный планировщик:** один агент владеет одним OpenSpec-срезом. Параллельные ворктри запускаются только при статически доказанной дизъюнктности путей (`schedule.compatible`) с централизованной координацией через PostgreSQL и без peer-to-peer чата между агентами.
2. **U-shaped Context Pack в пределах `effective_token_budget` (8K–16K ядра):** при сборке контекста `confirmed`-инварианты (OpenSpec, ADR, C4) размещаются в начале (primacy), вспомогательный `derived`-слой — в середине, а текущая часть, дифф и `handoff` — в конце (recency). Сырые выводы stdout/тестов сжимаются детерминированной rule-based элизией до включения LLM-суммаризации; неиспользуемые model-facing recall-тулы не добавляются.
3. **Нативный Context-Folding и чистый сброс между фазами:** исследовательские и отладочные подтраектории сбрасывают полные логи в content-addressed `desk_blobs(sha256)`, возвращая в основной поток структурированный `handoff`-дайджест (факты, гипотезы, failure modes, ссылки на `blob_sha256`). Черновые гипотезы изолируются в `private` и не переносятся сырьём через границу утверждённого плана.
4. **Provenance-гейтинг и би-темпоральный граф знаний:** каждая запись памяти несёт `source_blob_sha256`, `trust_zone` (`confirmed` | `derived` | `private`) и привязку к коммиту/запуску; записи `private`/`derived` никогда не переопределяют `confirmed`-инварианты. Поверх OpenViking вводится двухступенчатый фильтр (векторная релевантность + структурные/co-edit связи из git и `run_telemetry`) с би-темпоральным закрытием устаревших фактов (`valid_until_commit`) вместо их стирания.
5. **4-уровневая телеметрия и circuit-breaker в `run_telemetry`:** учёт разделяется на `stored_state`, `delivered_context`, `management_work` и `outcome`, с честным различием `unknown ≠ 0`, ранней остановкой после зелёного внешнего оракула (против overthinking) и прерыванием стагнирующих петель (progress mirage) в пользу чистого ветвления от `handoff`.

## Альтернативы и последствия

Хранение всей истории в одном длинном треде и плоском векторном индексе проще в реализации, но приводит к росту стоимости в разы, context poisoning и невозможности воспроизводимой отладки. Введение явного фолдинга и provenance-полей требует строгих схем `handoff` и аккуратного разделения `confirmed`/`private`/`derived`, которое уже заложено в таблицах `desk_blobs`, `context_zones` и `run_telemetry`.

## Проверка

[Тесты зон и снэпшота](../../internal/desk/orchestration/intake/zones_test.go) проверяют content-addressed дедупликацию `desk_blobs` и изоляцию `private` при экспорте. [Планировщик](../../internal/agentcli/workflow/schedule.go) и [диагностика траекторий](../../internal/agentcli/hook_test.go) проверяют дизъюнктность запусков и обнаружение зацикливаний.

## Исследовательские основания

Подробный разбор см. в досье [Фундамент харнесса: изолированная оценка, трассируемость, память и IFC-безопасность](../research/harness-eval-memory-and-ifc-foundations.md) и [Граф реальности, Reflexion и provenance](../research/reality-graph-reflexion-and-provenance.md).

- Liu, N. F., et al. (2024). *Lost in the Middle: How Language Models Use Long Contexts*. TACL, 12, 157–173. DOI: [10.1162/tacl_a_00638](https://doi.org/10.1162/tacl_a_00638) — основание U-shaped Context Pack.
- Modarressi, A., et al. (2025). *NoLiMa: Long-Context Evaluation Beyond Literal Matching*. ICML 2025. [arXiv:2502.05167](https://arxiv.org/abs/2502.05167).
- Hong, K., Troynikov, A., & Huber, J. (2025). *Context Rot: How Increasing Input Tokens Impacts LLM Performance* *(отраслевой отчёт, Chroma Research)*. [research.trychroma.com/context-rot](https://research.trychroma.com/context-rot).
- Snodgrass, R. T. (1999). *Developing Time-Oriented Database Applications in SQL* (Morgan Kaufmann) и Rasmussen, P. (2025). *Zep: A Temporal Knowledge Graph Architecture for Agent Memory* *(препринт)*, [arXiv:2501.13956](https://arxiv.org/abs/2501.13956) — би-темпоральное закрытие фактов без стирания истории.
