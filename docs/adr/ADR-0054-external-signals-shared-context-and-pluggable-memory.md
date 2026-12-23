---
status: proposed
affects_c4: [desk, desk-orchestration, desk-transaction, desk-shared, knowledge, model, security, coordinator, coord, rag, agent, ui-api, ui-desk, ui-hq, macos-shell]
capabilities: [mail, context-sources, agent-inbox, desk-workbench, work-review, coordinator-waves]
---

# ADR-0054: Протокол внешних сигналов Signal v1, ранжирование знаний по происхождению (`human` vs автомат) и подключаемая память (`SharedContextProvider`)

> Развивает [ADR-0010](ADR-0010-context-folding-and-bitemporal-memory.md), [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md), [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md), [ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md), [ADR-0039](ADR-0039-cache-aware-context-prefix.md) и [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md); работает в паре с [ADR-0055](ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md) (двусторонний MCP и `Published Result`).

## В трёх правилах (объяснение за 60 секунд)

1. **Подключаем источники, передаём только значимое — и всегда видно, где человек, а где автомат.** В ядре Vernier нет SDK Jira, почтовых клиентов, OAuth внешних сервисов и фоновых синкеров ([ADR-0047](ADR-0047-product-boundaries-and-non-goals.md)). Внешний источник работает как отдельный плагин (или ассистент через MCP `sdd_propose_signal` из [ADR-0055](ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md)) в конверте `Signal v1` с историей ревизий (`observe` / `withdraw`), явным `author.kind` (`human` / `external_ai` / `unknown`) и серверным `delivered_by`. Во всей системе решения и знания несут неизменяемую ось **`origin`** (`machine_verified`, `human_direct`, `human_via_assistant`, `delegated_auto`, `agent_derived`, `external_ai`): автоприёмка A2/A4 и сводки агентов никогда не маскируются под ручное решение человека.
2. **Ранжирование — это слоты, эпистемическая роль и C4-близость, а не плоский множитель.** Внешние сигналы, документация (`llms.txt` -> `sitemap.xml` -> префикс-обход, пакеты с semver, drag-and-drop папок) и память сходятся в единый контур знаний, где разделены разрешение конфликтов (решётка 4 ролей), слотированные квоты окна агента (внешние доки не могут вытеснить ADR, но и случайное упоминание в ADR не хоронит точную API-документацию пакета) и дифференцированная свежесть (ADR не «протухают» по часам, а `T5`-наблюдения затухают).
3. **Общая память координатора подключаема и детерминированно инвалидируется.** Координатор собирает бюджетируемый контекст через `SharedContextProvider` (`Recall` / `Retain` / фоновый `Reflect`) поверх встроенного PG17 и опционального Hindsight. При обновлении/отзыве `Signal v1` или смене `content_sha256` по графу `derived_from` синхронно срабатывает `stale_input` во всех слоях — без «памяти-призрака» (ghost memory).

## Контекст

Развитие автономного координатора, встроенного PG17 RAG ([ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md)) и карантина входящих ([ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md)) выявило пять системных разрывов, которые невозможно закрывать разрозненными точечными правками:

1. **Жёсткая привязка входящих к историческим каналам и отсутствие «живых оснований».** Текущий карантинный вход `POST /api/ingest` и таблица `message_provenance` ограничивают каналы закрытым списком (`eml`, `jira`, `messenger`), используют один общеинстансовый токен вместо привязки `(project, connection)` и не поддерживают протокольные ревизии (`replaces`), проверку совпадения тела при повторной доставке и отзыв сигнала (`withdraw`). Если требование из Jira или почты, на которое опирается план, изменилось или отозвано, Vernier не может детерминированно пометить зависимые черновики как `stale_input` и показать сравнение редакций.
2. **Недоиспользование RAG и фрагментированный ингест документации.** Встроенный гибридный RAG на PostgreSQL 17 (`internal/rag`) уже даёт FTS, `pg_trgm`, RRF и опциональный `VRN_EMBED_URL`, но не умеет структурированно индексировать внешнюю документацию библиотек (по стандарту `llms.txt` / `sitemap.xml` / префикс-обход), собирать локальную документацию пакетов или принимать перетаскивание целых каталогов из браузера и `Vernier.app`. В UI контуры «Знания», «RAG» и «Внешние сигналы» разведены по разным поверхностям.
3. **Отсутствие управляемого общего контекста и долговременной памяти между агентами.** Координатор запускает параллельных воркеров (`PLAN`, `dispatch`, `resume`) и `Chief`, но у него нет единого контракта, чтобы передавать им общий проектный контекст (закреплённый бриф смены, соглашения волны, релевантные знания из RAG и уроки прошлых волн) и опционально подключать внешние системы агентной памяти вроде Hindsight без привязки ядра к конкретному вендору и без потери prompt prefix cache ([ADR-0039](ADR-0039-cache-aware-context-prefix.md)).
4. **Риск деградации контекста (Context Rot) и «памяти-призрака» (Ghost Memory).** Эмпирические исследования показывают два независимых сбоя при наивной интеграции RAG и памяти:
   - по данным Chroma Research (2025, 18 моделей) и Anthropic Context Engineering (2025), качество рассуждений и recall падают задолго до лимита контекстного окна, а тематически близкие устаревшие дистракторы вредят сильнее случайного шума;
   - по данным Zep/Graphiti (2025) и MemStrata (2026), векторное сходство почти не различает актуальный и устаревший факт (AUROC ~0.59, 15-40% ошибок), а по бенчмарку STALE (2026) даже передовые LLM на неявных конфликтах памяти достигают лишь ~55.2% точности. Следовательно, нельзя полагаться ни на плоский векторный RAG, ни на TTL, ни на один лишь LLM-детектор противоречий.
