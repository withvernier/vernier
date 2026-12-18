## ADDED Requirements

### Requirement: Разграничение X-CTX-Actor на маршрутах зон и снэпшота
Сервер `ctx-desk` SHALL запрещать актору `agent` (`X-CTX-Actor: agent`) чтение зоны `private`, запись в зону `confirmed` и выгрузку `/api/sync/snapshot`, возвращая HTTP `403 Forbidden`.

#### Scenario: Агент запрашивает private-зону или запись в confirmed
- **WHEN** клиент с заголовком `X-CTX-Actor: agent` вызывает `GET /api/zones?zone=private`, `POST /api/zones` с `zone="confirmed"` или `GET /api/sync/snapshot`
- **THEN** сервер отклоняет запрос со статусом `403 Forbidden` и не раскрывает приватные записи

### Requirement: Подключение AssessRisk и TrajectoryTracker в живой контур
Ответ `GET /api/state` SHALL включать вычисленный профиль риска `risks` для задач и ревью через `AssessRisk`, а `ctx hook` SHALL передавать персистентный `TrajectoryTracker` в `hook.Config`.

#### Scenario: Снимок состояния содержит профили риска и хук сохраняет траекторию
- **WHEN** клиент читает `GET /api/state` по задачам с путями и запускает серию вызовов `ctx hook`
- **THEN** снимок содержит детерминированный `risks`, а `ctx hook` фиксирует диагностику `edit_thrashing` / `denied_loop` между вызовами
