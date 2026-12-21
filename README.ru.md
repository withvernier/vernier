# Vernier

[English](README.md) | **Русский** | [Портал документации](https://withvernier.github.io/vernier/ru/) | [Релизы](https://github.com/withvernier/vernier/releases)

**Vernier `v0.6.1`** -- локальное рабочее пространство и пульт решений для разработки с ИИ-агентами на локальном PostgreSQL 17 (`127.0.0.1`). Генерация кода стала дешёвой; главный дефицит сегодня -- внимание, когнитивная ясность и обоснованное доверие оператора при координации параллельных AI-агентов. Vernier опирается на пять архитектурных опор:

- **A0-as-Oracle, LLM-as-Advisor ([ADR-0033](docs/adr/ADR-0033-a0-oracle-and-escape-hatch.md), [ADR-0036](docs/adr/ADR-0036-diff-scoped-mutation-gate.md), [ADR-0044](docs/adr/ADR-0044-openspec-invariants-and-holdout-checks.md)):** независимый read-only `Evaluator` по точному `tree_sha` и `EvidenceSHA256`, античит `test-guard` + `prod_diff`, fail-closed diff-scoped мутационный гейт (`-mutate`) с подсветкой выживших мутантов в `DiffSheet`, blameless-клапан `spec_test_conflict`, 16 проверяемых системных инвариантов `INV-001..INV-016` и замороженные `holdout`/`canary`/`ProtectedPaths`.
- **Двухконтурность ([ADR-0034](docs/adr/ADR-0034-human-oversight-and-diff-flow.md), [ADR-0037](docs/adr/ADR-0037-dual-contour-arch-antifragmentation.md), [ADR-0045](docs/adr/ADR-0045-working-set-dual-projection-graph.md)):** стабильный код под строгими бюджетами (`4` контейнера, `24` компонента C4, `45` ADR, `8` спецификаций OpenSpec / `173` требования / `330` сценариев / `16` `INV-*`, `119` трасс; бюджет `<=600L/file`, `<=120L/func`, `max_nesting<=7`, `max_cognitive_complexity<=60` при факте `58`) + живые проекции: `DiffSheet` (Architectural Flow Order, Intent Drift, фильтры `[` / `]`, мутанты), `GraphOverlay` (Working-Set + Node Inspector 340 px + Code Pin) и `KnowledgeOverlay` / `C4NodeSheet` (живые `INV-*`).
- **Детерминированные параллельные волны ([ADR-0035](docs/adr/ADR-0035-wave-conventions-and-dag-scheduling.md), [ADR-0039](docs/adr/ADR-0039-cache-aware-context-prefix.md), [ADR-0040](docs/adr/ADR-0040-blob-oid-ast-cache.md), [ADR-0042](docs/adr/ADR-0042-acp-wave2-client-gatekeeper.md)):** изолированные worktrees + серверный `check-write`, визуальный `Wave Plan Preview` (`POST /api/waves/plan`, DAG-слои + неизменяемый `Shared Convention Block` в стабильном KV-префиксе промпта), content-addressed `BlobOutlineCache` и живой **ACP Runner + write-time Gatekeeper + LoopDetector + read-only MCP**.
- **Безопасное слияние и самолечение ([ADR-0038](docs/adr/ADR-0038-speculative-batch-bisection-and-blrd.md), [ADR-0041](docs/adr/ADR-0041-structural-threeway-merge-mergiraf.md)):** бесконтактный `git merge-tree`, опциональный структурный 3-way merge (`mergiraf`, `VRN_STRUCTURAL_MERGE=1`) с fail-safe откатом, BLRD-превью безопасных подпачек (`BatchMergeDialog`, `POST /api/git/merge-batch/plan`) и доказательная бисекция `BisectBatch` (`O(log N)` с инвариантом `probe(Passed) == true`).
- **Калиброванная автономия и Quiet Precision ([ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md), [ADR-0029](docs/adr/ADR-0029-control-level-and-a0-a4-gates.md), [ADR-0043](docs/adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)):** `Hedwig` + `Anti-Rubber-Stamp Guard` (строгий запрет автоделегирования `A3`), `TodayShiftOverlay` (`S` -- Review Fatigue + аналитика топа трений смены с созданием задачи в 1 клик), 12 адаптивных OKLCH-тем (WCAG AA+), 9 локалей (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) и нативный macOS Spotlight (`.hudWindow`).

[Карта документации](docs/README.md) | [Справочник CLI](docs/agent.md) | [История изменений](CHANGELOG.md) | [Подготовка выпуска и GitHub Pages](docs/guide/release.md) | [Презентация](output/pdf/vernier-presentation.pdf)

## Быстрый старт

### 1. Установите приложение macOS или проверенные CLI-бинарники

**Нативное приложение macOS:** скачайте `Vernier-<version>-<arch>.dmg` из последнего [выпуска на GitHub](https://github.com/withvernier/vernier/releases), откройте образ и перетащите `Vernier.app` в папку **Applications**. Приложение сразу включает интерфейс, CLI и переносимый PostgreSQL 17 без ручной настройки.

**Установщик CLI (macOS / Linux):** скачайте установщик из последнего [выпуска на GitHub](https://github.com/withvernier/vernier/releases), просмотрите его и запустите. Скрипт сверит SHA-256 по `checksums.txt` и установит `vrn` и `vrn-desk` в `~/.local/bin`:

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
```

### 2. Запустите учебную песочницу

Попробуйте Sliding Desk в чистой песочнице без ручной настройки PostgreSQL (Vernier использует локальный PostgreSQL 17 или сам скачает проверенный по SHA-256 переносимый рантайм):

```sh
vrn demo --open
```

### 3. Соберите из исходников или подключите рабочий репозиторий

Для сборки из исходников нужны Go 1.26.10+, Bun 1.2+, Git 2.38+ и Make:

```sh
git clone https://github.com/withvernier/vernier.git
cd vernier

# Сборка CLI и локального сервера (bin/vrn, bin/vrn-agent, bin/vrn-desk)
make build
./bin/vrn setup --install-bin

# Дополнительно (macOS): сборка автономного Vernier.app (UI + бинарники + PG17) в /Applications
make macos-install
```

Подключение существующего репозитория:

```sh
vrn setup
vrn init --git-hooks
vrn doctor
```

Пошаговый разбор -- в руководствах [Быстрый старт](docs/guide/getting-started.md) и [Нативное приложение macOS](docs/guide/macos-app.md).

## Как устроен Vernier

1. **Планируйте и раскладывайте детерминированные волны.** Опишите задачу, разбейте её на проверяемые части (`R1..Rk`), укажите разрешённые пути (`-path`) и обязательные проверки (`-check`). [Координатор](docs/guide/coordinator.md) заранее показывает бесконфликтные DAG-слои и собирает неизменяемый `Shared Convention Block` (`POST /api/waves/plan`, [ADR-0035](docs/adr/ADR-0035-wave-conventions-and-dag-scheduling.md)), размещая его в стабильном KV-префиксе контекста ([ADR-0039](docs/adr/ADR-0039-cache-aware-context-prefix.md)), а `BlobOutlineCache` ([ADR-0040](docs/adr/ADR-0040-blob-oid-ast-cache.md)) ускоряет разбор AST. Уровень контроля `A0 | A1 | A2 | A3 | A4` ([ADR-0029](docs/adr/ADR-0029-control-level-and-a0-a4-gates.md)) калибруется `Hedwig` и fail-closed `Anti-Rubber-Stamp Guard` ([ADR-0043](docs/adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)): автоделегирование `A3` запрещено, а детерминированные проверки `A0` обязательны на любом уровне.
2. **Изолируйте выполнение и удерживайте архитектуру.** Каждый агент работает в собственном Git worktree под серверным контролем записи (`check-write`), [хуками безопасности](SECURITY.md) или через живой ACP Runner с write-time `Gatekeeper`, `LoopDetector` и read-only MCP ([ADR-0032](docs/adr/ADR-0032-acp-transport-and-coordinator-client.md), [ADR-0042](docs/adr/ADR-0042-acp-wave2-client-gatekeeper.md)). Глубина контекста (`--tier l0|l1|l2`) строго отделена от гейтов согласования (`A0-A4`). Встроенный поиск работает поверх PostgreSQL 17 ([ADR-0026](docs/adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)), а [карта архитектуры C4](docs/architecture/c4.md), двухконтурные проверки эрозии и рефлексии ([ADR-0037](docs/adr/ADR-0037-dual-contour-arch-antifragmentation.md)) и Working-Set проекция `RealityGraph` ([ADR-0045](docs/adr/ADR-0045-working-set-dual-projection-graph.md)) удерживают код в заявленных границах.
3. **Проверяйте независимо и сливайте безопасно.** По принципу A0-as-Oracle ([ADR-0033](docs/adr/ADR-0033-a0-oracle-and-escape-hatch.md)) `vrn agent evaluate` запускает обязательные проверки, замороженные `holdout`/`canary`/`ProtectedPaths` ([ADR-0044](docs/adr/ADR-0044-openspec-invariants-and-holdout-checks.md)), античит `test-guard`/`prod_diff` и опциональный diff-scoped AST-мутационный гейт (`-mutate`, [ADR-0036](docs/adr/ADR-0036-diff-scoped-mutation-gate.md)) на чистой копии по `tree_sha` с фиксацией `EvidenceSHA256`, а `spec_test_conflict` даёт blameless-выход при противоречии спеки и теста. В [Sliding Desk](docs/guide/sliding-desk.md) ([ADR-0025](docs/adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md), [ADR-0034](docs/adr/ADR-0034-human-oversight-and-diff-flow.md)) вы просматриваете диффы в Architectural Flow Order, баннеры Intent Drift, выживших мутантов и аналитику смены `TodayShift` без скачков прокрутки, принимаете части независимо (`A2`) и сливаете через бесконтактный `git merge-tree`, опциональный структурный merge `mergiraf` ([ADR-0041](docs/adr/ADR-0041-structural-threeway-merge-mergiraf.md)), BLRD-превью безопасных подпачек и бисекцию `BisectBatch` за `O(log N)` ([ADR-0038](docs/adr/ADR-0038-speculative-batch-bisection-and-blrd.md)).

Для работы доступны браузер, CLI и [приложение macOS](docs/guide/macos-app.md). Контракты Vernier `v0.6.1` хранятся в [OpenSpec](openspec/README.md) (8 спецификаций, 173 требования, 330 сценариев, 16 проверяемых инвариантов `INV-001..INV-016`), [манифесте C4](openspec/architecture.yaml) (4 контейнера, 24 компонента, 119 трасс код -> тест) и [реестре ADR](docs/adr/README.md) (45 принятых архитектурных решений вплоть до `ADR-0045`, включая [ADR-0033](docs/adr/ADR-0033-a0-oracle-and-escape-hatch.md) для A0-as-Oracle и `spec_test_conflict`, [ADR-0034](docs/adr/ADR-0034-human-oversight-and-diff-flow.md) для Review Fatigue и Diff Flow, [ADR-0035](docs/adr/ADR-0035-wave-conventions-and-dag-scheduling.md) для DAG-волн, [ADR-0036](docs/adr/ADR-0036-diff-scoped-mutation-gate.md) для мутационного гейта, [ADR-0037](docs/adr/ADR-0037-dual-contour-arch-antifragmentation.md) для двухконтурных рисков, [ADR-0038](docs/adr/ADR-0038-speculative-batch-bisection-and-blrd.md) для `BisectBatch` и BLRD, [ADR-0039](docs/adr/ADR-0039-cache-aware-context-prefix.md) и [ADR-0040](docs/adr/ADR-0040-blob-oid-ast-cache.md) для кэширования префикса и Blob-OID AST, [ADR-0041](docs/adr/ADR-0041-structural-threeway-merge-mergiraf.md) для структурного слияния `mergiraf`, [ADR-0042](docs/adr/ADR-0042-acp-wave2-client-gatekeeper.md) для ACP Gatekeeper, [ADR-0043](docs/adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md) для Hedwig и Anti-Rubber-Stamp Guard, [ADR-0044](docs/adr/ADR-0044-openspec-invariants-and-holdout-checks.md) для инвариантов `INV-*` и holdout-проверок и [ADR-0045](docs/adr/ADR-0045-working-set-dual-projection-graph.md) для Working-Set проекции графа).

## Навигация по документации (Diataxis)

| Раздел | Назначение | Ссылки |
| :--- | :--- | :--- |
| **Навигатор** | Единая точка входа по ролям и задачам | [Карта документации (`docs/README.md`)](docs/README.md), [GitHub Pages](https://withvernier.github.io/vernier/ru/) |
| **Руководства (`docs/guide/`)** | Пошаговый старт, Sliding Desk, Координатор, приложение macOS, внешние сигналы, Jira, импорт `.eml` | [Руководства (`docs/guide/`)](docs/guide/), [Команды `vrn` / `vrn agent`](docs/agent.md), [Навык `vernier`](skills/vernier/SKILL.md) |
| **Концепции (`docs/concepts/`)** | Гейты A0-A4 и уровень контроля, независимая приёмка, защита от непроверенных данных, `RealityGraph` и Sliding Desk | [Концепции (`docs/concepts/`)](docs/concepts/), [C4 от контекста до кода](docs/architecture/c4.md), [Модель данных](docs/data-model.md) |
| **Исследования (`docs/research/`)** | Научная база, разбор SDD, сравнение и эволюция архитектуры | [Исследования (`docs/research/`)](docs/research/), [Сравнение](docs/comparison.md), [Сверка знаний](docs/knowledge-reconciliation.md) |
| **Презентации и PDF (`output/pdf/`)** | Печатные руководства `v0.6.1` и 16:9 презентация | [Презентация (16:9, 12 слайдов)](output/pdf/vernier-presentation.pdf), [Контекст и граф (6 стр.)](output/pdf/vernier-work-context.pdf), [Атлас (18 стр.)](output/pdf/vernier-atlas.pdf), [Модель данных (14 стр.)](output/pdf/vernier-data-model.pdf) |
| **Справочник и разработка (`docs/dev/`)** | Устройство кодовой базы, `Makefile`, API и потоки событий, MCP, Web UI, хуки и проверки слияния | [Инженерный портал (`docs/dev/`)](docs/dev/index.md), [Участие (`CONTRIBUTING`)](CONTRIBUTING.md), [Безопасность (`SECURITY`)](SECURITY.md) |

## Проверки и вклад

```sh
make build           # сборка bin/vrn, bin/vrn-agent и bin/vrn-desk (со встроенным Web UI)
make sqlc            # генерация типобезопасных запросов к БД из SQL-файлов
make dogfood         # сборка, установка vrn/навыков, vrn init --git-hooks, vrn doctor и обновление Vernier.app (macOS)
make macos-install   # сборка автономного Vernier.app (UI + vrn* + PG17) и установка в /Applications
make macos-sync      # быстрое обновление /Applications/Vernier.app на месте (~5 с, без перекопирования PG17)
make macos-dmg       # сборка установочного dist/Vernier-<version>-<arch>.dmg (с встроенным PostgreSQL 17)
make test            # проверки Go (vet и race-тесты), тесты генератора портала и проверки Web UI
make spec-validate   # проверка спецификаций OpenSpec, манифеста архитектуры и ADR
make arch-check      # проверка границ компонентов C4 и соответствия архитектуры коду
make pages           # сборка портала документации с проверкой всех ссылок
```

Подробнее о правилах работы с ветками, генерации API-клиента и визуальных проверках -- в [`CONTRIBUTING.md`](CONTRIBUTING.md) и [`docs/dev/development.md`](docs/dev/development.md).

## Лицензия

[MIT](LICENSE). Copyright (c) 2026 Vernier Authors.
