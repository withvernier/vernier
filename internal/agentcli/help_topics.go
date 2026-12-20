package agentcli

const usage = `vrn agent [-port 8791] COMMAND
vrn-agent [-port 8791] COMMAND
  inbox [-consumer NAME] [-project NAME] [-task VRN-N [-run ID]] [-summary | -page-size N | -page TOKEN]
  watch [-consumer NAME] [-project NAME] [-task VRN-N [-run ID]] [-timeout 2m]
  ack [-consumer NAME] [-project NAME] [-task VRN-N [-run ID]] -cursor TOKEN
  review REQUEST
  brief [-holder AGENT] [-ready] [-compact]
  doctor [-brownfield]
  worktree audit [-stale-after 72h]
  spec list [-full] | spec show NAME | spec validate [CHANGE] | spec archive SLUG [--dry-run] [--dir DIR] | spec (abstract|overview|read|ls|tree) VIKING_URI
  adr list | adr show ADR-NNNN
  arch trace [-full] [CAPABILITY|COMPONENT|ADR-NNNN|FILE]
  arch check [-erosion] [-max-func-lines N] [-max-file-lines N] [-max-clone-ratio F] [-dir DIR]
  arch bootstrap [-dir DIR] [--write] [--force]
  code (map [DIR] [-budget 8192] | outline PATH | refs SYMBOL [DIR] | impact PATH_OR_SYMBOL... | http [-snapshot FILE] [-base REF]) [-dir ROOT]
  context [VRN-N] [--part R<N>] [--tier auto|l0|l1|l2] [--since CURSOR] [--search QUERY]
  next [-compact] VRN-N
  show [-compact] VRN-N
  thread LETTER
  search QUERY | search (-overview | -read) VIKING_URI
  proposal -rev N -title TEXT -body TEXT [-row TEXT [-path PATH ...] [-check SCENARIO ...] ...]
  ask VRN-N -rev N [-part R1] -title TEXT -body TEXT -option A -option B [-affects VRN-M[=OPTION][:REASON] ...]
  critical VRN-N -rev N -part R2 -change TEXT -body CONSEQUENCES
  progress VRN-N -rev N -body TEXT [-part R1 | -reply LETTER]
  plan VRN-N -rev N -row TEXT [-source ID] [-path PATH ...] [-depends REF ...] [-input VRN-M:R1 ...] [-check SCENARIO ...] [-row TEXT ...] [-spec FILE.md | -change SLUG [-draft DIR]] [-pdf NAME.pdf ...] [-impact R1 ...] [-replace]
  check VRN-N -rev N -check ID (-pass | -fail) [-body TEXT] [-digest SHA256]
  start VRN-N -rev N -part R1 [-holder AGENT]
  check-write VRN-N -run ID -part R1 -path PATH [-path PATH ...]
  test-guard [-base SHA] [-head SHA | -worktree] [-dir PATH]
  evaluate [-ref HEAD] [-dir DIR] [-timeout 2m] [-compare-base [-base REF]] -cmd CMD [-cmd ...]
  stop VRN-N -rev N -run ID [-holder AGENT]
  submit VRN-N -rev N -part R1 -body TEXT [-run ID] [-sha SHA] [-holder AGENT] [-evidence FILE.json|-] [-issue KEY -jira-body TEXT]
  consult VRN-N [-part R1] [-to AGENT] [-rev N -body TEXT [-reply LETTER] [-holder AGENT]]
  handoff show VRN-N -run ID -part R1 -to AGENT [-holder AGENT]
  handoff offer VRN-N -rev N -run ID -part R1 -to AGENT [-holder AGENT] [-body TEXT]
  handoff accept VRN-N -rev N -handoff ID -holder AGENT -accept [-body TEXT]
  handoff decline VRN-N -rev N -handoff ID -holder AGENT [-body TEXT]
  handoff cancel VRN-N -rev N -handoff ID -holder AGENT [-body TEXT]
  wait (-letter N | -request N | --reply-to N) [-timeout 2m]
  merge-checks list [-repo KEY]
  merge-sync [-branch main] [--continue | --abort]
Use -body - to read stdin.`

