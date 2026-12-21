# Vernier

[English](README.md) | **Русский** | [Портал документации](https://withvernier.github.io/vernier/ru/) | [Релизы](https://github.com/withvernier/vernier/releases)

**Vernier** -- локальное рабочее пространство для разработки с ИИ-агентами. Оно объединяет задачи, согласованные планы, изолированные ветки Git, живые диффы, карту архитектуры и независимые проверки в одном спокойном интерфейсе на локальном PostgreSQL 17.

- **Локальность и встроенный поиск:** работает на вашем компьютере (`127.0.0.1`) с локальным PostgreSQL 17 и встроенным гибридным поиском -- без облачных аккаунтов и внешних поисковых серверов.
- **Sliding Desk на 9 языках:** просматривайте предложения, чистые диффы, доказательства проверок и связанные решения в браузере, терминале или нативном приложении macOS `Vernier.app` (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) с устойчивой прокруткой и удобной шириной карточек.
- **Кумулятивный уровень контроля A0-A4 и Шеф-Координатор:** выберите, сколько решений Vernier может закрывать сам по шкале `A0 | A1 | A2 | A3 | A4` (`A0` по умолчанию). На `A0-A2` критические и высокорисковые решения (`A3`) остаются за оператором; при явном выборе `A3` или `A4` детерминированные проверки `A0`, отмена, вето и откат в один клик остаются обязательными на любом уровне.
- **Живая карта архитектуры (`RealityGraph`):** связывает задачи, спецификации, 24 архитектурных компонента (`24/24` подкреплены ADR, 119 трасс код -> тест), исходный код и проверенные внешние заметки с проверкой соответствия архитектуры коду.
- **Изолированные ветки и слияние в один клик:** каждый запуск агента работает в отдельном Git worktree с контролем разрешённых файлов (`check-write`), независимой проверкой в чистом режиме (`vrn agent evaluate`) и защитой тестов от подмены (`vrn agent test-guard`). Слияние в целевую ветку подтверждается проверкой актуальности задачи и ветки.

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

## Как устроена работа

1. **Спланируйте изменения.** Опишите задачу, разбейте её на проверяемые части (`R1..Rk`), укажите разрешённые пути (`-path`) и обязательные проверки (`-check`). [Координатор](docs/guide/coordinator.md) запускает непересекающиеся части параллельно, отвечает в потоке в реальном времени и показывает структурированные карточки решений в пределах вашего уровня контроля (`A0 | A1 | A2 | A3 | A4` по [ADR-0029](docs/adr/ADR-0029-control-level-and-a0-a4-gates.md): на `A0-A2` гейт `A3` остаётся за оператором, а детерминированные проверки `A0` обязательны на любом уровне).
2. **Изолируйте выполнение.** Каждый агент работает в собственном Git worktree. [Хуки и правила доступа](SECURITY.md) вместе с защитой от подмешивания непроверенных данных блокируют правки вне области и утечки секретов. Глубина контекста (`--tier l0|l1|l2`) строго отделена от гейтов согласования (`A0-A4`). [Карта архитектуры C4](docs/architecture/c4.md) и `RealityGraph` удерживают код в заявленных границах, а встроенный поиск работает поверх PostgreSQL 17 ([ADR-0026](docs/adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)).
3. **Проверьте результат и слейте ветку.** `vrn agent evaluate` прогоняет обязательные проверки на чистой копии предъявленного коммита и фиксирует криптографическое доказательство. В [Sliding Desk](docs/guide/sliding-desk.md) ([ADR-0025](docs/adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md)) вы просматриваете чистый дифф, карточки проверок и связанные решения без скачков прокрутки, принимаете части независимо (`A2`) и сливаете ветку в один клик (`A4`) с проверкой актуальности задачи и состояния Git.

Для работы доступны браузер, CLI и [приложение macOS](docs/guide/macos-app.md). Контракты проекта хранятся в [OpenSpec](openspec/README.md) (8 спецификаций, 173 требования, 330 сценариев, 16 проверяемых инвариантов `INV-*`), [манифесте C4](openspec/architecture.yaml) (4 контейнера, 24 компонента, 119 трасс код -> тест) и [реестре ADR](docs/adr/README.md) (45 принятых архитектурных решений, включая [ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md), [ADR-0029](docs/adr/ADR-0029-control-level-and-a0-a4-gates.md), [ADR-0030](docs/adr/ADR-0030-guided-onboarding-and-project-bootstrap.md), [ADR-0031](docs/adr/ADR-0031-desk-package-boundaries.md) и [ADR-0032](docs/adr/ADR-0032-acp-transport-and-coordinator-client.md)).

## Навигация по документации (Diataxis)

| Раздел | Назначение | Ссылки |
| :--- | :--- | :--- |
| **Навигатор** | Единая точка входа по ролям и задачам | [Карта документации (`docs/README.md`)](docs/README.md), [GitHub Pages](https://withvernier.github.io/vernier/ru/) |
| **Руководства (`docs/guide/`)** | Пошаговый старт, Sliding Desk, Координатор, приложение macOS, внешние сигналы, Jira, импорт `.eml` | [Руководства (`docs/guide/`)](docs/guide/), [Команды `vrn` / `vrn agent`](docs/agent.md), [Навык `vernier`](skills/vernier/SKILL.md) |
| **Концепции (`docs/concepts/`)** | Гейты A0-A4 и уровень контроля, независимая приёмка, защита от непроверенных данных, `RealityGraph` и Sliding Desk | [Концепции (`docs/concepts/`)](docs/concepts/), [C4 от контекста до кода](docs/architecture/c4.md), [Модель данных](docs/data-model.md) |
| **Исследования (`docs/research/`)** | Научная база, разбор SDD, сравнение и эволюция архитектуры | [Исследования (`docs/research/`)](docs/research/), [Сравнение](docs/comparison.md), [Сверка знаний](docs/knowledge-reconciliation.md) |
| **Презентации и PDF (`output/pdf/`)** | Печатные руководства и 16:9 презентация | [Презентация (16:9)](output/pdf/vernier-presentation.pdf), [Контекст и граф (6 слайдов)](output/pdf/vernier-work-context.pdf), [Атлас (31 стр.)](output/pdf/vernier-atlas.pdf), [Модель данных (17 стр.)](output/pdf/vernier-data-model.pdf) |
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