5. **Рассогласование модели доверия, плоское ранжирование и смешение «человек vs автомат».** В Desk действует двумерная решётка IFC `integrity (trusted|untrusted) x confidentiality (public|private)` ([ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md)), тогда как `internal/rag/provenance.go` использует одномерный `TrustLevel`, а `internal/rag/hybrid_rrf.go` (`FuseHybridRRF`) и `internal/rag/doc_chunker.go` (`TierWeight`) ранжируют всё плоским произведением `rrf * TierWeight` — не различая код, ручное решение человека, автопринятый артефакт (`system:green_autopilot`), внешний сигнал человека, semver-документацию и догадку бота. При добавлении скрейпера, внешних сигналов и записываемой памяти это усиливает угрозу непрямой инъекции (XPIA, OWASP LLM01), «спящих промптов» (OWASP ASI06, MINJA 2025) и «отмывания происхождения» (provenance laundering).

## Решение

### 1. Тонкий открытый протокол внешних сигналов `Signal v1` и «живые основания»

В соответствии с [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md) ядро Vernier не содержит SDK поставщиков, OAuth внешних сервисов, парсеров почты/вложений, фоновой синхронизации внешних систем и исполняемого кода сторонних плагинов. Новый внешний источник подключается как независимый процесс без пересборки Vernier и без миграций схемы БД.

#### 1.1. Три сущности ядра

| Сущность | Владелец | Назначение и инварианты |
| :--- | :--- | :--- |
| **Plugin** | Внешняя программа | Самостоятельный процесс/сервис на любом языке со своим жизненным циклом и кредами внешней системы. Не имеет прямого доступа к БД, Git или операторским API Vernier. |
| **Connection** | Оператор в Vernier | Явная привязка одного внешнего источника к одному проекту: `connection_id`, `project_id`, `status` (`enabled \| paused \| revoked`), `mode` (`snapshot \| watch`), политика приватности (`public \| private` по умолчанию), опциональный доверенный HTTPS-хост для построения ссылок на оригинал и scoped-токен уровня `(project_id, connection_id)`. |
| **Signal** | Ядро Vernier | Иммутабельная история ревизий выбранного фрагмента информации, привязанная к композитным ключам объекта `(project, connection, item)`, доставки `(project, connection, item, revision)` и треда `(project, connection, thread)`. |

#### 1.2. Контракт конверта `Signal v1` (push-уведомление + опциональный pull)

Вдохновляясь CNCF CloudEvents v1.0.2 (композитная дедупликация `(source, id)` и метаданные `subject`/`time`/`dataschema`) и паттерном тонкого уведомления MCP Resources (claim-check: лёгкий сигнал на вход, тяжёлый контент только по явному запросу), контракт `signal.v1` (`urn:vernier:signal:v1`, строгая JSON Schema с `additionalProperties: false`) фиксирует:

- **Обязательные поля:** `schema` (`"urn:vernier:signal:v1"`), `op` (`"observe" | "withdraw"`), `item` (стабильный ключ сущности в источнике), `revision` (непрозрачный идентификатор редакции), `replaces` (ожидаемый текущий `head` ревизии для CAS-проверки; пуст для первой ревизии).
- **Полезная нагрузка для `observe`:** `title` (1..180 символов), `text` (чистый текст 1..4000 символов без HTML и бинарных вложений), `author` (`{label, kind: "human" | "external_ai" | "unknown"}`; если `kind` опущен, сервер нормализует его в `"unknown"`, никогда не угадывая `"human"`), опционально `thread` и относительный `path` (резолвится сервером строго против HTTPS-хоста из `Connection` — защита от SSRF и подмены ссылок).
- **Разделение автора и канала доставки (`author` + серверный `delivered_by`):** поле `author` описывает первоисточник текста, а сервер отдельно фиксирует неизменяемый канал доставки `delivered_by` (`bound_connection` для привязанного плагина Jira/почты vs `assistant_relay` при пересылке через MCP `sdd_propose_signal` из [ADR-0055](ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md)). Оператор в карточке всегда видит честную разницу между «Ирина · `human` (Jira)», «Ирина · `human` (переслано через ассистента)» и «Jira AI · `external_ai`».
- **Явно запрещено в конверте:** `project`, `connection`, права доступа, `delivered_by`, уровень доверия (`integrity`), приватность (`confidentiality`), команды агенту, сырой HTML и произвольные вложения. Все политики задаются исключительно сервером Vernier из `Connection` и контекста аутентификации.
- **Детерминированные квитанции доставки:**
  - `200 accepted` — новая ревизия принята и записана в карантин;
  - `200 duplicate` — точное совпадение ключа `(project, connection, item, revision)` и нормализованного тела (идемпотентный no-op);
  - `409 key_conflict` — тот же ключ доставки, но другое содержимое (защита от подмены ревизии);
  - `409 revision_conflict` — `replaces` не совпадает с текущим `head` (защита от out-of-order перезаписи);
  - `409 thread_conflict` — конфликт привязки треда;
  - `422 invalid_revision` — нарушение схемы или инвариантов ревизии;
  - `200 withdrawal_recorded` — зафиксирован финальный отзыв `op: withdraw`; повторная запись в отозванный `item` возвращает `409 withdrawn`;
  - `403 paused` — соединение приостановлено или отозвано оператором.

#### 1.3. Живые основания (living provenance)

Сигнал поступает в существующую секцию «Внешние сигналы» ([ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md)) с теми же действиями оператора: **Проверить**, **Использовать** (в черновик), **Оспорить**, **Скрыть**, **Открыть оригинал**.

