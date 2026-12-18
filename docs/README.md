# Документация Vernier

Добро пожаловать в центральный портал документации **Vernier** — локального Spec-Driven Development (SDD) harness, рабочего стола Sliding Desk и Decision Cockpit.

Документация организована по методологии **Diátaxis** (обучение, практические задачи, объяснение концепций и инженерные справочники), дополнена исследовательской базой и индексирована одновременно **по ролям** и **по разделам**.

---

## Навигация по ролям

Выберите свою роль, чтобы сразу перейти к нужному маршруту чтения:

| Роль | С чего начать | Ключевые документы для ежедневной работы |
| :--- | :--- | :--- |
| **Разработчик** | [Быстрый старт](guide/getting-started.md) | [Работа в Sliding Desk](guide/sliding-desk.md) · [Справочник `vrn agent`](agent.md) · [Внешние сигналы](guide/external-signals.md) · [Сценарии работы](scenarios.md) |
| **Архитектор** | [Философия и 5 слоёв](concepts/overview.md) | [Архитектура C4](architecture/c4.md) · [Единый граф реальности](concepts/reality-graph.md) · [Пространственная навигация](concepts/spatial-navigation.md) · [Реестр ADR (0001–0016)](adr/README.md) · [Манифест C4](../openspec/architecture.yaml) · [OpenSpec](../openspec/README.md) |
| **Ревьюер** | [Работа в Sliding Desk](guide/sliding-desk.md) | [Внешние сигналы и `≠`](guide/external-signals.md) · [Доверие и утверждения](concepts/trust-and-claims.md) · [Decision Cockpit (ADR-0012)](adr/ADR-0012-risk-proportional-decision-cockpit.md) · [Проверки перед слиянием](dev/merge-checks.md) |
| **Интегратор агентов** | [Справочник CLI (`vrn agent`)](agent.md) | [HTTP API, SSE и MCP](dev/api-and-mcp.md) · [Безопасность и 5-событийные хуки](dev/security-and-hooks.md) · [Внешние сигналы (`POST /api/ingest`)](guide/external-signals.md) · [Импорт `.eml`](maildrop.md) · [Интеграция Jira](jira.md) · [Навык `SKILL.md`](../skills/vernier/SKILL.md) |
| **Контрибьютор** | [Руководство разработчика](dev/index.md) | [Карта кодовой базы](dev/codebase.md) · [Локальная разработка](dev/development.md) · [Веб-интерфейс Sliding Desk](dev/web-ui.md) · [Модель данных PG17](data-model.md) · [Участие в разработке](../CONTRIBUTING.md) · [Политика безопасности](../SECURITY.md) |

---

## Карта по квадрантам Diátaxis и исследованиям

### 1. Обучение и практические руководства (`guide/` — Tutorials & How-to)

Пошаговые инструкции и рецепты для конкретных рабочих задач:

| Документ | Тип Diátaxis | О чём |
| :--- | :---: | :--- |
| **[Быстрый старт](guide/getting-started.md)** | Tutorial | Сборка (`make build`), `vrn setup`, `vrn init`, `vrn doctor`, запуск `vrn-desk` и первый полный цикл L1 → L2 → L4. |
| **[Работа в Sliding Desk](guide/sliding-desk.md)** | How-to | «Поток», сохранение тропы задач, корешки и drag-and-reorder, колонка «Связи» (`Работа \| Архитектура`), C4, Граф (`G`), русские хоткеи (`Ц`/`П`/`Щ`), ссылки `?open=...` и статус rollout ADR-0014/0015. |
| **[Внешние сигналы и карантин](guide/external-signals.md)** | How-to | Импорт `.eml` и `POST /api/ingest`, карантин, маркер расхождений `≠` и 3 действия без ручной вики (**Проверить / Использовать / Оспорить**). |
| [Импорт локальных писем `.eml`](maildrop.md) | How-to | Запуск `-maildir`, правила RFC 5322, MIME и границы импорта. |
| [Локальные проекты](local-projects.md) · [Docker](docker.md) · [Jira](jira.md) | How-to | Подключение локальных репозиториев, запуск в контейнере и публикация согласованных комментариев в Jira. |

### 2. Концепции и объяснения (`concepts/` — Explanation)

Аналитический разбор *почему* система устроена именно так, архитектурные компромиссы и ментальные модели:

| Документ | Охват ADR | О чём |
| :--- | :---: | :--- |
| **[Обзор и философия Vernier](concepts/overview.md)** | ADR-0001..0016 | Зачем нужен SDD harness, шкала участия **L0–L4**, Intervention Budget и 5 слоёв картины мира (`ContextLayer`). |
| **[Доверие, происхождение и утверждения](concepts/trust-and-claims.md)** | ADR-0011, ADR-0013 | Граница доверия 2D-IFC, W3C PROV-DM (`message_provenance → claim → claim_evidence`), би-темпоральность `input_digest` и инкрементальная формализация Shipman & Marshall. |
| **[Единый граф реальности](concepts/reality-graph.md)** | ADR-0014 | 8 типов узлов / 5 слоёв, 4 эпистемических уровня (`≠` / `✓` / `◇` / `?`), Software Reflexion Models, Graph Firewall и анти-хаб прунинг Adamic–Adar. |
| **[Пространственная навигация и двухлинзовый граф](concepts/spatial-navigation.md)** | ADR-0015 | Вход с любой вершины графа (Архитектор / Разработчик / Ревьюер), невытесняемый Якорь (`Anchor Pin`), `C4NodeSheet` и двухлинзовый Граф (`G` + `Tab`). |
| [Сверка знаний после слияния](knowledge-reconciliation.md) · [Сравнение с классическим CTX](comparison.md) | — | Поддержание актуальности OpenSpec/ADR/C4 и отличия Vernier от прежней версии. |

