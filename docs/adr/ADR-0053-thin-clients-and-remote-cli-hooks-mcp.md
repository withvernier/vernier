---
status: accepted
affects_c4: [macos-shell, ui-desk, ui-api, ui-hq, ui-kit, agent, coordinator, desk, desk-orchestration, gitcheck]
capabilities: [desk-workbench, agent-inbox, worktree-git, coordinator-waves]
---

# ADR-0053: Тонкие клиенты (Web PWA, macOS `Vernier.app` Dual-Mode) и удалённый контур CLI, Hooks и MCP

> Обновляет [ADR-0020](ADR-0020-macos-desktop-app-and-dmg.md) и [ADR-0042](ADR-0042-acp-wave2-client-gatekeeper.md) (включая инвариант `INV-005`), дополняет [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md) и [ADR-0051](ADR-0051-external-postgresql-and-headless-server-deployment.md).

## Контекст

Все клиентские поверхности Vernier создавались под локальный `http://127.0.0.1:<port>` и общую файловую систему с `vrn-desk`:

1. **Web UI (`web/`):** `web/src/api/mutator.ts` не обрабатывает `401` (а на `403` вызывает `GET /` ради автовыдачи cookie); `web/src/api/desk/backup.ts` вызывает `fetch` в обход `deskFetch`; `web/src/features/coordinator/use-chief-stream.ts` при `401` уходит в бесконечный reconnect каждые `1500ms`, а `web/src/api/desk/sse.ts` запускает polling каждые `5s` без учёта `navigator.onLine`, `document.visibilityState` и `401`; `web/src/api/use-desk-data.ts` отключает retry на транзиентные 502/503/504; в интерфейсе отображаются локальные действия IDE/Finder/Terminal (`web/src/features/desk/sheets/agent-workspace.tsx`), `make dogfood` (`web/src/app/binary-stale-banner.tsx`), хардкод `"Вы"` (`web/src/api/desk/use-desk-mutations.ts`) и project-wide `rev`, порождающий `409 Conflict` при одновременной работе команды.
2. **macOS `Vernier.app` (`macos/`):** приложение различает только `.managed`/`.external` (`macos/Sources/DeskProcessHelpers.swift`, `macos/Sources/VernierSettingsStore.swift`), проверяет готовность через `probeDesk` с таймаутом `0.9s`, отключённым прокси и ожиданием `200` + `<title>Vernier</title>` (`macos/Sources/DeskProcessManager.swift`), не использует Keychain, блокирует нативные мосты (`macos/Sources/VernierSpotlightBridge.swift`) вне loopback и опрашивает локальный `/bin/ps` (`macos/Sources/VernierAgentProcessProbe.swift`).
3. **CLI (`vrn`/`vrn agent`), Hooks (`vrn hook`) и MCP:** транспорт (`internal/agentcli/deskclient/transport.go`, `internal/agentcli/client.go`, `cmd/vrn/desk.go`, `cmd/vrn/rag.go`, `cmd/vrn/metrics.go`, `cmd/vrn/demo.go`) завязан на `http://127.0.0.1:%d` и `&http.Transport{Proxy: nil}` (`internal/agentcli/deskclient/desk_http.go`); `internal/agentcli/deskclient/sse.go` молча переводит `401`/`403` в `ErrSSEUnavailable`; `repoGuardTransport` (`internal/agentcli/project_isolation.go`) сравнивает `X-VRN-Repo-Hash` по абсолютному пути диска клиента (ломая 100% удалённых вызовов); команды `start`/`submit`/`check-write`/`vrn hook`/`evaluate` предполагают доступность локального worktree на сервере, а `ValidateReadOnlyMCPServers` (`internal/coordinator/acp/protocol.go`, [ADR-0042](ADR-0042-acp-wave2-client-gatekeeper.md), `INV-005`) запрещает любые не-loopback HTTP/SSE MCP-серверы.

## Решение

### 1. Кроссплатформенный тонкий клиент: Web UI + PWA (без Electron/Tauri в v1)

