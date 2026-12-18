# Vernier

[English](README.md) · **Русский** · [Docs Portal](https://withvernier.github.io/vernier/ru/)

Vernier связывает задачу, согласованный план, Git-дифф и доказательства проверок в локальном **Sliding Desk**. Агент работает в отдельном Git worktree в пределах утверждённых путей. Оператор проверяет результат и принимает решение.

## Быстрый старт

- [Установить Vernier](docs/guide/getting-started.md#установка) — проверка контрольных сумм релизных артефактов (`vrn-<os>-<arch>`, `vrn-desk-<os>-<arch>`) или сборка из исходников.
- [Пройти первый цикл в учебной базе](docs/guide/getting-started.md#учебная-база) — утвердить критерий, увидеть дифф и доказательство и найти решение после перезапуска.
- [Подключить рабочий репозиторий](docs/guide/getting-started.md#рабочий-проект).

[Карта документации](docs/README.md) · [Справочник CLI](docs/agent.md) · [История изменений](CHANGELOG.md) · [Подготовка выпуска и GitHub Pages](docs/guide/release.md) · [Презентация](output/pdf/vernier-presentation.pdf)

## Как устроена работа

1. **Спланируйте изменения.** Опишите задачу, согласуйте критерии, разрешённые пути и проверки. [Координатор](docs/guide/coordinator.md) помогает определить, какие задачи можно выполнять параллельно.
2. **Изолируйте работу.** У каждого запуска свой Git worktree. [Хуки и правила доступа](SECURITY.md) ограничивают запись. [Граф связей](docs/architecture/c4.md) помогает сопоставить код с архитектурой.
3. **Проверьте результат.** В [Sliding Desk](docs/guide/sliding-desk.md) откройте дифф, результаты проверок и связанные решения. Оператор отдельно принимает работу и разрешает слияние в целевую ветку.

Для работы доступны браузер, CLI и [приложение macOS](docs/guide/macos-app.md). Контракты проекта собраны в [OpenSpec](openspec/README.md), [манифесте C4](openspec/architecture.yaml) и [реестре ADR](docs/adr/README.md).

## Навигация по документации (Diátaxis)

| Раздел | Назначение | Ссылки |
| :--- | :--- | :--- |
| **Навигатор** | Единая точка входа по ролям и задачам | [Карта документации (`docs/README.md`)](docs/README.md) · [GitHub Pages](https://withvernier.github.io/vernier/ru/) |
| **Руководства (`docs/guide/`)** | Пошаговый старт, работа оператора и агента, локальные проекты, Jira, импорт `.eml` | [Руководства (`docs/guide/`)](docs/guide/) · [Команды `vrn` / `vrn agent`](docs/agent.md) · [Навык `vernier`](skills/vernier/SKILL.md) |
| **Концепции (`docs/concepts/`)** | Чекпоинты L0–L4, независимая приёмка, 2D IFC, `RealityGraph` и Sliding Desk | [Концепции (`docs/concepts/`)](docs/concepts/) · [C4 от контекста до кода](docs/architecture/c4.md) · [Модель данных](docs/data-model.md) |
| **Исследования (`docs/research/`)** | Научная база, разбор SDD, сравнение с CTX и эволюция архитектуры | [Исследования (`docs/research/`)](docs/research/) · [Сравнение с CTX](docs/comparison.md) · [Сверка знаний](docs/knowledge-reconciliation.md) |
| **Презентации и PDF (`output/pdf/`)** | Печатные руководства и 16:9 презентация в стиле Quiet Luxury | [Презентация (16:9)](output/pdf/vernier-presentation.pdf) · [Контекст и граф (6 слайдов)](output/pdf/vernier-work-context.pdf) · [Атлас (31 стр.)](output/pdf/vernier-atlas.pdf) · [Модель данных (17 стр.)](output/pdf/vernier-data-model.pdf) |
| **Справочник и разработка (`docs/dev/`)** | Кодовая база, `Makefile`, OpenAPI/Orval, API/SSE/MCP, Web UI, хуки и проверки слияния | [Инженерный портал (`docs/dev/`)](docs/dev/index.md) · [Участие (`CONTRIBUTING`)](CONTRIBUTING.md) · [Безопасность (`SECURITY`)](SECURITY.md) |

## Проверки и вклад

```sh
make sqlc            # генерация типобезопасного слоя internal/desk/dbgen/ из internal/desk/sql/queries/*.sql
make dogfood         # сборка, установка vrn/навыков, vrn init --git-hooks, vrn doctor и sync Vernier.app (macOS)
make macos-install   # сборка автономного Vernier.app (UI + vrn* + PG17) и установка в /Applications
make macos-sync      # быстрое in-place обновление /Applications/Vernier.app (~5 с, без перекопирования PG17)
make macos-dmg       # сборка установочного dist/Vernier-<version>-<arch>.dmg (BUNDLE_POSTGRES=1 по умолчанию)
make test            # Go vet + test -race (включая TestNoInlineSQLInDeskGoFiles), pagesgen -race, web tsc + vite build
make spec-validate   # проверка OpenSpec и ADR
make arch-check      # проверка компонентов C4 и зависимостей
make pages           # сборка VitePress-портала с ignoreDeadLinks: false
```

Подробнее о правилах worktree, строгом write-scope с завершающим `/`, генерации OpenAPI/Orval и визуальной верификации в Chrome CDP — в [`CONTRIBUTING.md`](CONTRIBUTING.md) и [`docs/dev/development.md`](docs/dev/development.md).

## Лицензия

[MIT](LICENSE). Copyright (c) 2026 Vernier Authors.
