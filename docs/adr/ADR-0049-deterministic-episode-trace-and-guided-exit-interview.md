---
status: accepted
affects_c4: [coordinator, gitcheck, coord, desk-orchestration, agent]
capabilities: [coordinator-waves, work-review, context-sources, agent-inbox, desk-workbench]
---

# ADR-0049: Детерминированный `EpisodeTrace`, процессный `Grounding` и `Guided Exit Interview` поверх `coordinator_journal`

> Развивает [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md), [ADR-0039](ADR-0039-cache-aware-context-prefix.md), [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md) и [ADR-0010](ADR-0010-context-folding-and-bitemporal-memory.md).

## Контекст

Контекст работы ИИ-агента живёт ровно до завершения сессии: после сдачи коммита все проверенные тупики, отброшенные альтернативы и обнаруженные хрупкие инварианты теряются, и следующий агент на тех же файлах повторяет те же циклы проб и ошибок.

Вместе с тем научные работы 2025-2026 (недостоверность Chain-of-Thought, постфактум-рационализация, отравление межсессионной памяти MINJA / AgentPoison / MemoryGraft) и внутренняя практика Vernier показывают, что наивная «память агентов» (обязательный свободный рассказ агента перед `submit` + инжект в промпт следующих агентов) ухудшает систему:

1. **Постфактум-рационализация и schema-pleasing fabrication:** при обязательном самоотчёте агент гладко обосновывает случайные костыли или выдумывает «отброшенные альтернативы», которых не пробовал.
2. **Якорение и отравление следующих поколений (anchoring / secondary prompt injection):** ошибочный вывод одного прогона воспринимается следующими агентами как теневой `ADR`, а недоверенный внешний контент может пережить сессию в обход IFC Taint.
3. **Разрушение KV-кэша промпта и раздувание контуров:** в Vernier уже существуют 6+ слоёв памяти и телеметрии (`coordinator_journal`, `claim`, `vrn agent context`, `compaction_summary`/`RunLedger`, `agent_friction_report`, `run_handoff`, `desk_blobs`). Добавление 7-го параллельного хранилища и инжект его в начало промпта сломает `StablePrefixSHA` ([ADR-0039](ADR-0039-cache-aware-context-prefix.md)) и создаст дублирующий интерфейс.

Живой эксперимент на 4 завершённых воркерах Vernier показал обратное: прицельное выходное интервью из 3 вопросов в ещё тёплый контекст стоит всего ~2.4k новых input-токенов (при 91k-290k из KV-кэша) и извлекает плотные инженерные факты, отсутствующие в `git diff` (ограничения frontmatter `openspec.ADR`, `JOIN item` в тестах, whitelist импортов `riskpath`, поведение `Effective()` vs `EffectiveTaskPrefix()`, разделяемые тестовые кэши).

## Решение

### 1. Жёсткая эпистемическая граница: `EpisodeTrace` (харнесс) vs `ClosingNote` (агент)

1. **Детерминированный скелет (`EpisodeTrace`, жёсткий лимит `<= 8 KiB`)** собирается исключительно харнессом из потоковых событий (`internal/coordinator/parsers*.go`, `ledger.go`, `episode.go`), `Gatekeeper`/`vrn hook` и финального `git diff`:
   - `abandoned_edit` (`reverted_tracked` и `deleted_new`): успешные записи в файлы репозитория (с откатом счётчика на `EventToolEnd && ev.IsError` и фильтрацией `/tmp` и gitignored), отсутствующие в финальном диффе;
   - дуги `test_fail -> pivot -> test_pass` (`focus_shift`, `abandoned_branch`, `local_fix`, `unresolved`) с компактным `TestFailureDigest` из хвоста вывода упавшего теста;
   - `explicit_revert` (`git restore` / `git checkout --` / `git reset`), `hook_deny` / `gatekeeper_deny` (со схлопыванием повторов), `blind_edit` (при `coverage == full`), `rot_trigger`.
   - Скелет получает эпистемический класс `observed_fact` (`trusted`).
