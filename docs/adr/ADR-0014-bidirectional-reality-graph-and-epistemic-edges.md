---
status: accepted
affects_c4: [ui-api, ui-desk, desk, desk-orchestration, knowledge, spec-catalog, model]
capabilities: [spec-governance, context-sources, work-review, mail]
---

# ADR-0014: Единый двунаправленный граф реальности, эпистемические уровни рёбер и защита от шума хабов

> **Статус реализации и уточнение (v0.5.x):**
> - **Реализовано:** Этапы 1–2 (единый двунаправленный `RealityGraph`, эпистемические уровни, Graph Firewall, экспорт `GET /api/claims` и геометрия нитей).
> - **Отложено / не внедрено:** Этап 3 (`supersedes[]`/`relates_to[]` в `openspec.ADR` и вычисляемое поле `last_activity_at` в `state.sql` в коде отсутствуют).
> - **Актуализация путей и терминов:** исторический `c4:mail-ui` разбит на 5 UI-компонентов ([ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md)), в `openspec/architecture.yaml` теперь 24 C4-компонента (с учётом [ADR-0031](ADR-0031-desk-package-boundaries.md)); клиентский граф разнесён по `web/src/lib/reality-graph/`, представления листов — в `web/src/features/desk/sheets/*`, а CLI-валидация выполняется командой `vrn agent spec validate` ([ADR-0018](ADR-0018-vernier-rebrand.md)).

## В трёх правилах (объяснение за 60 секунд)

Когда в системе одновременно живут C4-компоненты, решения ADR, спецификации OpenSpec, сотни задач, диффы и внешние сигналы, вся модель связей держится на трёх простых правилах:

1. **Один честный граф вместо трёх парсеров.** Правый рельс «Связи», карта «Граф (`G`)», карточки документов и C4 читают единый двунаправленный граф (`RealityGraph`), построенный в первую очередь из проверяемых структурных источников (`architecture.yaml`, frontmatter ADR/OpenSpec, `Reflexion` AST, `plan_input`, `evidence`, `claims`), а не из разрозненных поисков подстроки. **Подмешивать несвязанные документы ради «красивого заполнения» запрещено.**
2. **У каждого ребра есть смысл в обе стороны и уровень достоверности.** Связь никогда не бывает безымянной: в сторону разработчика она читается как *«ограничена решением»*, в сторону архитектора — как *«реализуется в задаче»*. Каждое ребро строго классифицируется по четырём уровням: **конфликт (`≠`)**, **подтверждено фактом (`✓`)**, **объявлено в артефакте (`◇`)** и **гипотеза/карантин (`?`)**. Внешние недоверенные сигналы из [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md) отделены стеной (`Graph Firewall`) и не пробивают транзитивные связи.
3. **Хабы и архив не топят живую работу.** В реальном проекте у компонента `desk` или `ADR-0004` десятки и сотни закрытых задач. Граф демпфирует мега-хабы, подавляет сводные задачи-агрегаторы и схлопывает закрытую историю в компактный архивный бакет, а ранжирование поднимает недостающие измерения картины мира (**монотонная полнота вперёд**).

### Короткий пример из жизни

- **Архитектор** заходит на компонент `c4:desk`. Вместо свалки из 160 закрытых задач он видит: (1) живое расхождение `≠` из AST Reflexion или оспоренного утверждения, (2) 2–3 активные задачи, реально трогающие `internal/desk/`, (3) регулирующие `ADR-0006`, `ADR-0012`, `ADR-0013` по полю `affects_c4`, (4) спецификации `work-review` и `mail`, (5) соседние компоненты `model` и `gitcheck`. Все 150+ завершённых задач собраны в одну строку *«Архив: ещё 158 закрытых задач»*.
- **Разработчик** открывает дифф `CTX-280`. Даже если в тексте задачи никто не упомянул `ADR-0012`, граф через доверенный 2-hop мост `diff → paths[] → c4:mail-ui → affects_c4 → ADR-0012` показывает ему: *«Ограничено решением ADR-0012 (через компонент mail-ui)»* и проверяемые сценарии `openspec/specs/mail`.

## Контекст

Аудит живой базы данных CTX Next (`180` задач, из которых `178` завершённых/заменённых, `356` писем, `16` ADR, `6` спецификаций OpenSpec, `62` изменения, `11` C4-компонентов, `25` C4-связей, `20` трасс) и кода `web/` выявил системный разрыв между реальными данными бэкенда и тем, что видит пользователь:

1. **Бэкенд уже хранит ~85% структурного графа, но клиент его выбрасывает:**
   - `mapKnowledgeToDocs` (`web/src/api/use-desk-data.ts`) берёт только `architecture.containers` и `relations`, отбрасывая все **11 C4-компонентов** (`code[]`, `capabilities[]`), **20 трасс** (`traces`), **живой AST-отчёт `reflexion`** (`convergences`, `divergences`, `absences` с `file:line`), поля **`affects_c4` / `capabilities`** в ADR, тесты сценариев `scenario.tests[]` и **`checklists`** (62 изменения).
   - В `use-desk-data.ts` обнаружены два бага ключей: `risks` читается по `t.id` вместо серверного ключа `"task:<uuid>"` / `"review:<id>"` (`internal/desk/reviewpolicy/risk.go`), а `unblocks` читается по `task.id` / `"letter:<id>"` вместо `"msg-<id>"` / `"review-<id>"` (`internal/desk/orchestration/mail/unblocks.go`), из-за чего живые риски деградируют в `low`, а связи разблокировки пусты.
   - Поля БД `task.parent`, `task.superseded_by`, `part.inputs[]` (`plan_input`), `history[].proof`, `history[].evidence[].c4_test`, `letter.impacts[]`, `letter.provenance` не проецируются в связи.
   - Готовый контур `GET /api/claims` и `POST /api/ingest` ([ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md)) пока не экспортирован в клиентский Orval.
2. **Три несовместимых парсера связей (Sync Drift):** рельса «Связи» (`sliding-desk.tsx`), карта «Граф» (`graph-overlay.tsx`) и карточка документа (`sheet-views.tsx`) вычисляют соседей тремя разными ad-hoc способами и показывают противоречащие друг другу списки.
3. **Взрыв хабов и агрегаторов (Hairball):** на живых данных `c4` упоминается в `168/180` задачах, `desk` — в `164/180`, `ADR-0004` — в `88` задачах (`87` закрытых), а служебные задачи *«Обновить знания проекта после слияния»* (`CTX-212`, `CTX-259`) накапливают до `132` исходящих ссылок и забивают рельсу шумом.
4. **Ложная полнота (False Completeness):**
   - `nav-graph.ts` парсит только узкие regex `CTX-N`, `ADR-NNNN` и `openspec/specs/*` — в итоге `22/180` задач выглядят «изолированными», хотя у них есть `parts[].paths` и `openspecChange`.
   - При нехватке связей `sliding-desk.tsx` и `graph-overlay.tsx` молча докидывают **несвязанные документы и задачи** под заголовком *«Связано с…»*.
   - При ненайденном документе резолвер молча возвращает `docs[0]`, подменяя битую ссылку чужой спецификацией.

Решение опирается на [ADR-0005](ADR-0005-versioned-contracts.md), [ADR-0009](ADR-0009-spec-traceability-ambiguity-and-decay.md), [ADR-0010](ADR-0010-context-folding-and-bitemporal-memory.md), [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md) и [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md), а интерфейс представления описан в парном [ADR-0015](ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md).

## Решение

Вводится единый детерминированный модуль **двунаправленного графа реальности (`RealityGraph`)** как единственный источник истины о связях во всех экранах Desk.

### 1. Онтология узлов и пяти слоёв контекста

Адресное пространство `GraphNodeId` охватывает 8 типов узлов, сгруппированных в **5 ортогональных слоёв картины мира (`ContextLayer`)**:

| Слой (`ContextLayer`) | Узлы (`NodeKind`) | Адрес (`GraphNodeId`) | Назначение |
|---|---|---|---|
| `boundary` *(границы)* | `c4_component` | `c4:<component_id>` | 11 C4-компонентов (`desk`, `mail-ui`, `agent`, `model`…) с `code[]`, `capabilities[]` и `traces` |
| `intent` *(правила)* | `adr`, `openspec` | `adr:ADR-NNNN`, `spec:<capability>` | Архитектурные решения и базовые спецификации OpenSpec (требования `REQ-*` и сценарии `SCN-*` хранятся как якоря на рёбрах, не раздувая верхний граф) |
| `work` *(работа)* | `task`, `plan` | `task:CTX-N`, `plan:CTX-N` | Задачи/группы и версии планов с критериями `R1..Rn` и `paths[]` |
| `proof` *(доказательства)* | `diff` | `diff:CTX-N` *(или `diff:CTX-N:<reqId>`)* | Изменения, проверки `test-guard`, `scenario_evidence`, `git_proof`, серверный `RiskProfile` |
| `signal` *(внешнее)* | `signal`, `claim` | `signal:msg-<id>`, `claim:<uuid>` | Карантинные внешние письма (`message_provenance`) и неизменяемые утверждения (`GET /api/claims`) |

