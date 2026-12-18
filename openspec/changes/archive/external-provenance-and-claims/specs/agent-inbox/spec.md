## ADDED Requirements

### Requirement: Серверная авторизация акторов и проекции чтения

Desk SHALL определять полномочия вызывающего субъекта на сервере по принципу запрета по умолчанию (`operator`, `agent`, `connector`, `unknown`) независимо от декларируемого клиентом заголовка `X-VRN-Actor`, применяя единую политику чтения и записи для `/api/action`, `/api/git/merge`, `/api/commands/{id}`, `/api/state`, `/api/day`, `/api/zones`, `/api/blobs/{sha256}`, `/files/*`, SSE, поиска и MCP.

#### Scenario: Авторизованный локальный оператор выполняет операторское действие
- **WHEN** субъект с подтверждённой локальной операторской сессией отправляет операторскую команду (`approve`, `link` или `GET /api/sync/snapshot`)
- **THEN** Desk выполняет операцию в штатном режиме и возвращает `200`

#### Scenario: Отсутствующая, неподтверждённая или несовместимая идентичность
- **WHEN** неидентифицированный клиент (`unknown`), `connector` или `agent` отправляет операторскую команду (`approve`, `endorse_run`, запись в `confirmed`, `/api/git/merge`, `/api/sync/snapshot`)
- **THEN** Desk отклоняет запрос с `403 Forbidden` и не изменяет состояние

#### Scenario: Агент запрашивает `/api/state`, SSE и недоступный `/api/blobs/{sha256}`
- **WHEN** субъект с ролью `agent` вызывает `GET /api/state`, подключается к `/api/events` и запрашивает `GET /api/blobs/{sha256}` для объекта, связанного с `private`-письмом
- **THEN** `GET /api/state` возвращает `200` без `private`-писем, без производных `private`-утверждений и без сырого `body` публичных `untrusted`-писем; SSE подключается к изолированному топику `events:agent` без событий по `private`-записям; `GET /api/blobs/{sha256}` возвращает `403 Forbidden` даже при известном SHA-256

#### Scenario: Локальный браузерный клиент и локальный MCP продолжают работать
- **WHEN** браузер открывает Desk с `HttpOnly` cookie `ctx_operator_session` (включая `EventSource("/api/events")`), а локальный MCP-клиент обращается к loopback `/mcp`
- **THEN** браузер получает роль `operator`, а `/mcp` без операторского токена работает с ролью `agent` (только публичный `confirmed`-контекст и `sdd_propose_note` в карантин)