Для Linux, Windows и браузерной работы на macOS основным тонким клиентом становится существующий Sliding Desk Web UI, доведённый до **PWA** (`manifest.webmanifest`, иконки, минимальный Service Worker для installability и опционально Web Push), без отдельного Electron/Tauri-приложения в v1:

- **Единый same-origin HTTPS транспорт:** аутентификация через `HttpOnly; Secure; SameSite=Lax` session cookie ([ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md)) обеспечивает нативную работу `fetch`, обоих `EventSource` (`web/src/api/desk/sse.ts`, `web/src/features/coordinator/use-chief-stream.ts`) и `<img src=...>` без передачи Bearer-токенов в query-параметрах и без Blob-обходов.
- **Устойчивость к сети и `401`:** `web/src/api/desk/backup.ts` переводится на `deskFetch`; `web/src/api/mutator.ts` при `401` переводит клиент в состояние логина без попытки авто-cookie; SSE-клиенты прекращают reconnect на `401`/`403`, используют exponential backoff с jitter и учитывают `navigator.onLine` и `document.visibilityState`; в `web/src/api/use-desk-data.ts` включается ограниченный retry на 502/503/504.
- **Адаптация по серверным `capabilities` и multi-user UX:**
  - На основании `GET /api/auth/me` и флагов `capabilities` (`local_workspace_tools`, `can_admin`) скрываются или адаптируются локальные поверхности (`web/src/features/desk/sheets/agent-workspace.tsx`, `web/src/app/binary-stale-banner.tsx`, локальные пути/PID/Metal/Ollama/backup).
  - `web/src/app/workspace-rail.tsx` расширяется до переключателя Server + Project (`/p/:slug/...` с шарингом глубоких ссылок); ключи `localStorage` скоупятся по `origin + projectId`.
  - В истории решений и таймлайне отображаются реальные актёры (`actor.display_name`) вместо `"Вы"`; мутации (`web/src/api/desk/use-desk-mutations.ts`) переходят с глобального `rev` на per-entity версии (`task_rev`/`request_rev`) для снижения ложных `409 Conflict`, дополняясь мягким SSE presence (индикация активного просмотра сущности без слежки и метрик по [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md)).

### 2. macOS `Vernier.app` Dual-Mode (Local + Remote одновременно)

Обновляется архитектура [ADR-0020](ADR-0020-macos-desktop-app-and-dmg.md) с полной сохранностью локального автономного `.dmg`:

- **Модель таргетов `DeskTarget`:** бинарный режим `.managed`/`.external` (`macos/Sources/DeskProcessHelpers.swift`, `macos/Sources/VernierSettingsStore.swift`) заменяется на `DeskTarget` (`localProject(path)` | `remoteProject(profileID, projectID)` | `demo`). Локальные и удалённые окна могут работать одновременно; для `remoteProject` не запускаются `DeskProcessManager` и опрос `/bin/ps` (`macos/Sources/VernierAgentProcessProbe.swift`).
- **Профили и macOS Keychain:** вводится `RemoteServerProfile` (`https` origin, `profileID`, имя, опциональная привязка клиентского сертификата) с хранением токенов и mTLS `SecIdentity` строго в **macOS Keychain** (`SecItem*`).
- **OAuth2/OIDC, mTLS и сетевая готовность:**
  - Вход в удалённый сервер выполняется через **`ASWebAuthenticationSession`** (поддержка Passkeys, Touch ID и корпоративного SSO, callback `vernier://auth-callback`) с записью `HttpOnly` cookie в выделенный `WKWebsiteDataStore(forIdentifier: profileID)` на весь сервер-профиль.
  - В `macos/Sources/VernierWebNavigationDelegate.swift` разрешаются маршруты `/login`, `/auth/*`, `/p/*` и обрабатывается `URLAuthenticationMethodClientCertificate` (mTLS) / корпоративный CA.
  - Для удалённых профилей вместо `0.9s` no-proxy `probeDesk` (`macos/Sources/DeskProcessManager.swift`) используется системная конфигурация `URLSessionConfiguration.default` (с системным прокси/VPN и таймаутом `8–10s`) и проверка `GET /api/health`.
