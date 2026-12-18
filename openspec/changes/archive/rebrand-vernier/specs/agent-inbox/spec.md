## ADDED Requirements

### Requirement: Единый CLI Vernier (`vrn` и `vrn agent`) и протокол `X-VRN-*` без legacy-алиасов
Клиент `vrn` SHALL разделять операторские команды верхнего уровня (`setup`, `init`, `doctor`, `status`, `open`, `desk`, `backup`, `worktree`, `pair`, `close`) и непривилегированный интерфейс ИИ-агента `vrn agent`, использовать переменные окружения `VRN_*` (`VRN_PORT`, `VRN_DESK_BIN`, `VRN_DATA_DIR`), каталог данных `~/.vernier` (`~/.vernier-demo`), заголовки `X-VRN-Desk` и `X-VRN-Actor`, хуки `"vernier"` и встроенный навык `skills/vernier/` без legacy-алиасов `vrn` / `X-VRN-*` / `CTX_*`.

#### Scenario: Запросы с устаревшими заголовками `X-VRN-*` отклоняются fail-closed
- **WHEN** клиент обращается к `vrn-desk` с заголовком `X-VRN-Desk: 1` вместо `X-VRN-Desk: 1`
- **THEN** сервер отклоняет запрос с ошибкой доступа fail-closed, а запросы с `X-VRN-Desk: 1` и `X-VRN-Actor` обрабатываются штатно

#### Scenario: Разделение операторского `vrn` и непривилегированного `vrn agent`
- **WHEN** агент пытается вызвать операторскую команду (`pair`, `setup`, `init`, `close`) через `vrn agent` или с заголовком `X-VRN-Actor: agent`
- **THEN** CLI и сервер `vrn-desk` отклоняют вызов с кодом `403` без выполнения мутаций