var passthroughCommandHelp = map[string]string{
	"proposal": `Использование:
  vrn agent proposal -rev N -title TEXT -body TEXT [-row TEXT [-path PATH ...] [-check SCENARIO ...] ...]

Создаёт новое предложение. При указании -row/-path/-check добавляет в текст блок vrn-plan с черновиком плана для отдельного утверждения.

Основные флаги:
  -rev N             Актуальная ревизия снимка из brief (обязательно)
  -title TEXT        Заголовок предложения (обязательно)
  -body TEXT         Текст предложения или "-" для чтения из stdin (обязательно)
  -row TEXT          Описание части предлагаемого плана (повторяемый)
  -path PATH         Разрешённый относительный путь для текущей части (повторяемый, после -row)
  -check SCENARIO    Обязательная проверка сценария для текущей части (повторяемый, после -row)`,

	"plan": `Использование:
  vrn agent plan VRN-N -rev N -row TEXT [флаги]

Предлагает или заменяет план задачи (A2).

Основные флаги:
  -rev N             Актуальная ревизия снимка из brief/show (обязательно)
  -row TEXT          Описание части плана (повторяется для R1, R2, ...)
  -path PATH         Разрешённый путь записи для текущей части (повторяемый;
                     широкие каталоги с "/" возвращают предупреждение warnings)
  -source ID         Идентификатор исходного письма (по умолчанию из задачи)
  -depends REF       Зависимость части (например R1 или VRN-M:R1)
  -input VRN-M:R1    Вход из части другой задачи
  -check SCENARIO    Сценарий проверки части
  -change SLUG       Имя изменения OpenSpec (openspec/changes/<SLUG>)
  -draft DIR         Каталог черновика OpenSpec вне рабочей копии
  -spec FILE.md      Путь к спецификации
  -impact R1         Часть, затронутая обновлением плана
  -replace           Заменить существующий план новой редакцией`,

	"inbox": `Использование:
  vrn agent inbox [-consumer NAME] [-project NAME] [-task VRN-N [-run ID]] [-summary | -page-size N | -page TOKEN]

Возвращает непрочитанные события входящих относительно подтверждённого курсора.

Флаги:
  -consumer NAME     Идентификатор потребителя курсора
  -project NAME      Фильтр по проекту
  -task VRN-N        Фильтр по задаче
  -run ID            Фильтр по запуску (требует -task)
  -summary           Счётчики, последние решения и курсор подтверждения для ack
  -page-size N       Начать чтение снимка страницами от 1 до 100 событий
  -page TOKEN        Продолжить чтение по next_page с теми же флагами подписки
                     Курсор для ack выдаётся на последней странице`,

	"watch": `Использование:
  vrn agent watch [-consumer NAME] [-project NAME] [-task VRN-N [-run ID]] [-timeout 2m]

Ожидает новые события во входящих до истечения тайм-аута.

Флаги:
  -consumer NAME     Идентификатор потребителя курсора
  -project NAME      Фильтр по проекту
  -task VRN-N        Фильтр по задаче
  -run ID            Фильтр по запуску (требует -task)
  -timeout DUR       Максимальное время ожидания (например 2m, 30s)`,

	"ack": `Использование:
  vrn agent ack -cursor TOKEN [-consumer NAME] [-project NAME] [-task VRN-N [-run ID]]

Подтверждает обработку пакета входящих событий по курсору.

Флаги:
  -cursor TOKEN      Токен курсора из inbox/watch (обязательно)
  -consumer NAME     Идентификатор потребителя курсора
  -project NAME      Фильтр по проекту
  -task VRN-N        Фильтр по задаче
  -run ID            Фильтр по запуску (требует -task)`,

	"doctor": `Использование:
  vrn agent doctor [-brownfield]

Read-only диагностика среды, хуков, правил, OpenSpec и доступности vrn-desk.

Флаги:
  -brownfield        Проверить готовность репозитория к brownfield-переходу`,

	"worktree": `Использование:
  vrn agent worktree audit [-stale-after 72h]

Read-only аудит Git worktree без удаления рабочих копий (очистка prune доступна только через vrn worktree prune).

Флаги:
  -stale-after DUR   Порог устаревания worktree (по умолчанию 72h)`,

	"spec": `Использование:
  vrn agent spec list [-full]
  vrn agent spec show NAME
  vrn agent spec validate [CHANGE]
  vrn agent spec archive SLUG [--dry-run] [--dir DIR]
  vrn agent spec (abstract | overview | read | ls | tree) VIKING_URI
  vrn agent spec browse (-abstract | -overview | -read | -ls | -tree) VIKING_URI

Просмотр, валидация и архивация спецификаций OpenSpec, а также локальная навигация по ресурсам viking://resources/git/local-.../ текущего репозитория.

Подкоманды:
  list [-full]       Список спецификаций и активных изменений (компактный по умолчанию)
  show NAME          Показать спецификацию по имени
  validate [CHANGE]  Проверить спецификации и структуру изменения OpenSpec
  archive SLUG       Архивировать завершённое изменение OpenSpec (--dry-run для проверки)
  abstract URI       Краткая сводка L0 по локальному ресурсу viking://
  overview URI       Обзорная структура L1 по локальному ресурсу viking://
  read URI           Полное содержимое L2 локального файла viking://
  ls URI             Список элементов локального каталога viking://
  tree URI           Рекурсивное дерево локального каталога viking://`,

	"adr": `Использование:
  vrn agent adr list
  vrn agent adr show ADR-NNNN

Просмотр реестра архитектурных решений ADR.`,

	"arch": `Использование:
  vrn agent arch trace [-full] [CAPABILITY|COMPONENT|ADR-NNNN|FILE]
  vrn agent arch check [-reflexion [-strict]] [-erosion [-base REF]] [-max-func-lines N] [-max-file-lines N] [-max-clone-ratio F] [-dir DIR]
  vrn agent arch bootstrap [-dir DIR] [--write] [--force]

Трассировка C4-архитектуры (компактная по умолчанию, -full для полных ADR и сценариев) и проверка границ/эрозии кода.

Флаги arch check:
  -reflexion           Сверить фактические зависимости кода (imports, go:embed, HTTP/SSE) с C4-манифестом
  -strict              Завершать -reflexion с ошибкой при наличии divergences
  -erosion             Включить проверку эрозии (Go функции/файлы/дубликаты и размеры файлов TS/TSX)
  -base REF            Базовый Git-коммит для режима ratchet (блокирует только новые и выросшие нарушения)
  -max-func-lines N    Лимит строк на функцию (по умолчанию 120)
  -max-file-lines N    Лимит строк на файл (по умолчанию 600)
  -max-clone-ratio F   Допустимая доля дублирования кода
  -dir DIR             Корневой каталог проверки`,

	"code": `Использование:
  vrn agent code map [DIR] [-budget 8192] [-tests] [-dir ROOT]
  vrn agent code outline PATH [-dir ROOT]
  vrn agent code refs SYMBOL [DIR] [-limit 200] [-dir ROOT]
  vrn agent code impact PATH_OR_SYMBOL... [-dir ROOT]
  vrn agent code http [-snapshot FILE] [-base REF] [-dir ROOT]

Полиглотный AST-анализ кодовой базы (Go, Java 21 / Spring, TS/TSX, Kotlin, Swift, Python, Rust): RepoMap, outline с номерами строк, ссылки и impact (C4, OpenSpec, ADR).`,

	"context": `Использование:
  vrn agent context [VRN-N] [--part R<N>] [--tier auto|l0|l1|l2] [--since CURSOR] [--search QUERY]

Формирует компактный контекстный пакет по проекту или конкретной задаче.

Флаги:
  --part R<N>        Сфокусировать контекст на части плана
  --tier LEVEL       Уровень детализации материалов и usage_specs: auto (по умолчанию), l0 (строго индексный: метаданные и размер без тел материалов и писем), l1, l2
  --since CURSOR     Показать только изменения после курсора
  --search QUERY     Выполнить поиск по контекстным источникам (работает и без VRN-N)`,

	"check": `Использование:
  vrn agent check VRN-N -rev N -check ID (-pass | -fail) [-body TEXT] [-digest SHA256]

Отправляет результат входной проверки задачи.

Флаги:
  -rev N             Актуальная ревизия снимка (обязательно)
  -check ID          Идентификатор входной проверки (обязательно)
  -pass / -fail      Итог проверки (ровно один из флагов)
  -body TEXT         Пояснение результата ("-" для чтения из stdin)
  -digest SHA256     Контрольная сумма проверяемого артефакта`,

	"check-write": `Использование:
  vrn agent check-write VRN-N -run ID -part R1 -path PATH [-path PATH ...]

Проверяет право записи по путям активной части плана перед изменением файлов.

Флаги:
  -run ID            Идентификатор активного запуска (обязательно)
  -part R1           Ключ части плана (обязательно)
  -path PATH         Проверяемый путь относительно корня репозитория (повторяемый)`,

	"test-guard": `Использование:
  vrn agent test-guard [-base SHA] [-head SHA | -worktree] [-dir PATH]

Проверяет изменения тестов на ослабление проверок, удаление ассертов и обход t.Skip.

Флаги:
  -base SHA          Базовый коммит для сравнения
  -head SHA          Целевой коммит для сравнения
  -worktree          Проверить незакоммиченные изменения рабочей копии
  -dir PATH          Каталог репозитория`,

	"evaluate": `Использование:
  vrn agent evaluate [-ref HEAD] [-dir DIR] [-timeout 2m] [-compare-base [-base REF]] -cmd CMD [-cmd ...]
  vrn agent evaluate -base BASE [-ref HEAD] [-dir DIR] [-timeout 2m] -pkg PKG -test TEST [-runner go|bun|junit] [-scenario NAME]

Запускает read-only команды проверки в изолированном detached worktree по tree_sha,
либо (в регрессионном режиме) сравнивает один именованный тест на базе (-base) и результате (-ref).
С флагом -compare-base дополнительно запускает команды -cmd на базовом коммите с кэшированием по (repo, base_sha, cmd)
и заполняет base_exit_code, head_exit_code, preexisting_base_failure без ослабления статуса passed.

Флаги:
  -ref REF           Git-ссылка или SHA проверяемого результата (по умолчанию HEAD)
  -dir DIR           Каталог репозитория
  -timeout DUR       Тайм-аут выполнения проверок (по умолчанию 2m)
  -cmd CMD           Команда проверки (повторяемая), для junit ровно одна команда
  -compare-base      Сравнить код возврата -cmd с базовым коммитом (-base или merge-base) без ослабления passed
  -base REF          Базовая Git-ссылка или SHA (для -compare-base либо для регрессионного режима)
  -pkg PKG           Go-пакет либо путь тестового файла от корня для bun и junit
  -test TEST         Точное имя теста, для bun с группами через пробел, для junit класс#имя из XML (например ValueTest#check())
  -runner NAME       go (по умолчанию), bun или junit. Для junit команда получает VRN_TEST_FILE,
                     VRN_TEST_NAME и должна записать XML в VRN_JUNIT_XML
  -scenario NAME     Имя сценария из -check плана для формирования блока scenario_evidence`,

	"audit": `Использование:
  vrn agent audit [PATH ...]

Локальный аудит безопасности файлов на скрытый Unicode, prompt-injection и утечки секретов.`,

	"consult": `Использование:
  vrn agent consult VRN-N [-part R1] [-to AGENT] [-rev N -body TEXT [-reply LETTER] [-holder AGENT]]

Чтение переписки консультаций или отправка запроса/ответа другому агенту по задаче.

Флаги:
  -part R1           Ключ части плана
  -to AGENT          Адресат консультации
  -rev N             Актуальная ревизия при отправке сообщения
  -body TEXT         Текст сообщения ("-" для stdin)
  -reply LETTER      Номер письма для ответа
  -holder AGENT      Идентификатор отправителя`,

	"handoff": `Использование:
  vrn agent handoff watch VRN-N -run ID -part R1 [-idle 30m] [-timeout 8h]
  vrn agent handoff watch VRN-N -run ID -part R1 -holder A -offer -to B
  vrn agent handoff watch VRN-N -run ID -part R1 -holder B -accept -from A
  vrn agent handoff show VRN-N -run ID -part R1 -to AGENT [-holder AGENT]
  vrn agent handoff offer VRN-N -rev N -run ID -part R1 -to AGENT [-holder AGENT] [-body TEXT]
  vrn agent handoff accept VRN-N -rev N -handoff ID -holder AGENT -accept [-body TEXT]
  vrn agent handoff decline VRN-N -rev N -handoff ID -holder AGENT [-body TEXT]
  vrn agent handoff cancel VRN-N -rev N -handoff ID -holder AGENT [-body TEXT]

watch без роли только сообщает о простое. Отсчёт начинается при запуске команды.
Для передачи оба агента запускают свои команды заранее в одной рабочей копии.
Оба наблюдают весь интервал -idle (от 1m для передачи). Изменения HEAD, файлов
части или публичной переписки сбрасывают таймер. Долгие проверки без правок
тоже выглядят как простой. Учитывайте их длительность при выборе -idle.
Получатель принимает только совпадающее предложение watch. Ручные предложения
не принимаются автоматически. Ctrl+C прекращает наблюдение, но уже отправленное
предложение отменяется отдельно через handoff cancel.`,

	"wait": `Использование:
  vrn agent wait (-letter N | -request N | --reply-to N) [-timeout 2m]

Блокирующее ожидание решения по письму, запросу ревью или ответа в ветке.

Флаги:
  -letter N          Номер письма (предложение, вопрос, критичный запрос)
  -request N         Номер запроса ревью плана или результата
  -reply-to N        Номер письма, на которое ожидается ответ
  -timeout DUR       Максимальное время ожидания (например 2m, 30m)`,

	"merge-checks": `Использование:
  vrn agent merge-checks list [-repo KEY]

Read-only список зарегистрированных имён сценариев проверок A4 и признака wildcard
без раскрытия текстов shell-команд.

Флаги:
  -repo KEY          Необязательный ключ репозитория (по умолчанию активный проект)`,

	"rag": `Использование:
  vrn agent rag sources
  vrn agent rag search <QUERY> [-source KEY] [-authority 1..4] [-limit 8]
  vrn agent rag read <URI> [-toc] [-section TITLE] [-max-bytes 12000]

Read-only доступ агента к локальной базе знаний RAG (источники, гибридный поиск, чтение секций).

Подкоманды:
  sources            Список подключённых источников RAG и статус эмбеддера
  search <QUERY>     Гибридный (PG17 FTS/trgm + vector RRF) поиск по базе знаний
  read <URI>         Чтение оглавления (-toc) или секции документа по rag:// URI`,

	"research": `Использование:
  vrn agent research search <QUERY> [-sources arxiv,openalex] [-limit 5] [-offline] [-refresh]
  vrn agent research fetch <ID> [-offline] [-refresh]

Безопасный read-only канал научного знания (arXiv + OpenAlex) с SSRF-защитой,
двухпроходной IFC-санитизацией (integrity=untrusted, confidentiality=public) и кэшем PG17.

Подкоманды:
  search <QUERY>     Поиск статей в arXiv/OpenAlex или офлайн по PG17 FTS (-offline)
  fetch <ID>         Чтение метаданных статьи по arXiv ID, OpenAlex ID (W...) или DOI`,

	"journal": `Использование:
  vrn agent journal list [-pinned] [-kind KIND] [-date YYYY-MM-DD] [-from YYYY-MM-DD] [-to YYYY-MM-DD] [-limit N]
  vrn agent journal show <ID>
  vrn agent journal search <QUERY> [-pinned] [-kind KIND] [-limit N]

Read-only доступ агента к публичным записям Дневника Координатора.

Подкоманды:
  list               Список записей дневника (опционально -pinned, -kind, -date, -from, -to, -limit)
  show <ID>          Показать одну запись дневника по идентификатору
  search <QUERY>     Полнотекстовый поиск по записям и ссылкам дневника`,

	"artifact": `Использование:
  vrn agent artifact attach -kind KIND -file PATH [-run ID] [-request ID] [-task VRN-N] [-part R1] [-caption TEXT] [-group KEY] [-variant before|after|desktop|mobile] [-dir DIR]

Прикрепить доказательство приёмки (скриншот или лог) к активному запуску или запросу ревью.

Подкоманды:
  attach             Загрузить файл доказательства (PNG/WebP/JPEG <= 2 МиБ, text/plain или application/json <= 256 КиБ)

Виды (-kind):
  screenshot         Скриншот интерфейса (image/png, image/webp, image/jpeg)
  command_log        Лог выполнения команды (text/plain, application/json)
  http_trace         HTTP-трассировка (text/plain, application/json)
  terminal_capture   Вывод терминала/CLI (text/plain, application/json)`,

	"intake": `Использование:
  vrn agent intake list [-status STATUS] [-limit N]
  vrn agent intake show <ID>

Read-only доступ агента к санитизированным публичным IntakeBrief (Контур 1).
Приватные задания (confidentiality=private) сервером не возвращаются.

Подкоманды:
  list               Список публичных заданий intake (опционально -status, -limit)
  show <ID>          Показать одно публичное задание intake и его IntakeBrief`,

	"fleet": `Использование:
  vrn agent fleet status
  vrn agent fleet logs <DISPATCH_ID> [-tail N]

Read-only доступ агента к статусу воркеров координатора и хвосту санитизированных логов.

Подкоманды:
  status             Показать статус флота воркеров, очередь диспатчей и waiting
  logs <ID>          Показать хвост логов диспатча ID (опционально -tail N)`,

	"friction": `Использование:
  vrn agent friction -category CAT -summary TEXT [-severity low|med|high] [-task VRN-N] [-part R1] [-run ID] [-command CMD] [-detail TEXT] [-suggestion TEXT] [-agent NAME]
  vrn agent friction list [-status open|triaged|resolved|wontfix] [-category CAT] [-severity low|med|high] [-task VRN-N] [-limit 20]

Отправить безоценочный отчёт о трении в работе harness/CLI/скилла или просмотреть открытые отчёты.

Категории (-category):
  skill_unclear, cli_ergonomics, hook_false_positive, path_conflict,
  missing_context, slow_tests, env_tooling, spec_ambiguity, none

Правило честности: не выдумывайте проблемы. Если всё прошло гладко, используйте -category none.`,
}
