---
status: accepted
affects_c4: [macos-shell, ui-desk, desk, model]
capabilities: [mail, work-review, worktree-git]
---

# ADR-0020: Единое нативное приложение macOS (`Vernier.app`), упаковка в `.dmg` и быстрый контур `macos-sync`

## В трёх правилах (объяснение за 60 секунд)

1. **Один самодостаточный бандл без локального прокси и чтения токенов.** `Vernier.app` объединяет Swift 6 AppKit + `WKWebView` оболочку (`Contents/MacOS/Vernier`), бинарники `vrn-desk` (со встроенным через `go:embed` Sliding Desk UI), `vrn` и `vrn-agent` (`Contents/Helpers/`) и переносимый runtime PostgreSQL 17 (`Contents/Helpers/postgres/`). `WKWebView` загружает `http://127.0.0.1:<port>/` напрямую — сервер сам выдаёт браузерную `HttpOnly SameSite=Strict` cookie на `GET /`, а WebKit отправляет `Sec-Fetch-Site: same-origin`. Оболочка не запускает HTTP-прокси и не читает `operator.token`.
2. **Attach-first жизненный цикл и zero-dependency `.dmg`.** При запуске `DeskProcessManager` проверяет `GET http://127.0.0.1:<port>/`: если `vrn-desk` уже запущен из CLI, приложение подключается к нему без конфликта портов; иначе запускает встроенный `Contents/Helpers/vrn-desk` с флагом `-notify=false` (чтобы не дублировать нативные уведомления `UNUserNotificationCenter`), добавляя `Contents/Helpers/postgres/bin` в начало `PATH` через `DeskProcessHelpers.swift` (без принудительной подстановки `VRN_PG_BIN`, в связке с бандл-резолвером [ADR-0019](ADR-0019-zero-config-postgres-and-demo.md)). При `⌘Q` приложение корректно останавливает только запущенный им самим дочерний `vrn-desk` (`SIGTERM`).
3. **Быстрая доставка правок без пересборки `.dmg`.** Образ `dist/Vernier-<version>-<arch>.dmg` собирается штатным `hdiutil` для релизов и установки на чистый Mac (`BUNDLE_POSTGRES=1`), а в повседневной разработке изменения доставляются в `/Applications/Vernier.app` за ~5 секунд через `make macos-sync` (и автоматически из `make dogfood`) с сохранением `Contents/Helpers/postgres/` на месте, через dev-флаг `-ui-dir` в настройках (`⌘,`) или в 1 клик по `⌘⇧B` / кнопке «Обновить» на баннере `binary_stale`.

## Контекст

До этого решения работа со Sliding Desk на macOS требовала отдельного терминала для запуска `vrn-desk` и вкладки браузера, где отсутствовали нативный системный titlebar, живой счётчик очереди в Menu Bar, нативные баннеры `UNUserNotificationCenter` с переходом к задаче и единая установка перетаскиванием из `.dmg`.

При переносе нового Sliding Desk UI и прототипа macOS-оболочки в основной репозиторий нужно было решить три архитектурных вопроса:

1. **Граница аутентификации и CSP:** `internal/desk/routes/security.go` задаёт строгий `Content-Security-Policy: default-src 'self'; style-src 'self' 'unsafe-inline'; ...` и требует `Sec-Fetch-Site: same-origin` для cookie-сессий и `POST /api/git/merge`. В прототипе использовался промежуточный локальный прокси с чтением `operator.token` — в основном репозитории это нарушает принцип минимальных привилегий и удваивает SSE-трафик.
2. **Автономность без правки SQL-движка:** приложение из `.dmg` должно запускаться на чистом Mac без установленного Homebrew и PostgreSQL, сохраняя 100% паритет схемы PostgreSQL 17 ([ADR-0019](ADR-0019-zero-config-postgres-and-demo.md)).
3. **Скорость итераций разработчика:** полная пересборка `.dmg` занимает ~40–60 секунд и перепаковывает PostgreSQL; при активной разработке UI и Go-кода нужен контур доставки правок в живое приложение за секунды.

## Рассмотренные варианты

| Вариант | Суть | Решение |
| :--- | :--- | :--- |
| **Electron / Tauri с внешним `vrn-desk`** | Тяжёлый JS-рантайм или Rust-слой поверх браузера | Отклонено: лишний стек и вес бандла при наличии нативного Swift 6 + `WKWebView` и уже встроенного Go `vrn-desk`. |
| **Swift-оболочка с локальным HTTP-прокси и чтением `operator.token`** | Поднимать локальный прокси в Swift и подставлять Bearer-токен | Отклонено: лишний доступ к секретному `operator.token`, лишний сетевой хоп для SSE и дублирование раздачи статики `internal/desk/ui/`. |
| **Нативный Swift 6 + `WKWebView` напрямую к встроенному `vrn-desk` + переносимый PG17 + `macos-sync`** | Встраивать `vrn-desk`/`vrn`/`vrn-agent` и PG17 в `Contents/Helpers/`, ходить напрямую в `127.0.0.1:<port>`, обновлять in-place через `macos-sync` | **Выбрано:** нулевой доступ к `operator.token`, 100% соблюдение CSP и `SameSite=Strict`, один автономный `.dmg` и ~5-секундный цикл разработки. |

## Решение

### 1. Структура единого бандла `Vernier.app` (`macos/`)