2. **Опциональный `ClosingNote` (`<= 1.5 KiB`) через `Guided Exit Interview`** покрывает только то, что принципиально недоступно из tool-calls (мысленно отвергнутые альтернативы, скрытые доменные инварианты, хрупкие места для следующего агента, остаточные риски):
   - на чистых прогонах (0 откатов, 0 падений тестов, 0 отказов хуков, нет возврата с ревью) автоматически не запускается;
   - запускается только при зафиксированном трении/поворотных точках (`abandoned_edits > 0`, `focus_shift`, `EditFailLoops > 0`, возврат с ревью) либо по явному запросу оператора, пока `cli_session_id` ещё в тёплом KV-кэше;
   - всегда имеет эпистемический класс `agent_hypothesis` (`untrusted`) и никогда не приравнивается к `ADR-*` / `INV-*`.

### 2. Детерминированный процессный `Grounding` поверх `Commit Fact Sheet`

В пакете `internal/gitcheck/factsheet` (`grounding.go`, без импорта `internal/coordinator` ради чистоты границ C4) самоотчёт агента сверяется с `FactSheet` и `ProcessTrace` за `< 5 ms`:
- снимает ложное срабатывание `nonexistent_path_claim` для файлов из `AbandonedEdits` (`deleted_new`);
- выявляет `unobserved_read_claim` (при `coverage == full`), `stale_test_claim` (`EditsAfterLastTest > 0` или `unresolved` дуга), `unobserved_failure_claim`, `unverified_tp_ref`;
- выявляет умолчания `unexplained_abandoned_edit` и `unexplained_friction`;
- размечает каждый пункт `ClosingNote` тегом `verified`, `self_reported_only` или `contradicted`.

### 3. Отказ от 7-го слоя памяти: эволюция `coordinator_journal` и `dynamic_tail`

- **Хранилище:** вместо отдельной таблицы и UI расширяется существующий `coordinator_journal` (поля `task_key`, `part_key`, `run_id`, `author_role`, `paths_json`, `commit_sha`, `source_inputs_digest`, `blob_sha256` со ссылкой на `desk_blobs` для сырых трасс и тип `chronicle_note`), сохраняя PG17 GIN FTS, Markdown-зеркало и существующий IFC-конвейер (`StripIngressUnicode` -> `AuditText` -> `Redact`).
- **Свежесть и устаревание:** переиспользуется `CanonicalSourceInputsDigest` из `internal/desk/knowledge` ([ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md)) + 1-hop граф зависимостей (`langast.AnalyzeImpact`, `go.mod`/`package.json`) для статусов `fresh` / `indirectly_stale` / `directly_stale` и TTL 14-30 дней (если запись не `pinned` оператором).
- **Red-Team барьеры:**
  - **Fail-closed IFC Taint Gate:** если запуск читал untrusted-источники, автоматическая запись `ClosingNote` в межсессионную хронику блокируется (остаётся только машинный `EpisodeTrace`);
  - **Нормативный файрвол:** запрет императивных директив («никогда/всегда/запрещено») без ссылки на принятый `ADR-*` / `INV-*`;
  - **Сохранение `StablePrefixSHA` ([ADR-0039](ADR-0039-cache-aware-context-prefix.md)):** в `vrn agent context` попадает строго L0-индекс (`<= 1 KiB`, максимум 3 записи, с пометкой `fresh/stale`) в `dynamic_tail` (ранг 5); полный текст читается лениво через `vrn agent journal show <ID>` или реактивно после первого сбоя. Локальные записи воркеров не вытесняют стратегический `JournalContext` Шефа.

### 4. Поэтапное внедрение и A/B критерии живучести (Kill Criteria)

Внедрение идёт двумя фазами:
- **Фаза 1:** фиксы парсеров (`internal/coordinator/parsers_stream.go`), откат ошибочных записей в `internal/coordinator/ledger.go`, потоковый `EpisodeRecorder` в пакете `internal/coordinator`, подключение в `internal/desk/orchestration/coordination/coordinator_telemetry.go` и чистый `GroundChronicle` в пакете `internal/gitcheck/factsheet`.
- **Фаза 2 (за feature-флагом с A/B):** расширение `coordinator_journal`, условный `Guided Exit Interview` и L0-индекс в `dynamic_tail` команды `vrn agent context`.

