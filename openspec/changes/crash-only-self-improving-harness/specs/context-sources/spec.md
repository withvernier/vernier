# context-sources Delta Specification (crash-only-self-improving-harness)

## ADDED Requirements

### Requirement: Карантинный канал научного знания к arXiv и OpenAlex с защитой от SSRF, DNS-rebinding, редиректов, XXE и DoS

На этапе реализации C3 система SHALL изолировать исходящие запросы к научным API в C4-компоненте `research` (`desk -> research -> security`, `research -> scholarly-apis`), разрешая исключительно `https://export.arxiv.org` и `https://api.openalex.org` на порту `443`, проверяя целевой IP в `net.Dialer.Control` против loopback/RFC1918/link-local/ULA/multicast, запрещая HTTP-редиректы, разбирая arXiv Atom XML со `Strict = true` и пустой таблицей `Entity`, ограничивая размер ответа `<= 2 MiB` и применяя token-bucket rate limiter и `per-page <= 25` для OpenAlex.

#### Scenario: Блокировка SSRF, DNS-rebinding и HTTP-редиректа вне allowlist

- **WHEN** запрос к `research` пытается обратиться к домену вне `{export.arxiv.org, api.openalex.org}`, либо DNS резолвится в `127.0.0.1`/`169.254.169.254`/`10.0.0.1`, либо удалённый сервер возвращает `302 Found`
- **THEN** `ssrf_guard` немедленно прерывает соединение до передачи данных и возвращает детерминированную ошибку нарушения сетевой политики

#### Scenario: Защита от XXE и превышения лимита размера ответа arXiv/OpenAlex

- **WHEN** ответ arXiv содержит декларацию внешней XML-сущности (`<!ENTITY ...>`) либо тело ответа превышает `2 MiB`
- **THEN** парсер отклоняет документ без разрешения внешних сущностей и без неограниченного чтения в память

### Requirement: Двухпроходная санитизация 2D IFC, PG17 FTS offline-кэш, эфемерные ходы Шефа и Citation Grounding Gate

Компоненты `research` и `desk` SHALL маркировать все загруженные метаданные статей метками `integrity = 'untrusted'` и `confidentiality = 'public'`, выполнять двухпроходную санитизацию через `security.AuditText` (при записи в кэш `research_paper` миграции 024 и при сборке контекста), усекать `abstract` до `<= 1200` рун, индексировать записи через PG17 FTS (`search_tsv` + GIN) для офлайн-поиска, выполнять синтез в эфемерном ходе Шефа без инструментов записи и без доступа к `zone = 'private'` и проверять каждую научную ссылку через Citation Grounding Gate.

#### Scenario: Двухпроходная санитизация prompt-injection и усечение abstract <= 1200

- **WHEN** аннотация статьи из arXiv имеет длину 2400 рун и содержит скрытый bidi-символ и строку prompt-injection
- **THEN** `security.AuditText` фиксирует находки в `audit_findings`, нейтрализует опасный текст, усекает `abstract` до `<= 1200` рун и повторно проверяет текст при выдаче в эфемерный ход Шефа

#### Scenario: Отклонение галлюцинированной ссылки в Citation Grounding Gate

- **WHEN** результат эфемерного хода Шефа или карточка ссылается на `arxiv_id` или `doi`, отсутствующие в таблице `research_paper`
- **THEN** Citation Grounding Gate отклоняет неподтверждённую цитату и не допускает её публикацию как верифицированного основания
