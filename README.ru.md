# Vernier

[English](README.md) | **Русский** | [Портал документации](https://withvernier.github.io/vernier/ru/) | [Релизы](https://github.com/withvernier/vernier/releases)

**Vernier** -- локальный Spec-Driven Development (SDD) harness и **Sliding Desk Decision Cockpit** для инженерной работы с агентами. Система связывает задачу, согласованный план, изолированный Git worktree дифф, архитектурный граф и криптографические доказательства проверок в одном рабочем пространстве на PostgreSQL 17.

- **Локальность и встроенный гибридный RAG:** работает на `127.0.0.1` с локальным PostgreSQL 17 через Unix-сокет и встроенным гибридным RAG + локальным Okapi BM25 fallback ([ADR-0026](docs/adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)); внешние облачные сервисы и отдельный поисковый демон не требуются.
- **Sliding Desk на 9 языках:** просмотр предложений, пошаговых диффов, доказательств и связанных решений в браузере, CLI или нативном приложении macOS `Vernier.app`. Поддерживаются 9 локалей интерфейса (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) с автоматическим паритет-гейтом ([ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md)), сохранение позиции прокрутки листов при живых обновлениях и расширенные ширины карточек по умолчанию ([ADR-0025](docs/adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).
- **Уровень контроля A0-A4 и Chief Coordinator:** единый `control_level` (`a0 | a1 | a2 | a4`) с видимыми карточками `gate_decision`, неизменяемым операторским гейтом `A3` и отменой/вето/откатом в 1 клик ([ADR-0029](docs/adr/ADR-0029-control-level-and-a0-a4-gates.md)). Chief Coordinator стримит живые ходы по операторскому SSE (`/api/coordinator/chief/stream` с переподключением по `after_seq`) и поддерживает реальную отмену хода (`POST /api/coordinator/chief/turns/{id}/cancel`).
- **ADR-медиированный `RealityGraph` и ratchet рефлексии:** связывает задачи, требования OpenSpec, 19 C4-компонентов, код и проверенные внешние утверждения с `Graph Firewall`, проверкой ADR-медиации и строгими гейтами `vrn agent arch check -reflexion -strict` и `-erosion`.
- **Изолированные worktree и бесконтактное слияние:** каждый запуск работает в отдельном Git worktree под 5-событийными хуками, серверным `check-write`, read-only оценкой по `tree_sha` (`vrn agent evaluate`) и AST-защитой тестов (`vrn agent test-guard`). Слияние в 1 клик (fast-forward или 3-way `git merge-tree`) валидируется по задачной ревизии `updated_rev` и живым Git-пинам (`merge_rev_check.go`) с явным состоянием слияния в подвале задачи.

## Быстрый старт

- [Установить Vernier](docs/guide/getting-started.md#установка) -- проверка контрольных сумм релизных артефактов (`vrn-<os>-<arch>`, `vrn-desk-<os>-<arch>`) или сборка из исходников (`make build`, `make macos-install`).
- [Запустить учебный стенд (`vrn demo --open`)](docs/guide/getting-started.md#учебная-база) -- утвердить критерий, увидеть дифф и доказательство и найти решение после перезапуска без ручной настройки PostgreSQL.
- [Подключить рабочий репозиторий](docs/guide/getting-started.md#рабочий-проект) -- `vrn setup`, `vrn init --git-hooks`, `vrn doctor`.

[Карта документации](docs/README.md) | [Справочник CLI](docs/agent.md) | [История изменений](CHANGELOG.md) | [Подготовка выпуска и GitHub Pages](docs/guide/release.md) | [Презентация](output/pdf/vernier-presentation.pdf)

## Как устроена работа

1. **Спланируйте изменения.** Опишите задачу, разбейте её на части (`R1..Rk`), согласуйте критерии, разрешённые пути (`-path`) и обязательные проверки (`-check`). [Координатор](docs/guide/coordinator.md) планирует непересекающиеся задачи параллельно, стримит ходы по SSE и выпускает видимые карточки `gate_decision` в пределах заданного уровня контроля (`A0-A4`, при этом `A3` всегда остаётся за оператором).
2. **Изолируйте работу.** У каждого запуска свой Git worktree. [Хуки и правила доступа](SECURITY.md) ограничивают запись и отслеживают 2D IFC taint. Уровни загрузки контекста (`--tier l0|l1|l2`) строго отделены от гейтов согласования (`A0-A4`). [Граф связей](docs/architecture/c4.md), ADR-медиация и `RealityGraph` удерживают код в объявленных границах.
3. **Проверьте результат и слейте ветку.** `vrn agent evaluate` запускает проверки в detached read-only worktree по точному `tree_sha` и фиксирует `evidence_sha256`. В [Sliding Desk](docs/guide/sliding-desk.md) оператор проверяет дифф, доказательства и связанные решения без сброса прокрутки, принимает части независимо (`A2`) и выполняет бесконтактное слияние в целевую ветку (`A4`) с проверкой `updated_rev` задачи и живых Git-пинов.

Для работы доступны браузер, CLI и [приложение macOS](docs/guide/macos-app.md). Контракты проекта собраны в [OpenSpec](openspec/README.md), [манифесте C4](openspec/architecture.yaml) и [реестре ADR](docs/adr/README.md) (29 ADR, включая [ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md) и [ADR-0029](docs/adr/ADR-0029-control-level-and-a0-a4-gates.md)).

## Навигация по документации (Diataxis)

| Раздел | Назначение | Ссылки |
| :--- | :--- | :--- |
| **Навигатор** | Единая точка входа по ролям и задачам | [Карта документации (`docs/README.md`)](docs/README.md), [GitHub Pages](https://withvernier.github.io/vernier/ru/) |
| **Руководства (`docs/guide/`)** | Пошаговый старт, работа оператора и агента, Координатор, локальные проекты, Jira, импорт `.eml` | [Руководства (`docs/guide/`)](docs/guide/), [Команды `vrn` / `vrn agent`](docs/agent.md), [Навык `vernier`](skills/vernier/SKILL.md) |
| **Концепции (`docs/concepts/`)** | Гейты A0-A4 и Control Level, независимая приёмка, 2D IFC, `RealityGraph` и Sliding Desk | [Концепции (`docs/concepts/`)](docs/concepts/), [C4 от контекста до кода](docs/architecture/c4.md), [Модель данных](docs/data-model.md) |
| **Исследования (`docs/research/`)** | Научная база, разбор SDD, сравнение и эволюция архитектуры | [Исследования (`docs/research/`)](docs/research/), [Сравнение](docs/comparison.md), [Сверка знаний](docs/knowledge-reconciliation.md) |
| **Презентации и PDF (`output/pdf/`)** | Печатные руководства и 16:9 презентация в стиле Quiet Luxury | [Презентация (16:9)](output/pdf/vernier-presentation.pdf), [Контекст и граф (6 слайдов)](output/pdf/vernier-work-context.pdf), [Атлас (31 стр.)](output/pdf/vernier-atlas.pdf), [Модель данных (17 стр.)](output/pdf/vernier-data-model.pdf) |
| **Справочник и разработка (`docs/dev/`)** | Кодовая база, `Makefile`, OpenAPI/Orval, API/SSE/MCP, Web UI, хуки и проверки слияния | [Инженерный портал (`docs/dev/`)](docs/dev/index.md), [Участие (`CONTRIBUTING`)](CONTRIBUTING.md), [Безопасность (`SECURITY`)](SECURITY.md) |

## Проверки и вклад

```sh
make build           # сборка bin/vrn, bin/vrn-agent и bin/vrn-desk (со встроенным Web UI)
make sqlc            # генерация типобезопасного слоя internal/desk/dbgen/ из internal/desk/sql/queries/*.sql
make dogfood         # сборка, установка vrn/навыков, vrn init --git-hooks, vrn doctor и sync Vernier.app (macOS)
make macos-install   # сборка автономного Vernier.app (UI + vrn* + PG17) и установка в /Applications
make macos-sync      # быстрое in-place обновление /Applications/Vernier.app (~5 с, без перекопирования PG17)
make macos-dmg       # сборка установочного dist/Vernier-<version>-<arch>.dmg (BUNDLE_POSTGRES=1 по умолчанию)
make test            # Go vet + test -race (включая TestNoInlineSQLInDeskGoFiles), pagesgen -race, web tsc + bun test + vite build
make spec-validate   # проверка OpenSpec, ADR-медиации и ADR
make arch-check      # проверка компонентов C4 и рефлексии зависимостей
make pages           # сборка VitePress-портала с ignoreDeadLinks: false
```

Подробнее о правилах worktree, строгом write-scope с завершающим `/`, генерации OpenAPI/Orval и визуальной верификации в Chrome CDP -- в [`CONTRIBUTING.md`](CONTRIBUTING.md) и [`docs/dev/development.md`](docs/dev/development.md).

## Лицензия

[MIT](LICENSE). Copyright (c) 2026 Vernier Authors.
