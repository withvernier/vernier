## ADDED Requirements

### Requirement: Отказоустойчивый поиск с circuit breaker и локальным Okapi BM25 fallback

Компонент viking и поиск в desk SHALL защищать обращения к OpenViking потокобезопасным circuit breaker и при недоступности внешнего индекса переключаться на потокобезопасный локальный Okapi BM25 fallback поверх каталога OpenSpec/ADR с явной пометкой `degraded: true` и диагностикой причины деградации.

#### Scenario: Переключение на локальный BM25 при отключённом OpenViking

- **WHEN** сервер OpenViking недоступен и клиент выполняет поиск через `/api/search` или `sdd_search_context`
- **THEN** поиск возвращает релевантные совпадения из локального каталога OpenSpec/ADR через Okapi BM25 с полями `degraded: true`, `mode: "bm25_fallback"` и понятным пояснением причины деградации

#### Scenario: Circuit breaker размыкает цепь после серии сбоев и восстанавливается через Half-Open

- **WHEN** OpenViking возвращает последовательные ошибки выше порога размыкания, а затем после интервала охлаждения снова становится доступен
- **THEN** во время разомкнутого состояния внешние запросы не выполняются и мгновенно работает BM25 fallback, а после успешного пробного запроса в Half-Open circuit breaker закрывается и возобновляет работу с OpenViking

### Requirement: Валидация URI viking://resources/ против path traversal

Компонент viking SHALL проверять все URI ресурсов `viking://resources/` до и после декодирования percent-encoding и отклонять любые попытки path traversal (`..`, `.`, `%2e`, `%2f`, `\`, NUL, управляющие символы) или выхода за пределы настроенной области `scope`.

#### Scenario: Попытка path traversal в URI ресурса отклоняется

- **WHEN** в валидатор передаётся URI вида `viking://resources/project/../secret` или `viking://resources/project/%2e%2e/secret`
- **THEN** проверка немедленно отклоняет URI с ошибкой без выполнения сетевого или файлового запроса

### Requirement: Provenance-проверка no-write-up перед записью знаний

Компонент viking и инструмент `sdd_propose_note` SHALL применять provenance-проверку no-write-up и отклонять любую запись данных с меткой `untrusted_external`, если отсутствует явное подтверждение `Endorsed`.

#### Scenario: Запись untrusted_external без Endorsed отклоняется

- **WHEN** вызывается запись знания или `sdd_propose_note` с источником `untrusted_external` и `endorsed: false`
- **THEN** операция отклоняется с ошибкой provenance без создания письма или записи в хранилище

#### Scenario: Запись с подтверждением Endorsed принимается как предложение

- **WHEN** вызывается `sdd_propose_note` с подтверждённым `endorsed: true` или доверенным локальным источником
- **THEN** создаётся предложение со статусом ожидания решения человека без автоодобрения и без внешней публикации
