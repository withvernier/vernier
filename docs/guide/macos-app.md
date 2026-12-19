# Нативное приложение macOS (`Vernier.app` и `.dmg`)

**`Vernier.app`** — это единое нативное приложение для macOS (Swift 6 + AppKit + `WKWebView`), которое объединяет рабочий стол **Sliding Desk**, встроенный локальный сервер `vrn-desk`, утилиты командной строки `vrn` / `vrn-agent` и переносимый runtime **PostgreSQL 17** в одном самодостаточном бандле ([ADR-0020](../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

Приложение работает на чистом Mac без установки Homebrew, без отдельного терминала и без внешней настройки PostgreSQL ([ADR-0019](../adr/ADR-0019-zero-config-postgres-and-demo.md)), при этом полностью сохраняя модель безопасности локального сервера.

---

## Что входит в бандл `Vernier.app`

```text
Vernier.app/
└── Contents/
    ├── Info.plist
    ├── MacOS/
    │   └── Vernier              # Swift 6 + AppKit + WKWebView + Menu Bar + уведомления
    └── Helpers/
        ├── vrn-desk             # Go-сервер со встроенным Sliding Desk UI (//go:embed ui)
        ├── vrn                  # Операторский CLI
        ├── vrn-agent            # Непривилегированный CLI для ИИ-агентов
        └── postgres/            # Переносимый PostgreSQL 17 (верифицированный SHA-256)
```

```mermaid
flowchart TB
    USER["Разработчик (macOS)"] ---|"Menu Bar + уведомления"| APP["Vernier.app (Swift 6 + AppKit + WKWebView)"]
    APP -->|"Attach-first · VRN_PG_BIN · SameSite=Strict cookie"| DESK["Contents/Helpers/vrn-desk (127.0.0.1:port)"]
    CLI["~/.local/bin/vrn и vrn-agent"] -->|"HTTP X-VRN-Actor: agent"| DESK
    DESK -->|"Unix-сокет"| PG["Contents/Helpers/postgres (PG17) или локальный PG17"]
    DESK -->|"go:embed ui"| UI["Sliding Desk (4 пространства: Стол, Штаб, Знания, Граф)"]
```

### Главные архитектурные гарантии

1. **Прямое подключение без локального прокси и без чтения `operator.token`.** `DeskProcessManager` проверяет готовность `http://127.0.0.1:<port>/` (`200 OK`), а `WKWebView` загружает URL напрямую. Сервер `vrn-desk` сам выдаёт защищённую `HttpOnly; SameSite=Strict` cookie на `GET /`, а WebKit передаёт `Sec-Fetch-Site: same-origin` на все `/api/*` и SSE-запросы. Оболочка физически не читает `operator.token` и не ослабляет строгий `Content-Security-Policy: default-src 'self'` (ранняя инициализация темы вынесена в `/boot-init.js`).
2. **Attach-first жизненный цикл.** При старте `Vernier.app` сначала проверяет, не запущен ли уже `vrn-desk` на нужном порту (например, из терминала). Если сервер уже работает — приложение подключается к нему без конфликта портов; если нет — запускает встроенный `Contents/Helpers/vrn-desk` с флагом `-notify=false` (чтобы не дублировать баннеры `UNUserNotificationCenter`) и переменной `VRN_PG_BIN`, указывающей на `Contents/Helpers/postgres/bin`. При закрытии приложения (`⌘Q`) останавливается только тот дочерний `vrn-desk`, который был запущен самим приложением (`SIGTERM`).
3. **Изолированный каталог БД на репозиторий и автоимпорт legacy `~/.vernier`.** Для каждого открытого Git-репозитория `Vernier.app` автоматически выделяет собственный приватный (`0700`) каталог данных `~/.vernier/repos/<slug>-<hash12>` (с защитой длины пути под лимит Unix-сокета macOS `104` байта). Если на машине существует старая база `~/.vernier/postgres`, при первом открытии репозитория `LegacyDataMigrator` выполняет безопасный автоимпорт с транзакционным откатом при ошибке и маркером `.migrated-per-repo`.

---

## Возможности нативной оболочки macOS

- **Унифицированный titlebar (`NSToolbar` + Liquid Glass):** верхняя стеклянная капсула Sliding Desk автоматически выравнивается по осям системных кнопок окна («светофора») через runtime-переменные `--vrn-mac-inset-left` и `--vrn-mac-bar-top` и плавно схлопывает отступ в полноэкранном режиме.
- **Живой индикатор в Menu Bar (`NSStatusItem`):** показывает актуальный счётчик задач, ожидающих вашего решения (**A1–A4**), список активных запусков агентов и быстрые переходы в окно или к конкретной задаче.
- **Нативные уведомления `UNUserNotificationCenter`:** доставляют баннеры о новых запросах A1–A4, завершении запусков Координатора и срабатывании `FailFastBreaker` (включая уведомления на переднем плане через `willPresent`); клик по баннеру фокусирует нужную задачу. Управлять уведомлениями можно кнопкой-колокольчиком прямо в интерфейсе.
- **Переключение проектов и учебный режим:** меню **«Файл → Открыть репозиторий…» (`⌘O`)**, список недавних репозиториев и мгновенный запуск учебного демо-режима без настройки PostgreSQL.
- **Установка CLI в один клик:** пункт меню **«Vernier → Установить CLI `vrn` в `~/.local/bin`…»** устанавливает `vrn`, `vrn-agent` и `vrn-desk` из бандла `Contents/Helpers/` для работы с терминальными ИИ-агентами (`codex`, `claude`, `agy`).

---

## Установка и сборка `.dmg`

### Из исходного репозитория

```sh
# 1. Собрать и установить /Applications/Vernier.app (со встроенным PG17)
make macos-install

# 2. Собрать автономный установочный образ dist/Vernier-<version>-<arch>.dmg
make macos-dmg

# 3. Облегчённая сборка без упаковки PostgreSQL (~20 МБ вместо ~125 МБ)
BUNDLE_POSTGRES=0 make macos-app
```

Скрипт `macos/build-dmg.sh` использует штатный `/usr/bin/hdiutil` для создания сжатого образа `UDZO` с симлинком `Applications` и генерирует SHA-256 контрольную сумму. Для распространения на другие Mac без предупреждений Gatekeeper поддерживаются переменные `DEVELOPER_ID` и `NOTARY_PROFILE` (подпись и нотаризация Apple); без них локальная сборка подписывается ad-hoc (`codesign --sign -`).

---

## Быстрый контур доставки правок (`macos-sync` и `⌘⇧B`)

Полная пересборка `.dmg` со встроенным PostgreSQL 17 нужна только для релизов и чистой установки. В ежедневной разработке используются три быстрых механизма:

| Способ | Команда / действие | Время | Когда применять |
| :--- | :--- | :---: | :--- |
| **Синхронизация бандла** | `make macos-sync` | ~5 с | Пересобирает `web-build`, `bin/{vrn,vrn-desk,vrn-agent}` и Swift-оболочку и обновляет `/Applications/Vernier.app` на месте, **не трогая `Contents/Helpers/postgres/`**. |
| **Автосинхронизация при догфудинге** | `make dogfood` | ~5 с | Автоматически вызывает `macos/sync-app.sh --skip-build --no-launch`, если `/Applications/Vernier.app` установлен. |
| **Обновление прямо из приложения** | `⌘⇧B` или кнопка **«Обновить»** на баннере `binary_stale` | ~5 с | Запускает `macos/sync-app.sh --detached-swap`, аккуратно перезапускает приложение и возвращает к открытому проекту. |
| **Живой dev-UI** | Настройки (`⌘,`) → `-ui-dir <repo>/internal/desk/ui` | мгновенно | Раздаёт свежую сборку `web/` напрямую с диска без перекомпиляции бинарника `vrn-desk`. |

---

## Связанные материалы

- [Быстрый старт с Vernier](getting-started.md) — установка CLI, учебный режим `vrn demo --open` и первый цикл.
- [Работа в Sliding Desk](sliding-desk.md) — 4 пространства рабочего стола (**Стол**, **Штаб**, **Знания**, **Граф**) и горячие клавиши.
- [Встроенный Координатор и Штаб](coordinator.md) — запуск волн ИИ-агентов, режимы `suggest` / `armed` / `paused` и настройка раннеров.
- [ADR-0019: Zero-config PostgreSQL 17 и `vrn demo`](../adr/ADR-0019-zero-config-postgres-and-demo.md)
- [ADR-0020: Единое нативное приложение macOS (`Vernier.app`) и `.dmg`](../adr/ADR-0020-macos-desktop-app-and-dmg.md)