Критерии оценки Фазы 2 на `N >= 40` частей на ветку: рост FPY `>= +5 pp`, снижение повторных `EditFailLoops >= 25%`, рост `CostPerCompletedUSD <= +5%`, падение `CacheHitRatioPct <= 2 pp`, pull-rate `journal show >= 10%`, доля `stale/contradicted <= 20%`. При провале порогов авто-инжект L0 отключается, оставляя режим «только по клику оператора».

### 5. Local import of external harness observations

An explicit local operator import may produce the same compact `EpisodeTrace` from fixture-backed tool events. The CLI uses the shared `internal/coordinator` projection. Deterministic reconstruction preserves what the source recorded. Desk assigns `untrusted` external provenance even when the trace has the same schema as a native `observed_fact`. Coverage is conservative. Blind edits, abandoned edits and final-diff facts need evidence that a local transcript alone cannot supply. Revert and test outcomes require corresponding recorded tool evidence. The import creates no `ClosingNote`.

The operator command verifies the local Desk binding before discovery. Each adapter proves membership in the canonical Git repository with bounded source metadata before reading session payloads. Linked worktrees qualify through their shared Git common directory. The projection discards transcript content, credentials, PII and raw paths before encoding and preserves the 8 KiB limit. Desk independently verifies the selected repository and validates the projection before it writes.

PostgreSQL 17 stores a distinct external-episode kind in `coordinator_journal` with project scope, source, observed time and a project- and source-scoped deduplication key. That kind is excluded from general journal reads, pinning, grounding and prompt context. Today Shift and the existing optimization metrics expose per-source episode and observed friction counts for the selected project and time window. Imported evidence is excluded from native runner totals, A0, Hedwig, friction corroboration and human scoring under [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md).

The operator contract, supported layouts and verification scenarios are defined in the [archived OpenSpec change](../../openspec/changes/archive/import-local-agent-traces/proposal.md) and promoted to [desk-workbench/spec.md](../../openspec/specs/desk-workbench/spec.md).

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Отдельная таблица `reasoning_chronicle` + новый UI | Создаёт 7-й параллельный контур памяти с дублем FTS, IFC и UI. | Эволюция `coordinator_journal` + `desk_blobs` + `vrn agent journal show`. |
| Обязательный самоотчёт на каждый `submit` | Провоцирует schema-pleasing fabrication и налог на чистые прогоны. | Бесплатный машинный `EpisodeTrace` всегда + условный `Guided Exit Interview` только при трении/пивотах или по клику. |
| Инжект полных текстов прошлых размышлений в начало промпта | Ломает `StablePrefixSHA` ([ADR-0039](ADR-0039-cache-aware-context-prefix.md)) и усиливает anchoring/poisoning. | Строго L0-индекс (`<= 1 KiB`, до 3 записей) в `dynamic_tail` (ранг 5) + ленивое чтение и IFC Taint Gate. |

## Последствия и проверка

- **Положительные:** сохраняются нефальсифицируемые поворотные точки прогона (`EpisodeTrace`) со сжатием 100x-1000x, детерминированно ловятся процессные противоречия и умолчания (`GroundChronicle`), а межпоколенческие уроки защищены от отравления и поломки KV-кэша.
- **Компромиссы:** Фаза 2 требует обязательного A/B-подтверждения на реальных задачах перед включением по умолчанию; при включённом IFC Taint самоотчёт агента отбрасывается fail-closed.
- **Способ проверки:**
  - тесты пакета `internal/coordinator` (`internal/coordinator/parsers_test.go`, `internal/coordinator/ledger_test.go` и тесты `EpisodeRecorder`) — разбор множественных `tool_use`/`tool_result`, `TestFailureDigest`, откат ошибочных `Edit`, `EpisodeTrace` (`abandoned_edit`, `test_fail -> pivot -> test_pass`, `<= 8 KiB`);
  - тесты пакета `internal/gitcheck/factsheet` (`internal/gitcheck/factsheet/factsheet_test.go` и тесты `GroundChronicle`) — все 8 проверок процессного `Grounding` и epistemic tagging без импорта `coordinator`;
  - тесты пакета `internal/desk/orchestration/coordination` — сквозное подключение `EpisodeRecorder` к воркеру;
  - `vrn agent spec validate`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.