- `Contents/MacOS/Vernier` — нативная оболочка Swift 6 + AppKit + `WKWebView` (`macos/Sources/VernierApp.swift`, `macos/Sources/DeskProcessManager.swift`):
  - унифицированный titlebar macOS (`NSToolbar` + `toolbarStyle = .unified`) с динамическим расчётом осей кнопок окна (`--vrn-mac-inset-left`, `--vrn-mac-bar-top`) и схлопыванием отступа в полноэкранном режиме;
  - `NSStatusItem` в Menu Bar с живым счётчиком очереди решений, списком активных запусков агентов и быстрыми командами;
  - нативные уведомления `UNUserNotificationCenter` (включая баннеры на переднем плане через `willPresent`) и управление через кнопку-колокольчик (`vernierNotifyControl`);
  - выбор репозитория (`⌘O`), список недавних проектов, демо-режим и пункт меню установки CLI `vrn`/`vrn-agent`/`vrn-desk` в `~/.local/bin`.
- `Contents/Helpers/{vrn-desk,vrn,vrn-agent}` — Go-бинарники, где `vrn-desk` уже содержит собранный Sliding Desk UI (`//go:embed ui`).
- `Contents/Helpers/postgres/` (при `BUNDLE_POSTGRES=1`, по умолчанию для `make macos-app` / `make macos-dmg`) — переносимый PostgreSQL `17.12`, упакованный скриптом `macos/scripts/bundle-postgres.sh` из верифицированного по SHA-256 образа `Postgres-2.9.7-17.dmg` с дедупликацией одинаковых `.dylib` в относительные симлинки.

### 2. Прямое подключение без прокси и строгое соблюдение CSP

- `DeskProcessManager.probeDesk` проверяет готовность сервера по `GET http://127.0.0.1:<port>/` (HTTP `200` + `<title>Vernier</title>`), не требуя токенов и не получая `403` от защищённого `/api/state`.
- `WKWebView` загружает `http://127.0.0.1:<port>/` напрямую: Go-сервер выдаёт `HttpOnly SameSite=Strict` cookie на `GET /`, а `fetch("/api/...")` и `EventSource("/api/events")` автоматически передают cookie и `Sec-Fetch-Site: same-origin`.
- Скрипт ранней инициализации темы и времени старта вынесен из inline `<script>` в статический файл `web/public/boot-init.js` (`<script src="/boot-init.js"></script>`), чтобы строгий заголовок `Content-Security-Policy: default-src 'self'` в `internal/desk/routes/security.go` оставался без ослаблений.

### 3. Упаковка `.dmg` и быстрый контур разработки

- **Релизный образ (`make macos-dmg`):** `macos/build-dmg.sh` собирает сжатый UDZO-образ `dist/Vernier-<version>-<arch>.dmg` штатным `/usr/bin/hdiutil` с симлинком `Applications`, SHA-256 суммой и опциональной подписью/нотаризацией через `DEVELOPER_ID` и `NOTARY_PROFILE`.
- **Быстрое обновление при разработке (`make macos-sync`):** `macos/sync-app.sh` пересобирает `web-build`, `bin/{vrn,vrn-desk,vrn-agent}` и Swift-оболочку, затем обновляет их внутри `/Applications/Vernier.app` на месте **без перекопирования** `Contents/Helpers/postgres/` (~5 сек). Цель `make dogfood` автоматически вызывает `macos/sync-app.sh --skip-build --no-launch`, если `/Applications/Vernier.app` установлен.
- **Обновление из самого приложения:** в `VernierApp` доступны настройка `-ui-dir <repo>/internal/desk/ui/dist` (`⌘,`), команда **«Пересобрать и обновить Vernier…» (`⌘⇧B`)** и кнопка **«Обновить»** на индикаторе `binary_stale` (`web/src/app/binary-stale-banner.tsx`), вызывающие `macos/sync-app.sh --detached-swap`.

## Последствия

- **Положительные:**
  - Пользователь получает единое macOS-приложение и установочный `.dmg`, работающие на чистом Mac без терминала, Homebrew и внешней установки PostgreSQL.
  - Безопасность локального сервера не ослаблена: CSP строгий (`default-src 'self'`), `operator.token` не читается оболочкой, а все мутации идут по `SameSite=Strict` cookie.
  - После любого слияния задач в `main` обновление `/Applications/Vernier.app` занимает ~5 секунд по `⌘⇧B`, кнопке «Обновить» или `make macos-sync`.
- **Компромиссы и риски:**
  - Встроенный переносимый PostgreSQL 17 увеличивает размер автономного `.dmg` до ~125 МБ (против ~20 МБ при `BUNDLE_POSTGRES=0`).
  - Локальные сборки без `DEVELOPER_ID` подписываются ad-hoc (`codesign --sign -`); для распространения на другие машины без предупреждения Gatekeeper требуются `DEVELOPER_ID` и `NOTARY_PROFILE`.

## Проверка

1. `vrn agent arch check -reflexion -strict` и `vrn agent spec validate` — проверяют целостность `openspec/architecture.yaml` (`ui-desk` и `macos-shell`, выделенные в [ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md)) и каталога ADR.
2. `make test-web` и `scripts/check-quality.sh --base <sha>` — проверяют сборку `web/` (включая `boot-init.js` и `binary-stale-banner.tsx`), erosion-бюджет и свежесть `internal/desk/ui/`.
3. `make macos-dmg` и изолированный холодный запуск `Contents/Helpers/vrn-desk` с пустым `PATH=/usr/bin:/bin` и `VRN_PG_BIN=<App>/Contents/Helpers/postgres/bin` — подтверждают автономный старт, `200 OK` на `/` и `/boot-init.js`, выдачу `Set-Cookie`, доступ к `/api/state` с `Sec-Fetch-Site: same-origin` и `codesign --verify --deep --strict` на смонтированном `.dmg`.