- **Двухуровневое доверие origin:**
  - `isTrustedDeskOrigin` (loopback ИЛИ точный `https` origin активного `RemoteServerProfile`) — разрешает нативный **Spotlight** (`macos/Sources/VernierSpotlightBridge.swift`), Deep Links, Widget и Share Extension в remote-окнах.
  - `isTrustedLocalLoopbackOrigin` (строго loopback) — ограничивает локальные привилегированные мосты (`vernierRebuildApp`, `vernierInstallCLI`, Editor/Terminal/Open Repository), которые скрываются для remote-окон; в заголовке окна показывается `project · host`.

### 3. Удалённый CLI (`--server`, `vrn login`) и локальный stdio-прокси `vrn mcp`

- **Конфигурация и транспорт `deskclient`:** добавляются флаг `--server` / переменная `VRN_SERVER_URL`, профили `~/.config/vernier/config.yaml` и команда `vrn login` (сохраняющая `vrn_pat_` в Keychain или `credentials.json` с правами `0600`). В `internal/agentcli/deskclient/desk_http.go` отключается жёсткий `Proxy: nil` в пользу `http.ProxyFromEnvironment`, добавляется retry с backoff+jitter на `429`/`502`/`503`/`504`, а `internal/agentcli/deskclient/sse.go` явно возвращает ошибку аутентификации на `401`/`403` вместо тихого `ErrSSEUnavailable`.
- **Идентификация проекта без локального пути:** в удалённом режиме `repoGuardTransport` (`internal/agentcli/project_isolation.go`) проверяет логический заголовок **`X-VRN-Project-ID`** (стабильный UUID/slug проекта или канонический remote) вместо `X-VRN-Repo-Hash` по абсолютному пути на диске клиента; в `local`-режиме сохраняется обратная совместимость с `X-VRN-Repo-Hash`.
- **Удалённый MCP и `vrn mcp` stdio-прокси:**
  - Маршрут `/p/{project_id}/mcp` (`internal/desk/project/directory.go`) защищается обязательным `Authorization: Bearer` (scoped `vrn_pat_`/`vrn_agt_` с `mcp:read` или OAuth 2.1).
  - Вводится локальная подкоманда **`vrn mcp [--server ...] [--project ...]`** — stdio-прокси поверх `deskclient`, позволяющий IDE (Cursor, Claude Code, Codex) подключаться к удалённому серверу одной строкой конфигурации без хранения plaintext-токенов в файлах репозитория.
- **Уточнение [ADR-0042](ADR-0042-acp-wave2-client-gatekeeper.md) и `INV-005`:** `ValidateReadOnlyMCPServers` (`internal/coordinator/acp/protocol.go`) в режиме `local` по-прежнему пропускает только loopback HTTP/SSE и secret-free `stdio`, а в режиме `remote` дополнительно разрешает **явно доверенный HTTPS URL самого `vrn-desk`** со scoped read-only токеном (`readOnly: true`, без write/exec скоупов), оставаясь fail-closed для всех остальных внешних хостов и мутирующих скоупов.

### 4. Топология C1 для удалённых агентов: push-on-submit и signed Policy Lease

Для полноценной работы локальных CLI-агентов ноутбука против удалённого сервера (Этап 2 / Топология C1 из [ADR-0051](ADR-0051-external-postgresql-and-headless-server-deployment.md)):