- При поступлении новой ревизии `observe` с `replaces = old_rev` старая ревизия не удаляется: фиксируется `wasRevisionOf`, оператор видит маркер «Источник изменён. Требуется пересмотр решения» и сравнение редакций; утверждённый план при этом не мутируется автоматически. Вместо автосинхронизации система требует явного выбора **направления расхождения (sync direction)**: исправить код под новое требование, обновить черновик спецификации/плана со ссылкой на новую ревизию, оспорить изменение или пометить сигнал историческим.
- При поступлении `withdraw` фиксируется `wasInvalidatedBy`, и все зависимые черновики, утверждения (`claim`) и производные записи памяти детерминированно получают статус `stale_input`.
- Исторический эндпоинт `POST /api/ingest` сохраняется на период перехода как адаптер совместимости поверх нового ядра ревизий; эталонными внешними плагинами v1 выступают отдельный плагин почты (проверка приватности и выборочной передачи абзаца) и отдельный плагин Jira (проверка цепочки ревизий и `withdraw`).

---

### 2. Сквозная ось происхождения решений (`origin`) и глубокое ранжирование информации

Чтобы система и человек всегда однозначно отличали машинный факт, осознанное решение человека, действие автопилота и вывод ИИ, вводится единая серверная ось **`origin`** и трёхмеханизмное ранжирование взамен плоского `rrf * TierWeight` в `internal/rag/hybrid_rrf.go`.

#### 2.1. Шесть типов происхождения (`origin`) и шкала рангов (`T0`–`T5`)

| `origin` | Ранг | Примеры | Может отменить `human_direct`? |
| :--- | :--- | :--- | :--- |
| **`machine_verified`** | `T0` | Код на `HEAD`, `git_proof`, A0 Evaluator, AST `test-guard`, `reflexion`/`erosion`, подтверждённый `deployment`-сигнал из системы выпуска | Нет — при расхождении с нормой фиксирует явный `≠` (drift) |
| **`human_direct`** | `T1` | Принятые ADR, OpenSpec, ручные решения A1–A4, Pinned Brief, `WaveConventions`, подтверждённый `claim` человека, `author.kind = human` через `bound_connection` (`T2` до переноса в решение) | Да (в рамках RBAC) |
| **`delegated_auto`** | `T1-auto` | Автоприёмка A2/A4 (`system:green_autopilot`), автопланировщик (`PLAN`-воркер), `coordinator:chief` в пределах политики оператора | **Нет** — операционно валидно, но строго ниже `human_direct`; не перезаписывает ручные решения и может быть подтверждено человеком до `human_direct` |
| *Курируемая документация* | `T3` | Локальная документация пакетов с semver-привязкой (`go.mod` / `package.json`), `@Docs` (`llms.txt` -> `sitemap.xml`), загруженные оператором папки | Нет (управляет справкой по внешним API, не переопределяет `T0`/`T1` проекта) |
| **`human_via_assistant`** / `unknown` | `T4` | Новые сигналы в карантине, `human` через `assistant_relay`, нетипизированные вебхуки, `sdd_propose_note` | Нет (0% квоты для воркеров) |
| **`agent_derived`** / **`external_ai`** | `T5` | `Observations` и `Opinions` (`confidence`) из `SharedContextProvider` / Hindsight, сводки сессий, внешние боты (`author.kind = external_ai`) | Нет (только подсказка/гипотеза с `derived_from`) |

#### 2.2. Три раздельных механизма ранжирования

1. **Разрешение конфликтов (решётка 4 эпистемических ролей, не скаляр):**
   - *Описательное («как есть»)* -> оракул `machine_verified` (`T0`);
   - *Нормативное («как должно быть»)* -> оракул `human_direct` (`T1`) строго выше `delegated_auto` (`T1-auto`) и `T2` (смена `T2` порождает `stale_input`, сохраняя действующий план); противоречие *Описательное != Нормативное* никогда не затирает одну сторону другой, а фиксирует явный `≠` (drift);
   - *Справочное (внешние API)* -> точное совпадение semver из lock-файла и официального `llms.txt` (`T3`);
   - *Эвристическое (опыт/гипотезы)* -> `T5`, не противоречит `T0`/`T1` (при конфликте автоматически помечается `contradicted` / снижается `confidence`).
2. **Слотированное бюджетирование контекста агентов (Stratified Quotas вместо одного плоского top-k):**
   - **Слот 1 (`T0` + `T1`):** гарантированный резерв в стабильном префиксе ([ADR-0039](ADR-0039-cache-aware-context-prefix.md)); keyword-stuffing во внешней документации или тикете физически не может вытеснить ADR или Pinned Brief.
   - **Слот 2 (`T2`):** только подтверждённые `human`-сигналы, связанные с текущей задачей/компонентом (`dynamic_tail`).
   - **Слот 3 (`T3`):** выделенная квота под semver-документацию импортируемых пакетов и `@Docs` (`dynamic_tail` + JIT по URI) — точная сигнатура библиотеки не хоронится проходным упоминанием в ADR.
   - **Слот 4 (`T5`):** жёсткий потолок `<= 15%` от `dynamic_tail` (top 3–5 записей с `confidence` и `derived_from`).
   - **Слот 5 (`T4`):** `0%` для автономных воркеров (`PLAN` / `dispatch` / `resume`).
3. **Два режима ранжирования для человека в UI + структурная близость C4 (`locality`) и объяснимость (`RankExplanation`):**
   - В поиске («Знания») выдача группируется или маркируется `(T0..T5 + origin: человек / автопилот / машина / ИИ)` с ранжированием внутри группы по `RRF * locality_boost`, где `locality` опирается на граф реальности Vernier (`openspec/architecture.yaml`): `L0` (пути/критерии задачи) -> `L1` (C4-компонент `affects_c4`, `capabilities`, `WaveConventions`, реальные импорты пакета) -> `L2` (общепроектные инварианты) -> `L3` (внешнее/смежный проект).
   - В триаже («Внешние сигналы» / «Сегодня») сортировка идёт по **радиусу поражения (blast radius)**: `stale_input` на активной задаче -> `≠` с кодом -> непроверенный `human` через `bound_connection` по активному C4 -> `human_via_assistant` -> `external_ai` в свёрнутом хвосте.
   - Каждый результат `Recall`, поиска и UI несёт структурированный **`RankExplanation`** (`tier`, `epistemic_kind`, `origin`, `delivery`, `locality`, `freshness`, `observed_at`, `last_verified_at`, `time_weight`, `slot`), а ранжирование выполняется **строго после** серверной фильтрации 2D IFC + RBAC (исключая side-channel сдвига рангов от `private`-записей).