### 2. Четыре эпистемических уровня рёбер (`EpistemicTier`)

В соответствии с [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md) (без фиктивных процентов уверенности LLM) и [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md), каждое ребро хранит **направление, две подписи (`forwardLabel` / `reverseLabel`), источник происхождения (`provenance`) и строгий уровень достоверности**:

1. **`conflict` (`≠`, приоритет 1.60)** — явное расхождение: `Reflexion.divergences` (необъявленный статический импорт или нарушение транспортной границы C4), проваленные/отсутствующие `scenario_evidence`, `claim_evidence(relation='contradicts')`, устаревший вход `plan_input` или конфликт слияния.
2. **`verified` (`✓`, приоритет 1.20)** — подтверждено проверяемым фактом: `git_proof`, пройденные `scenario_evidence` с `code_sha`, `Reflexion.convergences`, актуальное `observation` с валидным `input_digest`, принятое решение оператора.
3. **`declared` (`◇`, приоритет 1.00)** — явно объявлено в валидируемом артефакте или БД: `architecture.yaml` (`relations`, включая `Uninstrumented Runtime Boundary`, `components[].capabilities`, `code[]`), frontmatter `ADR` (`affects_c4`, `capabilities`), frontmatter `proposal.md` (`task`, `adrs`, дельты `specs/<cap>`), `task.parent`, `task.superseded_by`, `part.inputs[]`, `unblocks`, `letter.impacts[]`, `promotes_to_draft`.
4. **`inferred` (`?`, приоритет 0.35–0.45)** — текстовое упоминание (`mentions`), карантинная подсказка (`suggested_task_id`), неподтверждённое или устаревшее (`stale_input`) утверждение `claim`, а также статическое предупреждение `In-Scope Absence` (см. §2.1). При наличии структурного ребра к тому же узлу `mentions` подавляется (дедупликация с сохранением массива оснований `reasons[]`).

#### 2.1. Различение уровней Software Reflexion Model (Murphy)

Для связей между C4-компонентами отчёт `Reflexion` разделяет три принципиально разных случая (не смешивая рантайм-границы с нарушениями кода):

- **`Divergence` (`≠`, `conflict`)** — в коде обнаружен необъявленный статический импорт или нарушение транспортной границы между C4-компонентами; трактуется как жёсткий архитектурный конфликт.
- **`In-Scope Absence` (`?`, предупреждение о статическом дрейфе)** — объявленная в `architecture.yaml` связь между компонентами внутри охвата статического анализатора импортов (Go/TS), не подтверждённая AST; отображается как предупреждение о статическом дрейфе (`static drift warning`), а не как жёсткий конфликт `≠`.
- **`Uninstrumented Runtime Boundary` (`◇`, `declared`)** — объявленная межпроцессная или рантайм-связь (HTTP/SSE/SQL) вне области видимости статического анализа импортов; остаётся в статусе `declared` (`◇`) без ложных срабатываний и может быть повышена до `verified` (`✓`) за счёт проверки `//go:embed` и пересечения маршрутов HTTP/SSE.

Связь `diff/plan/task → c4_component` (`touches_component`) вычисляется детерминированным longest-prefix сопоставлением `paths[] ∩ component.code[]` по тем же правилам, что и `internal/openspec/reflexion.go`, с весом `pathShare = |paths ∩ comp.code| / |paths|`.

### 3. Стена графа для внешних и AI-сигналов (`Graph Firewall`)

Каждое ребро наследует двумерные IFC-метки [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md): `integrity: "trusted" | "untrusted"` и `confidentiality: "public" | "private"`.

1. **Запрет транзитивного пробоя:** 2-hop мосты **никогда** не проходят через узлы с `integrity = "untrusted"` или рёбра уровня `inferred` (`mentions`, `suggested_for`). Внешний бот не может «приклеить» два C4-компонента или подменить ограничения задачи, упомянув их в одном письме.
2. **Субъектная проекция:** приватные письма, утверждения и опровержения фильтруются сервером на `/api/state` и `/api/claims` — в проекции агента не существует даже косвенного ребра `conflict ≠`, если его единственное основание приватное.
3. **Единственный лифт в архитектуру:** внешний `signal`/`claim` переходит в `verified`/`conflict` только через **Проверить / Оспорить** (`claim_evidence` с `input_digest`), а в `declared` — только через **Использовать** (`promotes_to_draft`) и штатную приёмку L2/L4.