- **Отвязка от серверной ФС:** клиент никогда не передаёт серверный `Repos[...].Path` в локальный `git`; сервер никогда не вызывает локальные `WorktreeHead`/`os.Lstat` по клиентскому пути `work_run.root` (координата `(client_host_id, worktree_path)` становится информационной), а `.vernier/policy.yaml` и `openspec/` читаются сервером из Git blob собственного зеркала.
- **Push-on-submit в `refs/vernier/runs/<run_id>`:** перед вызовом `submit` или серверного `evaluate` удалённый CLI отправляет коммит рабочей ветки в выделенную ссылку `refs/vernier/runs/<run_id>` удалённого зеркала. Сервер независимо верифицирует `Contains`, `CheckDiff`, `CheckTestWeakening`, `FactSheet`, `Evaluator` и бесконтактный `Merge`/`Bisect` по собственным Git-объектам — сохраняя A0–A4 без доверия self-reported данным ноутбука.
- **Подписанный Policy Lease для `vrn hook` и `check-write`:** локальный `vrn hook` (`internal/hook/policy.go`) выполняет containment и symlink-проверку на диске клиента и передаёт относительные пути. Чтобы исключить WAN-латентность на каждый вызов инструмента и ложные блокировки при кратких обрывах сети, сервер выдаёт короткоживущий (**30–60 секунд**) подписанный **Ed25519/HMAC Policy Lease** (привязанный к `run_id`, `part`, `rev`, `allowed_paths` и статусу `taint`) с немедленной инвалидацией по SSE. При истечении срока, невалидной подписи или отзыве lease (например, при `taint` или A3) хук немедленно переходит в fail-closed блокировку.

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Отдельный Electron или Tauri десктоп-клиент для Linux/Windows в v1 | ~90% интерфейса уже в React; отдельное приложение удваивает затраты на сборку, подпись, автообновления и ломает встроенный корпоративный SSO/Passkeys/CA браузера. | Web UI + PWA в v1 (возврат к Tauri только при подтверждённом запросе на OS-трей и системный hotkey) + нативный Dual-Mode `Vernier.app` на macOS. |
| Передавать Bearer-токен в URL для `EventSource` и `<img src=...>` | Утечка токена в access-логи прокси, историю браузера и `Referer`. | Same-origin HTTPS + `HttpOnly; Secure; SameSite=Lax` cookie для Web UI и `WKWebsiteDataStore` в `Vernier.app`. |
| Вызывать HTTP `check-write` синхронно на каждый tool call по WAN без кэширования либо отключать fail-closed при обрыве | Синхронный RTT по WAN тормозит агента и рвёт работу при джиттере, а fail-open разрушает границу записи [ADR-0003](ADR-0003-worktree-boundary.md). | Короткоживущий подписанный Ed25519/HMAC Policy Lease (30–60s) с мгновенной инвалидацией по SSE и fail-closed по истечении. |
| Доверять self-reported diff/test результатам ноутбука без push Git-объектов | Нарушает фундаментальную модель независимой верификации A0–A4. | Обязательный push в `refs/vernier/runs/<run_id>` с полной серверной проверкой Git-объектов. |

## Последствия и проверка

- **Положительные:**
  - Команда на macOS, Linux и Windows получает единый тонкий клиент без дублирования кодовой базы, а пользователи macOS сохраняют нативный UX (`Vernier.app` с одновременной работой Local и Remote проектов, Spotlight и Keychain).
  - IDE и локальные агенты подключаются к удалённому серверу через `vrn login` и `vrn mcp` без plaintext-токенов в репозитории и без потери инвариантов A0–A4 и fail-closed хуков.
- **Компромиссы:**
  - Требуется поэтапная адаптация клиентских команд CLI (Группы C и D), разделение origin-доверия в `Vernier.app` и ротация ключей подписи Policy Lease.
- **Способ проверки:**
  - Web UI тесты: обработка `401`, остановка SSE-реконнекта на `401`, маршрутизация `backup.ts` через `deskFetch`, скрытие локальных панелей по `capabilities`, скоупинг `localStorage` по `origin + projectId` и per-entity `rev`.
  - macOS тесты (`macos/Tests/`): модель `DeskTarget`, разделение `isTrustedDeskOrigin` и `isTrustedLocalLoopbackOrigin`, валидация remote HTTPS URL и отключение `DeskProcessManager` для remote-окон.
  - Go тесты: `ValidateReadOnlyMCPServers` (loopback + доверенный HTTPS `vrn-desk` + fail-closed отказ на посторонних внешних хостах), `X-VRN-Project-ID`, `vrn mcp` stdio-прокси, проверка подписи/TTL/отзыва Policy Lease и верификация `refs/vernier/runs/<run_id>` при `submit`.
  - `vrn agent spec validate` и `vrn agent arch check -reflexion -strict`.