#### 2.3. Учёт времени и дифференцированная свежесть по слоям

Время учитывается **во всех слоях**, но раздельно как **жёсткая валидность** (не отменяет решения по часам) и **временной фактор ранжирования/пересмотра (`time_weight` + `verification_age`)**

| Слой | Жёсткая валидность (без тихого удаления по часам) | Как время влияет на ранжирование и триаж |
| :--- | :--- | :--- |
| **`T0` (`machine_verified`)** | Точное совпадение `tree_sha` / `input_digest` | По `observed_at` более свежее подтверждение (например, новый прогон или деплой) приоритетнее старого на той же ревизии |
| **`T1` (`human_direct`)** | Действует до явного `superseded` / `wasRevisionOf` | **Ограниченный `time_weight` (`0.85..1.00`)**: при равной релевантности и `locality` свежее решение/ADR и свежий Pinned Brief стоят выше старого, но фундаментальный `ADR-0001` никогда не выпадает. Дополнительно отслеживается **`verification_age + commit_churn`**: если код затронутого C4-компонента активно менялся, а `T1` давно не перепроверялся, поднимается мягкий сигнал на ревью |
| **`T1-auto` (`delegated_auto`)** | Валиден по `tree_sha` + политике автономии | Возраст без ручного ревью повышает приоритет попадания в выборочный аудит оператора |
| **`T2` (внешний `human`)** | `(connection, item, head_revision)` + `withdraw` | Умеренный `time_weight` по `observed_at` / `recorded_at`: свежие уточнения от человека и свежие ревизии ранжируются выше старых; давние незакрытые сигналы помечаются для ревизии |
| **`T3` (документация)** | `semver_match` из lock-файла + `content_sha256` / `ETag` (смена мажорной версии -> `version_mismatch`) | Умеренный `time_weight` по `fetched_at` / `last_verified_at`: недавно переиндексированная документация приоритетнее давно не проверявшейся, а возраст запускает фоновый условный ресинк (`If-None-Match`) |
| **`T5` (`agent_derived` / Hindsight)** | Граф `derived_from` (`active` / `stale_input`) | **Выраженный `time_weight` (`0.30..1.00`)** по возрасту и числу правок (`churn`) связанных файлов до фоновой перепроверки `Reflect` |

---

### 3. Единый курируемый контур знаний и лестница ингеста документации

Все не-Git источники знаний (внешние сигналы, веб-документация, локальная документация пакетов и загруженные каталоги) сводятся в единый каталог знаний поверх PostgreSQL 17 ([ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md)) и общую поверхность UI «Знания» в Sliding Desk.

#### 3.1. Лестница обнаружения веб-документации (Discovery Ladder)

Скрейпер документации (по аналогии с `@Docs`) обязан избегать слепого обхода HTML как первичного метода и пробовать источники строго в порядке:

1. **`/llms.txt` и `/llms-full.txt`** (стандарт Answer.AI / llmstxt.org) — авторский курируемый индекс чистого Markdown без HTML-навигации, баннеров и скриптов.
2. **`sitemap.xml`** (с `<lastmod>` и проверкой `<link rel="canonical">` + редиректов) — детерминированный список URL без циклического обхода графа ссылок и дублей query-параметров.
3. **Ограниченный prefix-crawl** (`entrypoint` + строгий `prefix` + жёсткие лимиты глубины, числа страниц, размера и одного хоста) — только как fallback при отсутствии `llms.txt` и `sitemap.xml`, с защитой от SSRF (`internal/research` / `internal/security`) и возможностью перепривязки канонического префикса без «залипания».

#### 3.2. Инкрементальный ресинк, пакеты и универсальный перенос папок

- **Условный HTTP-ресинк:** для веб-источников сохраняются `ETag` (`If-None-Match`), `Last-Modified` (`If-Modified-Since`), `canonical_url` и `content_sha256` нормализованного Markdown. Ответ `304 Not Modified` на уровне индекса пропускает переиндексацию с нулевой стоимостью; при смене снапшота исчезнувшие страницы помечаются как отозванные (tombstones), а не оставляются в индексе навсегда.
- **Локальная документация пакетов и semver-привязка (урок Context7):** оффлайн-сбор документации зависимостей проекта (`go.mod` / `package.json` / локальные README и docs пакетов) с привязкой к конкретной semver-версии модуля из lock-файла, чтобы агенты читали API ровно той версии, которая подключена в репозитории (исключая галлюцинации методов из старых или будущих мажорных версий). Внешние реестры вроде Context7 могут использоваться лишь как опциональные read-only MCP-источники с тем же периметром `untrusted_external` и hash-pinning, не заменяя локальный автономный индекс PG17.
- **Универсальный drag-and-drop папок и файлов:** в Web UI (через File System / webkitEntry traversal с фильтрацией бинарников, невидимого Unicode и секретов) и в нативном `Vernier.app` (через `WKWebView` bridge с проверкой loopback/trusted origin по [ADR-0053](ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md)) оператор может перетащить локальную папку или файл прямо в «Знания»; сервер индексирует текстовые документы в PG17 RAG с сохранением относительного пути и `content_sha256`.

---

### 4. Подключаемый контур общей памяти координатора (`SharedContextProvider`)