### 4. Алгоритм «Монотонной полноты вперёд» и анти-хаб прунинг

Для текущей открытой цепочки листов `T = [s_0, ..., s_k]` с активным фокусом `u`, множеством уже открытых узлов `V_open` и уже покрытых слоёв `L_covered`:

1. **Управляемые доверенные 2-hop мосты (белый список):** помимо прямых 1-hop соседей, граф строит прозрачные 2-hop мосты (с явной подписью `viaLabel`, например *«через компонент desk»*) только по доверенным тройкам:
   - `task/diff → c4_component ← adr` *(разработчик видит ADR по затронутым путям без упоминания в тексте)*;
   - `task/diff → c4_component → openspec` *(код → спецификация)*;
   - `adr / openspec ↔ c4_component ← task(active|pending)` *(архитектор видит активные изменения по контуру)*;
   - `c4_component ← diff ← claim(contradicted)` *(конфликт пробивается на уровень компонента)*.
2. **Скоринг с демпфированием хабов и выигрышем слоя:**
   ```text
   Score(v | u, T) = EpistemicWeight(e)
                   * HopFactor
                   * EdgeSpecificity(u, e)
                   * UrgencyAndFreshness(v)
                   * (1 + LayerGain(v, L_covered))
   ```
   - **Демпфирование хабов:** для 2-hop мостов применяется `1 / log2(2 + activeDeg(m))`; для `touches_component` — доля перекрытия `pathShare`; служебные задачи-агрегаторы (`out-degree > 15` или maintenance-сверка знаний) получают жёсткий штраф `×0.15` и метку `сводная`.
   - **Затухание архива:** активные/pending задачи (`L3–L4`: `1.50`, `L1–L2`: `1.30`, в работе: `1.10`) всегда выше завершённых (`0.45 · decay(14д)`) и закрытых (`0.15 · decay(7д)`); при этом `accepted` ADR, OpenSpec и C4 **не затухают со временем**.
   - **Мотор полноты (`LayerGain`):** узел из ещё не покрытого в цепочке слоя `layer(v) ∉ L_covered` получает бонус `+0.35`, гарантируя, что движение вперёд расширяет картину, а не дублирует уже виденный срез.
3. **Запрещённые анти-паттерны (нормативные запреты):**
   - **Запрещено** подмешивать несвязанные документы или задачи под заголовком *«Связано с…»* — при отсутствии связей показывается честное пустое состояние.
   - **Запрещено** молча возвращать `docs[0]` при ненайденном документе — UI обязан показать честный статус *«Документ не найден / не проиндексирован»* с исходным путём.
   - **Запрещено** иметь более одного парсера связей во фронтенде.
   - **Запрещено** добавлять вероятностные LLM-связи (embeddings) в рельсу «Связи» без проверяемого основания.

### Поэтапное внедрение

- **Этап 1 — Фронтенд-ядро без изменений Go API** *(реализовано)*: починены ключи `risks`/`unblocks` в `use-desk-data.ts`; проецируются `components`, `traces`, `reflexion`, `affects_c4`, `capabilities`, `checklists`, `part.inputs`, `superseded_by`, `letter.provenance`; введён единый модуль `web/src/lib/reality-graph.ts` для `Связи`, `Граф (G)` и `DocSheet`; убраны фейковый фоллбек и подмена `docs[0]`.
- **Этап 2 — Экспорт OpenAPI/Orval, инвариант точек входа и геометрия нитей** *(реализовано)*: подключён `GET /api/claims`, экспортированы `ADRs` и `Capabilities` в `openspec.Checklist`; усилен инвариант точек входа `RealityGraph` (мосты `plan:` ↔ C4/задача, каскадные цели `sheetTarget` для не-задачных `claims` по `c4_components`/`adrs`/`capabilities`, канонические ID OpenSpec); вынесена чистая геометрия `web/src/features/desk/flow-geometry.ts` для `DeskFlowLines` (sky-arch при препятствии, горизонтальный канал для переупорядоченных соседних листов, смещение перекрывающихся дуг и стабилизация слоёв в Safari) (`web/test/desk-flow-geometry.test.ts`, `web/test/reality-graph.test.ts`).
- **Этап 3 — Эволюция метаданных** *(отложено / не внедрено)*: добавить опциональные валидируемые `supersedes[]` / `relates_to[]` в `openspec.ADR` (`internal/openspec/bundle.go`), зафиксировать каноническую схему ключей `claim.scope` (`task_ids`, `c4_components`, `capabilities`, `adrs`, `paths`) и вычисляемое поле свежести `last_activity_at` в `state.sql`.