### 3. Инженерная документация и справочники (`dev/` — Reference)

Точные спецификации кодовой базы, протоколов, API, хуков и проверок:

| Документ | Назначение |
| :--- | :--- |
| **[Инженерный индекс (`dev/index.md`)](dev/index.md)** | Общая точка входа для разработчиков и диаграмма полного цикла задачи. |
| **[Карта кодовой базы](dev/codebase.md)** | Пакеты `cmd/`, `internal/`, `scripts/pagesgen/`, `skills/vernier/`, `web/` и `docs-site/`. |
| **[Локальная разработка](dev/development.md)** | PostgreSQL 17, цели `Makefile`, тесты Go `-race`, сборка Web UI и VitePress. |
| **[HTTP API, SSE и MCP](dev/api-and-mcp.md)** | Все маршруты Huma v2 + Chi (`/api/*`, `/api/ingest`, `/api/claims`), fail-closed субъекты, `command_id`, SSE и 6 инструментов `/mcp`. |
| **[Безопасность и хуки](dev/security-and-hooks.md)** | 5-событийный протокол `vrn hook`, токенизатор shell, периметр harness, AST `test-guard` и read-only Evaluator. |
| **[Веб-интерфейс Sliding Panes Desk](dev/web-ui.md)** | React 19, Vite 6, Tailwind v4 OKLCH, `//go:embed ui`, структура `web/src/` и верификация в headless Chrome. |
| **[Проверки перед слиянием](dev/merge-checks.md)** | Контракты L0–L4 и чек-лист перед локальным слиянием. |
| **[Справочник CLI (`docs/agent.md`)](agent.md)** | Команды `vrn agent`, курсоры `inbox`/`watch`, адресные подписки и примеры JSON. |
| **[Модель данных](data-model.md)** · **[Библиотеки](libraries.md)** · **[Go-соглашения](go.md)** | Схема PostgreSQL 17 (`goose/v3`), стек зависимостей и инженерные правила Go. |

### 4. Архитектура C4, контракты OpenSpec и реестр ADR (`architecture/`, `adr/`, `../openspec/`)

Нормативные архитектурные артефакты, проверяемые автоматически командой `vrn agent spec validate` и `vrn agent arch check`:

- **[Архитектура C4 (`architecture/c4.md`)](architecture/c4.md)** — обзор C1–C4, диаграммы контейнеров, компонентов и сценарий слияния. Дополнительно: [разбор метода C4](c4.md), [интерактивная карта](c4.html), [атлас схем](diagrams/README.md), [презентация 16:9 (PDF)](../output/pdf/vernier-presentation.pdf) и [исходные спецификации](specs/README.md).
- **[Реестр ADR (`adr/README.md`)](adr/README.md)** — все 16 архитектурных решений: 8 принятых (`ADR-0001..ADR-0007`, `ADR-0015`) и 8 предложенных (`ADR-0008..ADR-0014`, `ADR-0016`).
- **[Каталог OpenSpec (`../openspec/README.md`)](../openspec/README.md)** — 6 базовых спецификаций возможностей и [манифест `openspec/architecture.yaml`](../openspec/architecture.yaml) (4 контейнера, 11 компонентов, 25 связей, 20 трасс код → тест).

### 5. Исследовательская библиотека (`research/`)

Рецензируемая научная база, стандарты W3C и инженерные обзоры, на которые опираются `ADR-0008..ADR-0016`:

- **[Индекс исследовательской библиотеки (`research/README.md`)](research/README.md)** — карта досье и шкала доказательности источников.
- **[Граф реальности, Reflexion и provenance](research/reality-graph-reflexion-and-provenance.md)** — Murphy/Notkin/Sullivan, W3C PROV-DM, би-темпоральность, 2D-IFC, Adamic–Adar (ADR-0013, ADR-0014).
- **[Эго-центрическая и слоистая визуализация графов](research/ego-centric-and-stratified-graph-viz.md)** — van Ham & Perer, Furnas DOI, Sugiyama, MMR, Cowan (ADR-0014, ADR-0015).
- **[Пространственный гипертекст, маршруты и sensemaking](research/spatial-hypertext-trails-and-sensemaking.md)** — Shipman & Marshall, Bush trails, Pirolli & Card, spatial hypertext (ADR-0015).
- **[Верификация «человек + ИИ» и дрейф критериев](research/human-ai-verification-and-criteria-drift.md)** — калибровка доверия, rubber-stamping, Intervention Budget, criteria drift (ADR-0012, ADR-0013).
- **[Фундамент харнесса: оценка, память и IFC](research/harness-eval-memory-and-ifc-foundations.md)** — изолированный Evaluator, PBT, context folding и 2D-IFC (ADR-0008..ADR-0011).
- Первичные эмпирические замеры прежнего CTX в корне репозитория: [openspec-adr-c4.md](../research/openspec-adr-c4.md), [findings.md](../research/findings.md), [workflow.md](../research/workflow.md), [threads.md](../research/threads.md).