Чтобы координатор мог передавать агентам общий контекст без Context Rot и без жёсткой привязки к одному хранилищу, вводится узкий Go-интерфейс **`SharedContextProvider`** в контуре `coordinator` / `knowledge` с двумя базовыми операциями — **`Recall`** (чтение с бюджетом и фильтрацией доступа) и **`Retain`** (запись структурированного эпизода/наблюдения с provenance) — и опциональным фоновым циклом **`Reflect`** (sleep-time консолидация вне горячего цикла запуска агента).

#### 4.1. Трёхслойная сборка контекста и сохранение Prompt Prefix Cache

В соответствии с Anthropic Context Engineering (2025), Chroma Context Rot (2025) и [ADR-0039](ADR-0039-cache-aware-context-prefix.md) сборка контекста для `PLAN`, `dispatch`, `resume` и `Chief` следует строгим правилам бюджета и порядка секций:

| Слой | Содержимое | Куда попадает ([ADR-0039](ADR-0039-cache-aware-context-prefix.md)) | Лимит и жизненный цикл |
| :--- | :--- | :--- | :--- |
| **Слой 0: Pinned Core** | Закреплённый проектный/сменный бриф оператора + актуальные `WaveConventions` ([ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md)), разделённые на **role-scoped срезы** (`global`, `plan`, `worker`, `chief`) против over-triggering | Стабильный префикс (секция `task_state` / закреплённый блок с версионным хешем) | Жёсткий бюджет (<= 200 строк / ~1.5K токенов на срез); меняется только оператором или через версионированный commit/gate; не дублирует команды механических гейтов A0. |
| **Слой 1: Progressive Disclosure Index** | Лёгкий каталог указателей: URI, заголовок, источник, `revision`/`content_sha256`, метка доверия и 1-2 строки аннотации | `dynamic_tail` (не ломает `stable_prefix_sha`) | Компактный top-k после RRF + rerank; никаких сырых дампов полных веб-страниц или логов в стартовый промпт. |
| **Слой 2: JIT Retrieval & Subagent Compaction** | Полное чтение выбранного узла по URI (`vrn agent rag` / `MCP resources/read`) или делегирование чтения субагенту с возвратом сжатой сводки (~1-2K токенов) | По запросу во время хода (tool output) | Ленивая подгрузка по требованию; старые длинные трассировки сворачиваются с сохранением ссылок на первоисточники. |

#### 4.2. Композиция провайдеров: Local PG17 по умолчанию + опциональный Hindsight

- **`LocalPG17Provider` (включён всегда, zero external daemons по [ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md)):** обслуживает Pinned Brief, `WaveConventions`, подтверждённые `claims`, индексированную документацию (`@Docs`, пакеты, папки) и гибридный PG17 FTS + `pg_trgm` + RRF поиск.
- **`HindsightProvider` (opt-in внешний адаптер через HTTP/MCP, аналогично `VRN_EMBED_URL` в [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md)):** подключается конфигурацией оператора, партиционируется строго по `(project_id, bank_scope)` (аналог `group_id` в Graphiti / memory bank в Hindsight) и задействует эпистемическое разделение Hindsight (Latimer et al., 2025):
  - `World Facts` (подтверждённые факты домена),
  - `Agent Experiences` (хронологический журнал действий, ошибок проверок, трений `agent_friction_report` и успешных приёмов волн),
  - `Observations` (консолидированные сводки по модулям/сущностям),
  - `Opinions` (гипотезы с явным `confidence` в `[0, 1]`, никогда не выдаваемые за жёсткие правила).
- **Разделение hot-path и sleep-time (Letta 2025, Hindsight CARA):** на горячем пути (`dispatch` / `PLAN`) выполняется только быстрый `Recall` с жёстким таймаутом и деградацией fail-open к `LocalPG17Provider` (агент никогда не блокируется из-за недоступности внешнего банка памяти) и лёгкий асинхронный `Retain` после завершения шага. Тяжёлая консолидация (`Reflect`), дедупликация и пересчёт устаревших сводок выполняются исключительно в фоне.
- **Явный отказ от конкурентных мутабельных блоков:** параллельные воркеры никогда не редактируют общий текстовый блок in-place (паттерн legacy Letta Shared Memory Blocks с потерянными правками last-writer-wins). Общие правила и Pinned Brief обновляются только версионированно (CAS-ревизия или Git/OpenSpec-коммит), а воркеры пишут только append-only эпизоды с явным `run_id` и `provenance`.

---

### 5. Межслойная би-темпоральная инвалидация и защита от «памяти-призрака»

Чтобы обновлённые или отозванные внешние сигналы и документы не оставались в виде «ghost memory» в RAG или внешнем банке памяти (Hindsight), все слои связываются единым контрактом происхождения на базе **W3C PROV-DM / PROV-CONSTRAINTS** и **би-темпоральной модели** (Zep/Graphiti 2025, MemStrata 2026, [ADR-0010](ADR-0010-context-folding-and-bitemporal-memory.md), [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md)):