## Альтернативы и последствия

- **Отдельная графовая БД или серверный сервис графа на первом этапе** — избыточны: текущий масштаб проекта (`<1000` узлов) полностью пересчитывается детерминированно за `<5 мс` в браузере из уже приходящих `/api/state`, `/api/knowledge` и `/api/claims` без новой точки отказа и рассинхронизации.
- **Автосвязи через LLM/эмбеддинги** — отвергнуты для базового графа: вероятностные рёбра без первоисточника создают опасную иллюзию полноты (False Completeness) и нарушают принципы [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md) и [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md).
- **Последствия:** требуется синхронное обновление визуального слоя и навигации ([ADR-0015](ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md)), обновление клиентской генерации Orval на Этапе 2 и расширение юнит-тестов `internal/openspec` при добавлении полей в `Checklist` и `ADR`.

## Проверка

1. **Единый источник связей:** юнит-тесты `reality-graph.test.ts` проверяют построение всех типов рёбер (`c4_depends_on`, `c4_divergence`, `governs_component`, `implements_capability`, `touches_component` по longest-prefix `paths[]`, `consumes_input`, `verifies_scenario`, `contradicts`) и идентичность списков соседей для `Связи` и `Граф (G)`.
2. **Анти-хаб и архив:** на фикстуре с 180 задачами (178 закрытых + агрегатор со 132 ссылками) для `c4:desk` и `ADR-0004` в топ-7 попадают активные задачи, ADR/OpenSpec и соседние C4, а закрытые свёрнуты в архивный счётчик.
3. **Graph Firewall:** тест подтверждает, что `untrusted`-сигнал с упоминанием `CTX-280` и `ADR-0001` не порождает 2-hop мостов и остаётся на уровне `inferred` (`? карантин`), а приватное опровержение отсутствует в агентской проекции.
4. **Честные границы:** тест подтверждает отсутствие фейковых fallback-карточек при 0 реальных связей и отсутствие молчаливой подмены `docs[0]` при неизвестном `docQuery`.
5. **Исправление ключей API:** тест `use-desk-data` подтверждает корректное чтение `risks["task:<uuid>"]` / `risks["review:<id>"]` и `unblocks["msg-<id>"]` / `unblocks["review-<id>"]`.
6. **Совместимость OpenSpec:** `./bin/ctx-agent spec validate` и `go test ./internal/openspec/... ./internal/desk/...` проходят на Этапах 1–3 без поломок существующих ADR и контрактов.

## Исследовательские основания

Подробный разбор см. в досье [Граф реальности, Reflexion и provenance](../research/reality-graph-reflexion-and-provenance.md) и [Эго-центрическая и слоистая визуализация графов](../research/ego-centric-and-stratified-graph-viz.md).

- Murphy, G. C., Notkin, D., & Sullivan, K. J. (FSE 1995, DOI: [10.1145/222165.222167](https://doi.org/10.1145/222165.222167); IEEE TSE 2001, DOI: [10.1109/32.917525](https://doi.org/10.1109/32.917525)) и Buckley, J., et al. (IST 2015, DOI: [10.1016/j.infsof.2015.01.011](https://doi.org/10.1016/j.infsof.2015.01.011)) — *Software Reflexion Models* (`convergences`, `divergences`, `absences`).
- Adamic, L. A., & Adar, E. (2003). *Friends and neighbors on the Web*. Social Networks, 25(3), 211–230. DOI: [10.1016/S0378-8733(03)00009-1](https://doi.org/10.1016/S0378-8733(03)00009-1) — логарифмическое демпфирование мега-хабов `1 / log2(2 + activeDeg(m))`.
- Furnas, G. W. (CHI 1986, DOI: [10.1145/22339.22342](https://doi.org/10.1145/22339.22342)) и Carbonell, J., & Goldstein, J. (SIGIR 1998, DOI: [10.1145/290941.291025](https://doi.org/10.1145/290941.291025)) — функции Degree-of-Interest и диверсификация слоёв по принципу MMR (`LayerGain`).
- Denning, D. E. (1976, DOI: [10.1145/360051.360056](https://doi.org/10.1145/360051.360056)) и Myers, A. C., & Liskov, B. (SOSP 1997, DOI: [10.1145/268998.266669](https://doi.org/10.1145/268998.266669)) — основа **Graph Firewall** против транзитивных 2-hop мостов через `untrusted`.