1. **Единый паспорт источника (Source Anchor):** каждая сущность в `Signal v1`, PG17 RAG, `claims` и `SharedContextProvider` несёт канонический ключ `(source_uri, revision, content_sha256)` и четыре временных метки:
   - *Valid Time ($T$):* `valid_from`, `valid_to` (`NULL`, пока факт актуален в предметной области);
   - *Transaction Time ($T'$):* `recorded_at`, `superseded_at` / `invalidated_at`.
2. **Content-Addressed Provenance DAG (Salsa / Build Systems a la Carte):** любая производная запись памяти (сводка, `Observation`, `Opinion`, извлечённый факт, чанк RAG) хранит `derived_from: [(source_uri, revision, content_sha256)]`, `generated_by` и статус `active | stale_input | superseded | invalidated`.
3. **Детерминированный каскад вместо TTL и гаданий LLM:**
   - при `Signal v1 observe` с `replaces = old_rev` (`wasRevisionOf`), при `Signal v1 withdraw` (`wasInvalidatedBy`), при изменении `content_sha256` веб-страницы/пакета/папки или при удалении файла в Git сервер **детерминированно** закрывает старую запись (`superseded_at = now`) и по обратному индексу `derived_from` переводит зависимые утверждения и записи памяти в `stale_input` (с отправкой события инвалидации `Invalidate(source_uri, old_revision, reason)` во все подключённые `SharedContextProvider`, включая Hindsight);
   - **Early cutoff:** если фоновый пересчёт `stale_input`-сводки дал идентичный нормализованный хеш, каскад дальше не распространяется;
   - **Недеструктивное закрытие:** физический `DELETE` не используется — закрытые записи исключаются программным фильтром на активном `Recall`-пути (`valid_to IS NULL AND invalidated_at IS NULL`), но остаются доступными для расследования *as-of* («на какие основания опирался агент в запуске N»).

---

### 6. Единый периметр безопасности 2D IFC, CaMeL / Spotlighting и защита от Memory Poisoning

Сквозная модель доверия объединяет существующие инварианты [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md) и [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md) с современными практиками защиты от XPIA и отравления памяти (Microsoft Spotlighting 2024, Google DeepMind CaMeL 2025, OWASP LLM01 / ASI06, MINJA 2025):

1. **Унификация 2D IFC во всех слоях:** одномерный `TrustLevel` в `internal/rag/provenance.go` приводится к общей двумерной решётке Desk `integrity (trusted_local | endorsed | untrusted_external) x confidentiality (public | private)`. Клиент, плагин или внешний банк памяти не могут повысить уровень доверия или снять приватность; фильтрация по субъекту (`operator` vs `agent`) выполняется на сервере до выдачи в `Recall`, поиск, SSE и MCP.
2. **Разделение Control Flow и Data Flow (принцип CaMeL + Spotlighting):**
   - все входящие внешние сигналы (`Signal v1`), скрейпленные веб-страницы и непроверенные документы имеют `integrity = untrusted_external`;
   - их структурированный разбор выполняется только в карантинном экстракторе без write/exec-инструментов (существующий контур `IntakeSpoke` из [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md), аналог Q-LLM в CaMeL);
   - при вынужденной передаче фрагментов `untrusted_external` в контекст LLM они проходят санитизацию скрытого Unicode и секретов (`internal/security`) и оборачиваются в рандомизированные границы со структурным datamarking (Spotlighting), явно отделяющим данные от инструкций;
   - недоверенные данные никогда не запускают напрямую привилегированные действия (создание/изменение утверждённого плана, запись в Git, сетевой egress, автоприёмку A2/A4) без capability-проверки или явного решения оператора.
3. **Защита от MCP Tool Poisoning, Rug Pull и Rules Backdoors (Invariant Labs / Snyk, CVE-2025-54135):**
   - Для любого внешнего MCP-провайдера памяти или документации (например, Hindsight MCP или Context7) Vernier при подключении фиксирует **криптографический SHA-256 пин схем и описаний инструментов (`tool_schema_sha256`)**; скрытое изменение `description` или набора параметров на стороне внешнего сервера (rug pull) немедленно переводит подключение в fail-closed `paused` до явного переутверждения оператором;
   - все загружаемые через drag-and-drop файлы/папки, внешние сигналы и скрейпленные страницы проходят очистку невидимого Unicode и проверку на скрытые инструкции до попадания в индекс (защита от Rules File Backdoors и markdown smuggling);
   - жёсткие инварианты безопасности и записи обеспечиваются механическими границами (`vrn hook`, A0 Evaluator, серверный ACL), а не текстом Pinned Brief или `AGENTS.md`.
4. **Защита долговременной памяти от Memory Poisoning и Provenance Laundering (OWASP ASI06 / MINJA):**
   - **Потолок доверия (Authority Ceiling):** производная запись памяти никогда не может получить `integrity` выше минимального `integrity` своих входов `derived_from` без явного действия оператора;
   - **Write-time Provenance Gate:** автоматический `Retain` из сессии, содержащей `untrusted_external` контент, может писать только в изолированное пространство `untrusted_observations` и **физически заблокирован** от записи в Pinned Brief, `WaveConventions`, системные промпты и процедурные правила (запрет неконтролируемой самомодификации процедурной памяти, отмеченной как ключевой риск в LangMem);
   - **Аудит памяти:** каждая запись, смена статуса и отзыв в `SharedContextProvider` журналируются с `actor_id`, `run_id` и `derived_from`.

---

### 7. Поэтапная траектория внедрения

Реализация разбивается на независимые вертикальные этапы без «большого взрыва»:

- **Этап 1 — Курируемый ингест знаний и интеграция локального RAG в Координатор:** лестница `llms.txt` -> `sitemap.xml` -> prefix-crawl, оффлайн-сбор документации пакетов, универсальный drag-and-drop папок (Web + macOS `WKWebView` bridge), единая вкладка «Знания» и бюджетируемая подача локального RAG в `PLAN` / `dispatch` / `Chief`.
- **Этап 2 — Контракт `SharedContextProvider`, Pinned Brief и унификация 2D IFC:** выделение Go-интерфейса `Recall` / `Retain` / `Invalidate`, выравнивание `internal/rag/provenance.go` с 2D IFC, добавление версионированного Pinned Project/Shift Brief (в `dynamic_tail` / стабильном префиксе по [ADR-0039](ADR-0039-cache-aware-context-prefix.md)) и write-time provenance gate.
- **Этап 3 — Ядро протокола `Signal v1` и живые основания:** SQL-миграция таблиц `connection` и ревизий сигналов, расширение `message_provenance` каналом `external`, scoped-токены `(project_id, connection_id)`, эндпоинт `Signal v1` со всей матрицей квитанций (`accepted`, `duplicate`, `key_conflict`, `revision_conflict`, `withdrawal_recorded`, `withdrawn`, `paused`) и каскад `stale_input` + UI сравнения редакций.
- **Этап 4 — Эталонные внешние плагины и внешний адаптер памяти (`HindsightProvider`):** вынос эталонных плагинов почты и Jira в отдельные репозитории поверх `Signal v1`, а также opt-in адаптер `HindsightProvider` (HTTP/MCP) с пробросом `Invalidate(source_uri, revision)` и фоновой консолидацией `Reflect`.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Встраивать клиенты Jira, IMAP/maildir, Slack и OAuth-настройки прямо в `vrn-desk` | Нарушает [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md), раздувает бинарник и поверхность атаки, требует пересборки ядра и миграций под каждый новый источник и тянет в Vernier полный импорт шума. | Открытый протокол `Signal v1` (`Plugin` + `Connection` + `Signal`) с внешними процессами-плагинами и выборочной передачей только значимых фрагментов. |
| Использовать плоский векторный RAG, общий `rrf * TierWeight` или TTL-кэш как долговременную память и ранжирование | Векторное сходство не отличает актуальный факт от устаревшего (AUROC ~0.59, 15-40% ошибок ghost memory); плоский множитель смешивает релевантность с авторитетностью (`T1` хоронит точную API-доку `T3` или наоборот) и стирает разницу `human_direct` vs `delegated_auto`; TTL создаёт silent staleness либо ложно старит принятые ADR. | Ось `origin` (`human_direct` vs `delegated_auto` vs `machine_verified` vs `agent_derived`), слотированные квоты по 4 эпистемическим ролям, C4-locality, дифференцированная свежесть и Content-Addressed Provenance DAG с детерминированным каскадом `stale_input`. |
| Сделать Hindsight (или другой внешний демон памяти) обязательной зависимостью ядра | Противоречит принципу автономности из коробки ([ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md), [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md)) и ломает локальный оффлайн-режим Vernier. | Встроенный `LocalPG17Provider` работает из коробки без внешних демонов; `HindsightProvider` подключается как опциональный адаптер за интерфейсом `SharedContextProvider` с fail-open деградацией. |
| Разрешить параллельным воркерам напрямую редактировать общие текстовые блоки памяти или системные промпты | Гонки записи last-writer-wins (урок legacy Letta Shared Memory Blocks), prompt drift (риск процедурной памяти LangMem) и критический вектор sleeper-prompt отравления (OWASP ASI06 / MINJA). | Версионированный Pinned Brief под контролем оператора + append-only эпизодический `Retain` + write-time provenance gate и потолок доверия (authority ceiling). |
| Полагаться на слепой HTML-краулер для `@Docs` и вклеивать полные страницы в системный промпт | HTML-шум, SPA и антибот ломают обход; вклейка сырых дампов вызывает Context Rot (Chroma 2025) и инвалидирует prompt prefix cache ([ADR-0039](ADR-0039-cache-aware-context-prefix.md)). | Лестница `llms.txt` -> `sitemap.xml` -> ограниченный prefix-crawl с `ETag`/`content_sha256` + Progressive Disclosure (каталог указателей в `dynamic_tail` и JIT-чтение по URI). |

## Последствия и проверка

- **Положительные:**
  - Ядро Vernier остаётся компактным и вендор-независимым: любой новый внешний источник подключается внешним плагином по `Signal v1`, а внешняя память уровня Hindsight — через `SharedContextProvider` без переписывания координатора.
  - Появляется сквозное продуктовое свойство «живых оснований»: правка или отзыв внешнего требования, обновление документации пакета или сайта детерминированно помечают затронутые черновики, утверждения и записи памяти как `stale_input` без потери истории и без ghost memory.
  - Сохраняются автономность PG17 ([ADR-0026](ADR-0026-embedded-pg17-rag-replaces-openviking.md)), стабильность prompt prefix cache ([ADR-0039](ADR-0039-cache-aware-context-prefix.md)) и жёсткая защита от XPIA и отравления памяти (2D IFC + CaMeL/Spotlighting + write-time provenance gate).
- **Компромиссы:**
  - Требуется поэтапная миграция схемы БД (таблицы `connection`, ревизий сигналов и связей `derived_from`), выравнивание типов доверия между `internal/desk` и `internal/rag` и сопровождение спецификации JSON Schema `Signal v1`.
  - Внешние плагины и опциональный `HindsightProvider` несут собственный жизненный цикл установки; для их диагностики нужны прозрачные статусы `Connection` и телеметрия деградации в UI.
  - Двусторонняя публикация ответов во внешние системы сознательно оставлена за пределами `Signal v1` и подлежит отдельному решению после обкатки одностороннего приёма.
- **Способ проверки:**
  - Валидация самой ADR и спецификаций: `vrn agent spec validate`, `vrn agent adr show ADR-0054`, `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion`.
  - Протокольные тесты `Signal v1`: матрица всех квитанций (`accepted`, `duplicate`, `key_conflict`, `revision_conflict`, `thread_conflict`, `invalid_revision`, `withdrawal_recorded`, `withdrawn`, `paused`), строгая валидация схемы (`additionalProperties: false`), проверка изоляции scoped-токена `(project_id, connection_id)` и каскада `stale_input` при `observe`/`withdraw`.
  - Тесты ингеста документации: порядок Discovery Ladder (`llms.txt` -> `sitemap.xml` -> prefix-crawl), обработка `304 Not Modified`, дедупликация по `canonical_url` + `content_sha256`, tombstones удалённых страниц и SSRF-блокировка.
  - Тесты ранжирования и `SharedContextProvider`: разделение `origin` (`human_direct` строго выше `delegated_auto`, запрет перезаписи `human_direct` автоматом), слотовая изоляция (keyword-stuffed `T3`/`T5` не вытесняет `T1` из Slot 1, а `T3` по точному semver доступен в Slot 3), субъектное ранжирование строго после 2D IFC фильтрации (нет side-channel от `private`), ограниченный `time_weight` (`T1` в коридоре `0.85..1.00` без тихого истечения по часам, `T5` с выраженным decay, `T3` с `version_mismatch` и `fetched_at`), неизменность `stable_prefix_sha` при смене `Recall`-подсказок в `dynamic_tail`, role-scoped фильтрация `Pinned Core` (исключение over-triggering), детерминированная инвалидация `stale_input` при смене ревизии источника, запрет повышения `integrity` (authority ceiling), блокировка автоматического `Retain` из `untrusted_external` в доверенный Pinned Brief, fail-closed `paused` при изменении `tool_schema_sha256` внешнего MCP-провайдера (защита от rug pull) и fail-open деградация при таймауте внешнего банка памяти.
  - Локальный синтетический бенчмарк памяти (урок воспроизводимости LoCoMo / LongMemEval-V2): вместо опоры на вендорские цифры оцениваются раздельно 4 метрики — точность записи provenance, доля отсева устаревших фактов после `observe`/`withdraw`, retrieval recall@k и сохранение `stable_prefix_sha`.

## Исследовательские основания

- **Context Engineering и Context Rot:**
  - Anthropic Applied AI (Rajasekaran, P., Dixon, E., Ryan, C., & Hadfield, J., 2025). *Effective context engineering for AI agents*.
  - Anthropic (Schluntz, E., & Zhang, B., 2024). *Building effective agents*.
  - Chroma Research (Hong, K., Troynikov, A., & Huber, J., 2025). *Context Rot: How Increasing Input Tokens Impacts LLM Performance*.
- **Курируемая документация и протоколы сигналов:**
  - Howard, J. / Answer.AI (2024). *The `/llms.txt` proposal*.
  - Cursor `@Docs` & crawler registry.
  - CNCF *CloudEvents v1.0.2 Specification* и *Subscriptions API*.
  - *Model Context Protocol (MCP) — Server Resources & Subscriptions*. RFC 6570 *URI Templates*.
- **Внешняя память, би-темпоральность и детерминированная инвалидация:**
  - Latimer, C., Boschi, N., Neeser, A., et al. (2025). *Hindsight is 20/20: Building Agent Memory that Retains, Recalls, and Reflects*. arXiv:2512.12818
  - Rasmussen, P., Paliychuk, P., Beauvais, T., et al. (2025). *Zep: A Temporal Knowledge Graph Architecture for Agent Memory*. arXiv:2501.13956
  - Yadav, N. (2026). *Temporal Validity in Retrieval Memory: Eliminating Stale-Fact Errors for AI Agents over Evolving Knowledge* (MemStrata). arXiv:2606.26511
  - Chao et al. (2026). *STALE: Can LLM Agents Know When Their Memories Are No Longer Valid?* arXiv:2605.06527
  - Packer, C., et al. (2023/2024). *MemGPT: Towards LLMs as Operating Systems*. arXiv:2310.08560. Lin, K., et al. (2025). *Sleep-time Compute: Beyond Inference Scaling at Test-time*. arXiv:2504.13171. Letta Docs.
  - LangChain (2025). *LangMem SDK*.
  - W3C Recommendations (2013). *PROV-DM* и *PROV-CONSTRAINTS*.
  - Mokhov, A., Mitchell, N., & Peyton Jones, S. (2018/2020). *Build Systems a la Carte: Theory and Practice* (JFP). Salsa incremental computation.
- **Безопасность RAG, XPIA и защита от отравления памяти:**
  - Hines, K., Lopez, G., Hall, M., et al. (Microsoft Research, 2024). *Defending Against Indirect Prompt Injection Attacks With Spotlighting*. arXiv:2403.14720
  - Debenedetti, E., Shumailov, I., Carlini, N., Tramèr, F., et al. (Google DeepMind / ETH Zurich, 2025). *Defeating Prompt Injections by Design (CaMeL)*. arXiv:2503.18813
  - OWASP GenAI Security Project. *OWASP Top 10 for LLM Applications (`LLM01`, `LLM06`, `LLM08`) & Top 10 for Agentic Applications (`ASI01`–`ASI09`, `ASI06: Memory & Context Poisoning`)*.
  - Dong, S., Xu, S., He, P., et al. (2025). *Memory Injection Attacks on LLM Agents via Query-Only Interaction (MINJA)*. arXiv:2503.03704
  - Invariant Labs / Snyk (2025). *MCP Tool Poisoning Attacks & Rug Pulls* (`mcp-scan`); Aim Security / Check Point (2025). *CurXecute (CVE-2025-54135) & Rules File Backdoors* (обоснование `tool_schema_sha256` pinning и санитизации загружаемых файлов).
- **Индустриальная практика агентской документации, памяти и координации (2025-2026):**
  - Upstash *Context7* (`@upstash/context7-mcp`, `ctx7`) — semver-привязка документации и `llms.txt` для кодовых агентов.
  - Экосистема `AGENTS.md` (Linux Foundation Agentic AI Foundation) и `CLAUDE.md` — практика role-scoped инструкций (<= 200 строк) против over-triggering и отделения механических границ от промптов.
  - Сравнительный ландшафт и бенчмарки памяти: Cognee, Mem0, Supermemory, Hindsight, Zep; бенчмарки LoCoMo (Snap Research, ACL) и LongMemEval / LongMemEval-V2 (UCLA / Tencent AI Lab, ICLR) — разделение оценки хранения, отсева устаревших фактов и retrieval.
