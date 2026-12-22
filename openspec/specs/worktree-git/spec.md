# worktree-git Specification

## Purpose

В рабочем проекте запуск ограничивает изменения согласованными путями, а слияние выполняет уполномоченный человек в режимах `local` (100% обратная совместимость) и `remote` ([ADR-0051](../../../docs/adr/ADR-0051-external-postgresql-and-headless-server-deployment.md), [ADR-0052](../../../docs/adr/ADR-0052-git-account-identity-binding-and-scoped-prpublish.md), [ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md)). Исторические материалы: [проверка записи](../../../docs/specs/write-check.md), [проверка Git](../../../docs/specs/git.md), [слияние из письма](../../../docs/specs/merge-mail.md).

## Requirements

### Requirement: Первичная настройка проекта

Desk SHALL предоставлять настройку проекта только оператору и отделять диагностику и предварительный просмотр от записи файлов согласно [ADR-0030](../../../docs/adr/ADR-0030-guided-onboarding-and-project-bootstrap.md).

#### Scenario: Запрос без прав оператора

- **WHEN** агент или клиент без аутентификации запрашивает состояние или вызывает команды `/api/onboarding/`
- **THEN** Desk возвращает HTTP 403 без изменений домашнего каталога и репозитория
- Test: `internal/desk/orchestration/coordination/onboarding_test.go#TestOnboardingEndpointsRejectAgentAndUnauthenticated`

#### Scenario: Диагностика и предварительный просмотр

- **WHEN** оператор читает `GET /api/onboarding/status` в неподготовленном проекте и запрашивает `init-repo` с `dry_run=true`
- **THEN** Desk сообщает о необходимости настройки и перечисляет будущие файлы и исключения Git. Обе операции оставляют рабочую копию без изменений
- Test: `internal/desk/orchestration/coordination/onboarding_test.go#TestOnboardingStatusReadOnlyNeverMutatesDisk`
- Test: `internal/desk/orchestration/coordination/onboarding_test.go#TestOnboardingInitRepoDryRunLocalOnlyAndTracked`

#### Scenario: Выбор режима инициализации

- **WHEN** оператор применяет `init-repo` в чистой рабочей копии
- **THEN** режим `local_only` сохраняет исходный `.gitignore` и чистый статус Git, а режим `tracked` создаёт файлы OpenSpec, `docs/adr/README.md` и `.gitignore` в новом проекте
- Test: `internal/desk/orchestration/coordination/onboarding_test.go#TestOnboardingInitRepoDryRunLocalOnlyAndTracked`

#### Scenario: Повторная подготовка проекта

- **WHEN** оператор дважды вызывает `POST /api/onboarding/prepare-project` в новом проекте
- **THEN** первый вызов создаёт задачу из трёх частей, второй возвращает тот же идентификатор и ключ с `created=false`
- Test: `internal/desk/orchestration/coordination/onboarding_test.go#TestOnboardingPrepareProjectIdempotentAndDismiss`

### Requirement: Запуск части в рабочей копии

Desk SHALL привязывать запуск к части утверждённого плана, проекту, каталогу Git, рабочей ветке и исходному SHA. Проверка пересечений и регистрация запуска SHALL выполняться в одной транзакции. Каталог в списке путей оканчивается на косую черту, имя файла задаётся целиком.

#### Scenario: Независимые области

- **WHEN** две части используют каталоги reports/csv/ и reports/csv-old/ в разных рабочих копиях на отдельных ветках
- **THEN** обе части получают действующие запуски
- Test: `internal/desk/transaction/writecheck_test.go#TestWriteCheckTwoWorktrees`

#### Scenario: Одновременный запуск двух задач на общих путях

- **WHEN** одна задача занимает reports/, другая запрашивает reports/x.csv в другой копии с той же ревизией
- **THEN** зарегистрирован один запуск, проигравший запрос после обновления ревизии указывает на конфликт с занятой задачей
- Test: `internal/desk/transaction/writecheck_test.go#TestWriteScopeConcurrentStarts`

### Requirement: Разрешение перед записью

Подключённый инструмент SHALL вызвать check-write перед каждой операцией со всеми её путями. Только успешный ответ для текущего запуска, части и ревизии разрешает эту операцию. Проверка не записывает файлы, не меняет ревизию и не блокирует сторонние процессы.

#### Scenario: Независимость при остановке A3

- **WHEN** при действующих запусках для Excel и CSV открывается запрос A3 по Excel, а коллега отвечает на него текстом
- **THEN** запись Excel отклоняется без изменения байтов, CSV сохраняется, для Excel после решения владельца нужна новая проверка
- Test: `internal/desk/transaction/writecheck_test.go#TestWriteCheckTwoWorktrees`

#### Scenario: Нет подтверждения сервера

- **WHEN** ответ сервера не подтверждает текущую операцию или содержит данные другого запуска
- **THEN** клиент завершает проверку с ошибкой без разрешающего вывода
- Test: `cmd/vrn-agent/check_write_test.go#TestCheckWrite`

#### Scenario: Выход за границы рабочей копии

- **WHEN** один из путей переименования выходит из области, содержит переход на родительский каталог или проходит по символической ссылке
- **THEN** операция целиком отклоняется
- Test: `internal/gitcheck/scope_test.go#TestCheckWritePaths`

#### Scenario: Пустая область

- **WHEN** для части нет разрешённых путей и в предъявленном коммите есть изменения относительно начала запуска
- **THEN** Desk отклоняет проверку записи и подачу изменённого дерева
- Test: `internal/desk/transaction/writecheck_test.go#TestWriteScopeSubmissionAndReapproval`

### Requirement: Сверка результата с запуском

Desk SHALL сверять предъявленный полный SHA, проверять достижимость базы запуска и сравнивать деревья обоих коммитов (включая добавления, удаления, изменения и оба имени при переименовании): в режиме `local` сверка выполняется по текущему `HEAD` локального рабочего дерева, а в режиме `remote` (Топология C1, [ADR-0053](../../../docs/adr/ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md)) клиент предварительно отправляет коммит в `refs/vernier/runs/<run_id>` удалённого зеркала, после чего сервер независимо проверяет Git-объекты без обращения к клиентской файловой системе.

#### Scenario: Исправление отклонённого коммита

- **WHEN** в коммите обнаружен посторонний файл и исполнитель исключает его из результата
- **THEN** первый отказ сохраняет запуск, старый SHA не проходит, исправленный HEAD можно предъявить в том же запуске
- Test: `internal/desk/transaction/writecheck_test.go#TestWriteScopeSubmissionAndReapproval`

#### Scenario: Переименование через границу

- **WHEN** разрешено только исходное или только новое имя переименованного файла
- **THEN** сравнение деревьев выявляет второе имя вне разрешённой области независимо от состояния индекса
- Test: `internal/gitcheck/scope_test.go#TestCheckDiffUsesExactTreesAndBothRenamePaths`

### Requirement: Пересечение файлов при сдаче результата

При проверке пересечений с другими результатами Desk SHALL учитывать фактические изменения сдаваемого коммита, включая файлы, которые проект генерирует автоматически.

#### Scenario: Сдаваемый коммит не меняет общий файл

- **WHEN** первый результат меняет `web/openapi.json`, а второй включает этот путь в план, но меняет только отдельный исходный файл
- **THEN** второй `submit` проходит и во время проверки первого результата, и после его приёмки
- Test: `internal/desk/transaction/candidate_test.go#TestCandidateSubmitUsesActualCommitDiff`

#### Scenario: Оба коммита меняют общий файл

- **WHEN** независимые ветки меняют один и тот же генерируемый файл, а первый результат ещё не включён в целевую ветку
- **THEN** и во время проверки первого результата, и после его приёмки Desk отклоняет второй `submit` с HTTP 400, указывает общий путь и сохраняет ревизию проекта
- Test: `internal/desk/transaction/candidate_test.go#TestCandidateSubmitUsesActualCommitDiff`

### Requirement: Локальное и удалённое слияние A4

Почта и Desk SHALL запрашивать отдельное подтверждение уполномоченного человека (`maintainer`/`admin` в `remote`) для слияния (fast-forward или бесконтактное 3-way слияние через `git merge-tree` согласно [ADR-0007](../../../docs/adr/ADR-0007-contactless-merge-and-sync.md)), сверять ревизию проекта/задачи, пару веток, обе вершины и приёмку всей входящей цепочки; в режиме `local` сохраняется блокировка `gofrs/flock` и обновление открытой чистой целевой ветки (`updateCheckout`), а в режиме `remote` глобальный `sync_checkout` на общем `repo.Path` MUST быть отключён, авторство 3-way merge/отката проставляется из проверенного профиля `actor` (`GIT_AUTHOR_NAME`/`GIT_AUTHOR_EMAIL`), а публикация ветки/PR (`prpublish`) использует repo-scoped учётную запись (GitHub App / GitLab Project Token / Gitea App) через эфемерный `GIT_ASKPASS` без `SSH_AUTH_SOCK` согласно [ADR-0051](../../../docs/adr/ADR-0051-external-postgresql-and-headless-server-deployment.md) и [ADR-0052](../../../docs/adr/ADR-0052-git-account-identity-binding-and-scoped-prpublish.md); при конфликте расхождения ветка синхронизируется через `request_sync` и `merge-sync`, а сама приёмка оставляет задачу в состоянии `merge_due`.

#### Scenario: Общее слияние двух задач

- **WHEN** разработчик подтверждает слияние цепочки из двух принятых коммитов на свободную целевую ветку
- **THEN** перемещается целевая ссылка, активная рабочая копия, индекс, незакоммиченные правки и исходная ветка сохраняются
- Test: `internal/desk/orchestration/integration/merge_test.go#TestMergeAcceptedChain`

#### Scenario: Пропущен промежуточный коммит

- **WHEN** между двумя принятыми коммитами оказался коммит без приёмки
- **THEN** Desk отклоняет слияние без изменения Git и решений
- Test: `internal/desk/orchestration/integration/merge_test.go#TestMergeRejectsUnreviewedChanges`

#### Scenario: Бесконтактное 3-way слияние разошедшихся веток

- **WHEN** целевая ветка ушла вперёд без конфликтов с принятой веткой задачи и разработчик подтверждает слияние в Почте
- **THEN** `gitcheck` строит двухродительский коммит через `git merge-tree`, обновляет ссылку и подтверждает A0 для обоих принятых SHA
- Test: `internal/desk/orchestration/integration/merge_test.go#TestMergeThreeWayDivergedAndL0Proof`

#### Scenario: Обновление открытой чистой целевой ветки и блокировка грязного дерева

- **WHEN** целевая ветка открыта в зарегистрированном каталоге проекта: при чистом рабочем дереве слияние разрешается с `updateCheckout`, а при незакоммиченных отслеживаемых правках или в режиме простого fast-forward без `updateCheckout` слияние блокируется
- **THEN** чистое открытое дерево обновляется без потери неотслеживаемых файлов, а грязное дерево или прямой fast-forward на занятую ветку отклоняются без изменения Git
- Test: `internal/desk/orchestration/integration/checkout_merge_test.go#TestCheckoutMergeRequiresCurrentModeAndCleanTarget`
- Test: `internal/gitcheck/fastforward_test.go#TestFastForwardRejectsOccupiedTarget`

#### Scenario: Синхронизация при конфликте через merge-sync

- **WHEN** ветка задачи расходится с целевой веткой и агент выполняет `vrn agent merge-sync` в рабочем worktree
- **THEN** чистое расхождение вливается автоматически, а при конфликте сохраняются маркеры с поддержкой `--continue` и `--abort` до слияния в Почте
- Test: `cmd/vrn-agent/merge_sync_test.go#TestMergeSyncCleanDiverged`
- Test: `cmd/vrn-agent/merge_sync_test.go#TestMergeSyncConflictMarkersAndContinue`
- Test: `internal/desk/orchestration/integration/checkout_merge_test.go#TestMergeOpenTargetAfterSync`

### Requirement: Подтверждение факта слияния A0

Desk SHALL независимо проверить достижимость каждого принятого SHA из локальной целевой ветки и сохранить проверенную вершину для каждой актуальной подачи.

#### Scenario: Разработчик слил изменения вне Почты

- **WHEN** целевая ветка теперь содержит часть принятых SHA
- **THEN** при очередной сверке закрываются только подтверждённые задачи, остальные принятые версии ждут включения
- Test: `internal/desk/orchestration/integration/gitwatch_test.go#TestWatchGit`

#### Scenario: Сбой после изменения ссылки

- **WHEN** Git уже передвинул целевую ветку, а запись факта в PostgreSQL завершилась ошибкой
- **THEN** повторная сверка восстанавливает подтверждение без повторного слияния
- Test: `internal/desk/orchestration/integration/merge_test.go#TestMergeRecoversProof`

### Requirement: Проверка итогового дерева до слияния

CTX SHALL проверять совместимость итогового дерева при трёхстороннем слиянии до обновления целевой ветки. Отсутствие конфликта Git не подтверждает прохождение тестов.

#### Scenario: Несовместимые изменения
- **WHEN** две ветки меняют разные файлы и вместе ломают тест
- **THEN** целевая ветка остаётся на месте и виден результат проверки
- Test: `internal/desk/orchestration/integration/merge_checks_test.go#TestMergeRejectsIncompatibleGreenBranches`

#### Scenario: Новая вершина
- **WHEN** источник или цель изменились за время проверки
- **THEN** старый кандидат не применяется, требуется новый расчёт
- Test: `internal/gitcheck/integration_candidate_test.go#TestIntegrationRejectsMismatch`

#### Scenario: Успех
- **WHEN** подтверждены итоговое дерево и набор проверок, обе вершины актуальны
- **THEN** слияние доступно по решению L4 без ручного переноса файлов
- Test: `internal/desk/orchestration/integration/merge_test.go#TestMergeThreeWayDivergedAndL0Proof`

### Requirement: Выполнять долгую проверку слияния независимо от HTTP-соединения

Почта SHALL сохранять команду слияния до фоновой проверки, показывать её состояние при обрыве связи и исключать автоматический повтор записи Git.

#### Scenario: Долгая проверка
- **WHEN** соединение закрыто после регистрации команды
- **THEN** повторный запрос состояния доступен по тому же идентификатору без повторного слияния
- Test: `internal/desk/orchestration/integration/merge_background_scenarios_test.go#TestBackgroundMergeDisconnect`

#### Scenario: Перезапуск
- **WHEN** команда прервана до записи ответа
- **THEN** Почта сообщает о необходимости сверки и не повторяет запись Git
- Test: `internal/desk/orchestration/integration/merge_background_scenarios_test.go#TestBackgroundMergeRestart`

#### Scenario: Публикация
- **WHEN** при проверке изменились исходные данные
- **THEN** изменение целевой ветки запрещено
- Test: `internal/desk/orchestration/integration/merge_background_scenarios_test.go#TestBackgroundMergeStale`

### Requirement: Блокировка побочных эффектов в worktree при IFC taint и защита периметра

При активной метке IFC taint сервер Desk и хуки worktree SHALL блокировать `check-write`, подачу результата и передачу запуска ошибкой `ErrTaintBlocked` (HTTP 403) до явного подтверждения оператором, работать fail-closed при потере связи в worktree и запрещать чтение или изменение `operator.token`, `connector.token` и файлов периметра harness.

#### Scenario: Запрет check-write и побочных эффектов при taint до явного endorse

- **WHEN** запуск имеет активный IFC taint и агент запрашивает `check-write` или побочное действие в worktree
- **THEN** сервер отклоняет запрос с `ErrTaintBlocked` (HTTP 403) и сохраняет блокировку при попытках `stop`/`start`/`handoff` до `endorse_run`
- Test: `internal/desk/transaction/taint_test.go#TestTaintPropagationStopStartHandoffAndSideEffects`
- Test: `internal/desk/transaction/taint_test.go#TestTaintBlockedMapsTo403AndNotProblem`

#### Scenario: Fail-closed охрана worktree и защита операторских и коннекторных токенов

- **WHEN** в рабочем worktree недоступен `/api/hook/binding` либо команда агента обращается к `operator.token`, `connector.token` или конфигурации хуков
- **THEN** `pre_tool` блокирует операцию fail-closed без допуска к файловой системе и защищённым файлам периметра
- Test: `internal/agentcli/hook_test.go#TestHookPreToolShellTaintPolicyAndFailClosedInWorktree`
- Test: `internal/hook/policy_test.go#TestPreToolHarnessPerimeterDenied`
- Test: `internal/hook/secrets_test.go#TestCheckSensitivePath`

### Requirement: Локальные Git-хуки (pre-commit, pre-push), 7 событий хуков и периметр .git/hooks

Операторский `vrn init --git-hooks` (`internal/agentcli/ops/init.go`) и обработчик `vrn hook` SHALL идемпотентно устанавливать управляемые блоки `# BEGIN vernier managed hook` с разрешением бинарника через `command -v vrn` (с фоллбеком на `./bin/vrn`) в `.git/hooks/pre-commit` и `.git/hooks/pre-push` поверх 7 событий хуков (`session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`, `pre_commit`, `pre_push`), блокировать в `pre_commit` прямой коммит в `main`/`master` без `VRN_ALLOW_DIRECT_MAIN=1` и утечку секретов в staged diff, а также проверять `openspec.CheckReflexion` в `pre_push` и `Stop-gate` (`DefaultArchCheck`), разрешая в `pre_push` публикацию тегов `refs/tags/v*`, не-main веток и безопасного интерактивного операторского fast-forward push в `main`/`master`, но блокируя агентский/CI/non-TTY push в `main`/`master`, force/non-FF push и удаление защищённой ветки (без `VRN_ALLOW_DIRECT_MAIN=1`) согласно [ADR-0017](../../../docs/adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md).

#### Scenario: Идемпотентная установка Git-хуков, pre_commit и политика pre_push (теги, операторский FF, блокировка агентов и non-FF)

- **WHEN** оператор выполняет `vrn init --git-hooks` поверх существующих Git-хуков, а затем выполняются `pre_commit`, `pre_push` (для тегов `refs/tags/v*`, feature-веток, интерактивного операторского FF push, агентского/non-TTY push и force/delete push) или `DefaultArchCheck`
- **THEN** пользовательские команды в хуках сохраняются без дублирования управляемого блока, `pre_commit` блокирует прямой коммит в `main` и утечку секретов, `pre_push` запускает `Reflexion`, разрешает теги и безопасный интерактивный операторский FF push в `main`, но блокирует агентский/CI/non-TTY/non-FF/delete push в `main`/`master`
- Test: `internal/agentcli/init_test.go#TestInitGitHooksInstallerIdempotentAndPreservesExisting`
- Test: `internal/agentcli/hook_test.go#TestHookGitPreCommitAndPrePush`
- Test: `internal/agentcli/hook_worktree_test.go#TestHookGitPrePushPlainTextStdinAndRemoteMainGuard`
- Test: `internal/agentcli/hook_worktree_test.go#TestHookGitPrePushTagsAndOperatorFFMainPolicy`
- Test: `internal/hook/stopgate_test.go#TestDefaultArchCheckRunsReflexion`

### Requirement: Обход first-parent коммитов целевой ветки и журнал слияний harness_merge_log

Библиотека `gitcheck` SHALL предоставлять детерминированный обход `WalkFirstParentCommits` по `--first-parent` между прошлым и новым `HEAD` целевой ветки (обрабатывая пустой диапазон, линейную историю, 3-way merge и non-fast-forward), а сервер `vrn-desk` SHALL фиксировать собственные fast-forward и 3-way слияния в `harness_merge_log`, исключая ложные внеполосные срабатывания на штатные слияния харнесса.

#### Scenario: Обход WalkFirstParentCommits и нулевые ложные срабатывания через harness_merge_log

- **WHEN** `WalkFirstParentCommits` обходит пустой, линейный, 3-way merge или non-fast-forward диапазон, а Desk выполняет штатное FF или 3-way слияние с записью в `harness_merge_log`
- **THEN** обход возвращает точный список коммитов и изменённых файлов с флагом `NonFastForward` при переписывании истории, а внеполосный наблюдатель не создаёт ложных OOB-сигналов для слияний, зарегистрированных в `harness_merge_log`
- Test: `internal/gitcheck/commits_test.go#TestWalkFirstParentCommitsEmptyAndSameRange`
- Test: `internal/gitcheck/commits_test.go#TestWalkFirstParentCommitsNormalRange`
- Test: `internal/gitcheck/commits_test.go#TestWalkFirstParentCommitsThreeWayMerge`
- Test: `internal/gitcheck/commits_test.go#TestWalkFirstParentCommitsNonFastForward`
- Test: `internal/desk/orchestration/integration/oob_git_test.go#TestOOBHarnessFFAndThreeWayMergeZeroFalsePositives`

### Requirement: Двухверсионная регрессионная проверка именованного Go-теста

Изолированный оценщик `eval` и команда `vrn agent evaluate -regression` SHALL поддерживать opt-in двухверсионную регрессионную проверку именованного Go-теста (провал теста на базовом коммите и прохождение на целевом `HEAD`), отклонять недоказательные исходы (пропуск, ошибка сборки, прохождение на базе) и сохранять исходный репозиторий и ссылки Git неизменными даже при отмене или сбое.

#### Scenario: Подтверждение исправления на двух версиях, отклонение ложных исходов и сохранность Git

- **WHEN** `evaluate -regression` запускает новый или обновлённый Go-тест на базе и целевом `HEAD`, встречает недоказательный исход либо прерывается отменой/ошибкой
- **THEN** подтверждённый переход `fail → pass` формирует структурированное `ScenarioEvidence`, недоказательные исходы отклоняются, а рабочее дерево и ссылки Git остаются нетронутыми
- Test: `internal/eval/regression_test.go#TestEvaluateRegressionNewTestConfirmsFix`
- Test: `internal/agentcli/eval_test.go#TestAgentCLIEvaluateRegressionConfirmedAndScenarioEvidence`
- Test: `internal/eval/regression_cases_test.go#TestEvaluateRegressionRejectsNonProofOutcomes`
- Test: `internal/agentcli/eval_test.go#TestAgentCLIEvaluateRegressionFailuresAndValidation`
- Test: `internal/eval/regression_test.go#TestEvaluateRegressionCancelAndErrorPreserveRepoAndRefs`
- Test: `internal/agentcli/eval_test.go#TestAgentCLIEvaluateReadOnlySuccess`

### Requirement: Повторное использование общей проверки проекта для подтверждённых сценариев

Desk SHALL допускать opt-in повторное использование результата общей проверки слияния проекта для подтверждённых сценариев при совпадении политики, команд проверки и версий входных зависимостей, строго отклоняя незакрытые подтверждения и инвалидируя кэш при изменении политики, команд или провале проверки.

#### Scenario: Повторное использование общей проверки, смена политики и проверка версий входов

- **WHEN** проект включает повторное использование общей проверки слияния, часть имеет неподтверждённые сценарии, меняется команда политики либо обновляется версия входной зависимости
- **THEN** подтверждённая общая проверка переиспользуется только при полном совпадении всех условий, а отсутствие подтверждений, изменение политики или расхождение версий входов требуют повторного прогона
- Test: `internal/desk/orchestration/integration/merge_verified_test.go#TestVerifiedProjectMerge`
- Test: `internal/desk/orchestration/integration/merge_verified_test.go#TestVerifiedMergePolicy`
- Test: `internal/desk/orchestration/integration/merge_verified_test.go#TestVerifiedMergeInputs`

### Requirement: Штатная остановка и классификация прерванной фоновой проверки слияния

Desk SHALL дожидаться завершения активной фоновой проверки слияния при штатной остановке (`Close`) с отклонением новых запусков и SHALL отличать прерванную/отменённую проверку от провала тестов.

#### Scenario: Завершение фоновой проверки перед остановкой и статус прерванной проверки

- **WHEN** сервер получает сигнал штатной остановки во время фоновой проверки слияния либо команда проверки прерывается до завершения
- **THEN** активная проверка корректно завершается перед закрытием, а прерывание классифицируется отдельно от падения тестов
- Test: `internal/desk/orchestration/integration/merge_background_scenarios_test.go#TestBackgroundMergeDrainsBeforeClose`
- Test: `internal/desk/orchestration/integration/merge_checks_test.go#TestMergeInterruptedCheck`

### Requirement: Безопасный bootstrap git worktree add в PreToolUse на ветке main

Хук `PreToolUse` на несвязанной защищённой ветке `main`/`master` SHALL разрешать безопасный bootstrap `git worktree add` строго внутри каталога `.worktrees/` репозитория, одновременно блокируя выход пути за `.worktrees/` и любые прямые правки или коммиты в `main`.

#### Scenario: Разрешение bootstrap worktree внутри .worktrees/ и блокировка выхода наружу

- **WHEN** агент на несвязанной ветке `main` выполняет `git worktree add -b feat/... .worktrees/... HEAD`, пытается указать путь `../escape` или редактировать файл напрямую
- **THEN** создание worktree внутри `.worktrees/` разрешено, а выход за `.worktrees/` и прямые мутации отклоняются fail-closed
- Test: `internal/agentcli/hook_test.go#TestHookPreToolFailClosedOnUnboundMain`

### Requirement: Проверка переноса и изоляции учебных проектов

Учебный контур `experiments/project-identity` SHALL воспроизводимо проверять перенос каталога проекта, откат и защиту от подмены привязки между локальными проектами.

#### Scenario: Перенос каталога с откатом и блокировка подмены привязки

- **WHEN** учебный проект переносится в другой каталог с откатом либо выполняется попытка подмены привязки другого проекта
- **THEN** постоянный идентификатор сохраняется при переносе и откате, а подмена привязки отклоняется
- Test: `experiments/project-identity/registry_test.go#TestRelocationAndRollback`
- Test: `experiments/project-identity/registry_test.go#TestBindingSubstitution`

### Requirement: Декларативная подготовка изолированных проверок

Evaluator SHALL применять только разрешенный профиль worktree.bootstrap_cmd из зафиксированной политики проекта в пределах таймаута проверки.

#### Scenario: Общая подготовка регрессии
- **WHEN** регрессионная проверка сравнивает BASE и HEAD
- **THEN** обе копии используют один профиль BASE, каждая получает отдельный каталог зависимостей
- Test: `internal/eval/bootstrap_test.go#TestBootstrapRegression`

#### Scenario: Невозможная подготовка
- **WHEN** подготовка прервана, профиль неизвестен или каталог назначения уже занят
- **THEN** проверка останавливается без подтверждения регрессии и без изменения исходного дерева
- Test: `internal/eval/bootstrap_test.go#TestBootstrapFailures`

#### Scenario: Совместимость обычного прогона
- **WHEN** в политике нет настройки подготовки
- **THEN** обычная проверка сохраняет прежний механизм доступа к зависимостям web
- Test: `internal/eval/bootstrap_test.go#TestBootstrapEvaluation`
- Test: `internal/eval/evaluator_test.go#TestEvaluateReusesSharedWebNodeModulesCleanly`

### Requirement: Задачная проверка ревизии при слиянии (merge_rev_check)

Desk SHALL проверять актуальность одиночного и пакетного слияния по ревизии участвующих задач (`updated_rev <= input.Rev`) в сочетании с живой сверкой веток и SHA Git (`merge_rev_check.go`), исключая ложные HTTP 409 при сдвиге глобального `desk_meta.rev` несвязанными задачами и отклоняя устаревшую ревизию самой целевой задачи или сдвиг `TargetHead`.

#### Scenario: Несвязанный сдвиг глобального rev допускается, а мутация целевой задачи или TargetHead отклоняется

- **WHEN** между чтением снимка и командой одиночного или пакетного слияния другая задача увеличивает глобальный `desk_meta.rev`, либо изменяется сама целевая задача (`updated_rev > input.Rev`) или `TargetHead`
- **THEN** слияние проходит при неизменных целевых задачах и Git-пинах, а при мутации участвующей задачи, превышении текущего глобального `rev` или сдвиге `TargetHead` отклоняется с HTTP 409
- Test: `internal/desk/orchestration/integration/merge_checks_test.go#TestMergeAllowsUnrelatedGlobalRevBumpAndRejectsTargetMutations`
- Test: `internal/desk/orchestration/integration/merge_batch_test.go#TestMergeBatchAllowsUnrelatedGlobalRevBumpAndRejectsTargetMutations`

### Requirement: Полиглотная загрузка SourceTreeFS и AST Test-Guard для Java и Swift

Компонент `gitcheck` SHALL загружать в `SourceTreeFS` содержимое исходных файлов всех языков из `internal/langast` и build-маркеров (`pom.xml`, `build.gradle`, `build.gradle.kts`, `settings.gradle*`, `pyproject.toml`, `Cargo.toml`, `Package.swift`), исключая артефактные каталоги (`build`, `target`, `.gradle`, `out`, `generated-sources`, `.venv`, `__pycache__`), а `test-guard` MUST проверять Java (`*Test.java`, `*Tests.java`, `*IT.java`, `*ArchTest.java`) и Swift (`*Tests.swift`) на удаление тестов, `@Disabled`/`@Ignore`/`XCTSkip` и ослабление ассертов JUnit 5, AssertJ, Mockito, MockMvc и ArchUnit.

#### Scenario: Защита Java JUnit 5 и ArchUnit тестов от ослабления в AST test-guard

- **WHEN** коммит в ветке агента удаляет метод `@Test`/`@ArchTest`, добавляет `@Disabled`/`@Ignore` или сокращает количество проверок `assertThat`/`assertEquals`/`verify`/`.check` в Java-тесте
- **THEN** `vrn agent test-guard` фиксирует нарушение (`test_deleted`, `test_skipped` или `assertions_reduced`) и требует явного A3-обоснования
- Test: `internal/gitcheck/testguard_java_test.go#TestAnalyzeTestPair_JavaJUnit5AndNested`
- Test: `internal/gitcheck/testguard_java_test.go#TestAnalyzeTestPair_JavaArchUnit`
- Test: `internal/gitcheck/testguard_java_test.go#TestRepositoryCheckTestWeakening_JavaAndSwift`

### Requirement: Анти-читинг анализ production-диффа в test-guard и непустое исполнение Go/JUnit в facts_v1

Компоненты `gitcheck` (`internal/gitcheck/testguard/prod_diff.go`) и `eval` (`internal/eval/go_test_events.go`, `internal/eval/regression_junit.go`) SHALL выявлять анти-читинг нарушения в добавленных строках production-кода (вызовы `os.Exit`/`process.exit`/`System.exit` в библиотечном коде и проверки тестового окружения/фреймворков с уровнем `block`, а также дословное совпадение условных литералов со строками тестов с уровнем `warn`) и фиксировать факты реального исполнения тестов Go и JUnit XML в `facts_v1`, отклоняя пустой или полностью пропущенный прогон без выполненных кейсов.

#### Scenario: Обнаружение exit-вызовов, проверок тестового окружения и совпадения литералов в production-диффе

- **WHEN** `AnalyzeProdDiff` или `CheckTestWeakening` анализирует добавленные строки в production-файлах Go, JS/TS, Python или Java с вызовами `exit`, импортами/переменными тестовых раннеров либо условными литералами, совпадающими с тестом
- **THEN** библиотечные вызовы `exit` и проверки тестового окружения блокируются (`block`), точки входа CLI (`cmd/`, `main.go`) не дают ложных срабатываний, а совпадение длинных условных литералов с тестами фиксируется предупреждением `warn`
- Test: `internal/gitcheck/testguard/prod_diff_test.go#TestProdDiffExitCalls`
- Test: `internal/gitcheck/testguard/prod_diff_test.go#TestProdDiffTestEnvAndImports`
- Test: `internal/gitcheck/testguard/prod_diff_test.go#TestProdDiffLiteralOverlap`
- Test: `internal/gitcheck/testguard/prod_diff_test.go#TestCheckTestWeakeningAndWorktreeProdDiff`

#### Scenario: Заполнение facts_v1 и отклонение пустого или полностью пропущенного прогона Go и JUnit XML

- **WHEN** `Evaluator` разбирает поток `go test -json` или отчёт JUnit XML (включая нулевое число исполненных тестов или все тесты со статусом `skipped`)
- **THEN** структура `facts_v1` фиксирует точные счётчики пройденных, проваленных и пропущенных кейсов, а пустой или полностью пропущенный тестовый прогон не принимается как подтверждение без нарушения обычных не-тестовых команд
- Test: `internal/eval/go_test_events_test.go#TestGoTestEventsFactsAndTruncation`
- Test: `internal/eval/go_test_events_test.go#TestEvaluatePopulatesFactsV1AndPreservesNonTestCommands`
- Test: `internal/eval/regression_junit_test.go#TestParseJUnitRegressionEmptyAndSkippedAttr`
- Test: `internal/eval/regression_junit_test.go#TestParseJUnitFactsAndValidation`
- Test: `internal/eval/regression_junit_test.go#TestEvaluateJUnitStdoutCommands`

### Requirement: Защита postmaster.pid от PID-recycling (local), долговечная запись и внешний PostgreSQL 17 (remote)

В режиме `local` (100% обратная совместимость) компонент `desk` SHALL проверять три независимых признака перед удалением stale `postmaster.pid` (`proc_pidpath`/`/proc/<pid>/exe`, совпадение `start epoch` с допуском `±2s` и отсутствие отвечающего Unix-сокета `.s.PGSQL.<port>`), выставлять `wal_sync_method = fsync_writethrough` в `postgresql.conf` на `darwin` и записывать критичные файлы (`postgresql.conf`, `desk.v1`, `operator.token`, `connector.token`, конфиги координатора, манифесты бэкапов и состояние мигратора) через `WriteFileDurable` (`F_FULLFSYNC`/`fsync` временного файла, `os.Rename` и `fsync` родительского каталога). В режиме `remote` с заданным `DATABASE_URL` ([ADR-0051](../../../docs/adr/ADR-0051-external-postgresql-and-headless-server-deployment.md)) локальный `pgops`, `postmaster.pid`, файловый `desk.lock` и встроенный `BackupScheduler` MUST отключаться в пользу внешнего PostgreSQL 17 с TLS, слоты `Evaluator` размещаются на дисковом `VRN_TMPDIR` без общего mutable symlink `node_modules`, а очистка stale worktree/веток и блокировок выполняется без зависимости от `lsof`/`ps lstart`.

#### Scenario: Безопасное удаление stale postmaster.pid при переиспользованном PID не-postgres процесса

- **WHEN** `desk.Open()` обнаруживает `postmaster.pid` с PID, который занят посторонним процессом ОС (путь исполняемого файла не `postgres` и `start epoch` не совпадает), а Unix-сокет `.s.PGSQL.<port>` не отвечает
- **THEN** `pg_pidguard` удаляет stale `postmaster.pid` и успешно запускает локальный PostgreSQL 17 с `wal_sync_method = fsync_writethrough` на `darwin`
- Test: `internal/desk/pgops/db_crash_recovery_test.go#TestCleanupStalePostgresLocksCases`
- Test: `internal/desk/pgops/fsutil_durable_test.go#TestWriteFileDurableWritesAtomicallyWithPermAndSync`
- Test: `internal/desk/orchestration/coordination/fsutil_durable_test.go#TestSyncPostgresRuntimeConfEnsuresDarwinWalSyncMethod`

#### Scenario: Fail-closed отказ при обнаружении живого процесса postgres того же поколения

- **WHEN** `postmaster.pid` указывает на живой процесс `postgres` с совпадающим `start epoch` либо отвечающий Unix-сокет `.s.PGSQL.<port>`
- **THEN** `desk.Open()` MUST не удалять `postmaster.pid` и завершать запуск с явной ошибкой занятого каталога данных
- Test: `internal/desk/pgops/db_crash_recovery_test.go#TestCleanupStalePostgresLocksCases`
- Test: `internal/desk/pg_cleanup_test.go#TestPGCleanupRejectsUnprovenOwnership`

### Requirement: Единый startup reconcile в desk.Open() до старта HTTP/SSE и строгий порядок App.Close()

Компонент `desk` SHALL выполнять единый синхронный startup reconcile внутри `desk.Open()` до приёма HTTP/SSE соединений: сначала завершать живые PGID прошлого поколения (`SIGTERM` → `3s` → `SIGKILL` с проверкой `process_started_at`) до освобождения `work_run`, затем очищать stale `.git/*.lock` и `.git/worktrees/*/index.lock` при отсутствии живого процесса `git`, затем переводить зависшие записи `coordinator_dispatch`, `coordinator_turn`, `coordinator_intake_job` и `desk_commands` в терминальный статус. При остановке `serve()` и `App.Close()` MUST завершать HTTP-сервер, фоновые наблюдатели, координатор, раннеры и SSE-брокер строго до вызова `a.db.Close()` и `pg_ctl stop`.

#### Scenario: Завершение сиротского PGID и очистка stale index.lock до освобождения work_run

- **WHEN** после `SIGKILL` процесса `vrn-desk` в БД остаются активные `coordinator_dispatch` с живым дочерним PGID, незакрытый `work_run`, `coordinator_turn` в статусе `running` и stale `.git/worktrees/coord-vrn-1/index.lock`
- **THEN** `desk.Open()` сначала завершает дочерний PGID прошлого поколения, затем удаляет stale `index.lock`, освобождает `work_run`, переводит `coordinator_dispatch` и `coordinator_turn` в статус с `interrupted_by_restart = true` и только после этого открывает HTTP/SSE
- Test: `internal/desk/orchestration/coordination/fsutil_durable_test.go#TestTerminateOrphanPGIDAndBreakerSyncFromDB`
- Test: `internal/desk/pgops/db_crash_recovery_scenarios_test.go#TestCleanOrphanedWorktreeIndexLocks`
- Test: `internal/desk/orchestration/coordination/fsutil_durable_test.go#TestChiefRetryMarksTurn1FailedPersistsIntakeWatermarkAndReconcilesCommands`

#### Scenario: Завершение фоновых горутин до закрытия пула БД при SIGTERM

- **WHEN** `vrn-desk` получает `SIGTERM` при активных SSE-подписчиках, `WatchGit` и работающем воркере координатора
- **THEN** сервер завершает HTTP-запросы, `WatchGit`, координатор, раннеры и SSE-брокер до закрытия `a.db` и остановки PostgreSQL, не допуская ошибок записи в закрытый пул
- Test: `internal/desk/orchestration/coordination/fsutil_durable_test.go#TestAppCloseStopsCoordinatorBeforeDBCloseAndFallbackBeforeBreaker`

### Requirement: Фильтрация проверок слияния по путям (paths-scoped mergepolicy)

Компоненты `merge` (`internal/desk/mergepolicy`) и `desk-orchestration` SHALL разбирать `paths`-scoped glob-правила (отклоняя пустые, абсолютные и содержащие `..` шаблоны), фильтровать проверки A4 по списку изменённых файлов из `DiffStats` (fail-closed при пустом списке файлов) и изолировать кэш подтверждений между разными областями путей.

#### Scenario: Разбор paths-scoped правил, фильтрация по DiffStats и изоляция кэша подтверждений

- **WHEN** `mergepolicy.Parse` загружает допустимые или небезопасные шаблоны `paths`, а планировщик A4 строит набор проверок для веток, меняющих разные подкаталоги
- **THEN** небезопасные шаблоны отклоняют политику целиком, запускаются только совпадающие с изменёнными путями проверки и общие правила без `paths`, пустой список файлов активирует проверку fail-closed, а кэш подтверждений не переиспользуется между несовпадающими областями
- Test: `internal/desk/mergepolicy/parse_test.go#TestParsePathsScopedChecks`
- Test: `internal/desk/mergepolicy/parse_test.go#TestParseRejectsInvalidPaths`
- Test: `internal/desk/mergepolicy/parse_test.go#TestCheckMatchesPaths`
- Test: `internal/desk/merge/suite_test.go#TestBuildIntegrationSuitePathsFiltering`
- Test: `internal/desk/merge/suite_test.go#TestBuildIntegrationSuiteProofCacheNoFalseHitAcrossPaths`
- Test: `internal/desk/orchestration/integration/merge_checks_test.go#TestMergePathsScopedChecks`

### Requirement: Клиентский опрос фонового слияния background: true через GET /api/commands/{id}

Компонент `ui-api` SHALL передавать `background: true` при запуске A4-слияния и опрашивать `GET /api/commands/{id}` до терминального состояния (`succeeded`, `failed`, `uncertain`) с отслеживанием статуса по каждой задаче без блокировки остальных, остановкой опроса по `AbortSignal` и обратной совместимостью с синхронным ответом `200`.

#### Scenario: Фоновый опрос команды слияния, изоляция задач, AbortSignal и синхронная совместимость

- **WHEN** клиент запускает фоновое слияние `background: true`, получает `running`/`queued` до `succeeded`/`failed`/`uncertain`, отменяет опрос по `AbortSignal`, параллельно работает с другой задачей либо получает синхронный ответ `200`
- **THEN** опрос завершается с фактическим исходом или честной ошибкой сервера, дублирующий клик по той же задаче блокируется без блокировки других задач, `AbortSignal` чисто останавливает опрос, а синхронный ответ `200` не порождает лишних запросов
- Test: `web/src/api/desk/commands.test.ts#sends background: true, polls GET /api/commands/{id} from running to succeeded, and resolves`
- Test: `web/src/api/desk/commands.test.ts#propagates honest server error when GET /api/commands/{id} reports failed or uncertain`
- Test: `web/src/api/desk/commands.test.ts#tracks per-task merging state without blocking other tasks and prevents duplicate merges`
- Test: `web/src/api/desk/commands.test.ts#stops background command polling cleanly when AbortSignal fires`
- Test: `web/src/api/desk/commands.test.ts#preserves backward compatibility for synchronous 200 merge response without command_id`

### Requirement: Линейный многокоммитный диапазон Pair со скоупированным покрытием и повторной проверкой перед слиянием

Компоненты `gitcheck`, `desk-transaction` и `desk-orchestration` SHALL принимать линейную цепочку из одного или нескольких коммитов Pair (`base_sha..tip_sha`) одним проверенным результатом с проверкой области путей и защищённых зон на каждом коммите до приёмки, сохранять неизменяемый снимок диапазона (`base_sha`, `tip_sha`, `tree_sha`, `commits`) в `pair_result_range`, покрывать промежуточные коммиты строго в пределах своего кандидата при автослиянии и слиянии из Почты (включая бесконтактное 3-way слияние при сдвиге целевой ветки), повторно проверять полноту истории, `tree_sha` и линейность цепочки перед слиянием, блокировать все коммиты возвращённого диапазона и сохранять строгий покоммитный режим для результатов без `pair_range`.

#### Scenario: Проверка линейного диапазона Pair до приёмки и неизменяемое сохранение pair_result_range

- **WHEN** разработчик завершает одиночный или многокоммитный Pair-запуск с линейными коммитами в разрешённых путях либо предъявляет ветку с выходом промежуточного коммита за область путей, защищённой зоной A3, merge-коммитом, чужим коммитом, подменённой историей или конфликтом с целевой веткой
- **THEN** корректный диапазон сохраняется в append-only таблице `pair_result_range` и проецируется в `state.sql`/`state_summary.sql` только для Pair-результатов, а любое нарушение промежуточного коммита или истории останавливает приёмку или эскалирует A3 до слияния
- Test: `internal/gitcheck/pair_range_test.go#TestInspectPairRangeSingleAndMultiCommitLinear`
- Test: `internal/gitcheck/pair_range_test.go#TestInspectPairRangeRejectsIntermediateOutOfScopeAndRetainsTouchedPaths`
- Test: `internal/gitcheck/pair_range_test.go#TestInspectPairRangeRejectsEmptyMergeRewriteAndShallow`
- Test: `internal/desk/transaction/pair_range_test.go#TestPairSingleAndMultiCommitRangeProjectionAndImmutability`
- Test: `internal/desk/transaction/pair_range_test.go#TestPairFinishRejectsTamperedHistoryMergeForeignAndIntermediateScope`
- Test: `internal/desk/transaction/pair_range_test.go#TestPairFinishProtectedZoneIntermediateA3AndMainShift`

#### Scenario: Автослияние, слияние из Почты и 3-way слияние многокоммитного Pair при сдвиге main

- **WHEN** принятый одиночный или многокоммитный Pair (3-6 коммитов) сливается автоматически или через Почту, включая неконфликтный и конфликтный сдвиг целевой ветки `main`
- **THEN** линейный диапазон проходит автослияние и слияние из Почты (fast-forward и 3-way при чистом сдвиге `main`) с подтверждением A0, а конфликт с `main` блокирует слияние без изменения целевой ветки
- Test: `internal/gitcheck/pair_merge_range_test.go#TestIntegrationsPairRangeMainShiftThreeWayAndConflict`
- Test: `internal/desk/orchestration/integration/pair_merge_range_test.go#TestPairMultiCommitAutoMergeAndMailMerge`
- Test: `internal/desk/orchestration/integration/pair_merge_range_test.go#TestPairRangeMainShiftThreeWayMergeAndConflict`

#### Scenario: Скоупированное покрытие промежуточных SHA, отказ при подмене или возврате и строгий режим без pair_range

- **WHEN** другая задача ссылается на промежуточный SHA принятого Pair, либо перед слиянием подменены история, `tree_sha`, обнаружен merge-коммит, shallow-история или возвращён Pair-результат, либо сливается старый многокоммитный результат без `pair_range`
- **THEN** промежуточный SHA не считается принятым для другой задачи, все коммиты возвращённого Pair остаются заблокированы, подмена или неполная история останавливают слияние с понятной причиной, а результат без `pair_range` по-прежнему требует подтверждённой приёмки каждого коммита
- Test: `internal/gitcheck/pair_merge_range_test.go#TestIntegrationsPairRangeScopedCoverageAndLegacyStrictMode`
- Test: `internal/gitcheck/pair_merge_range_test.go#TestIntegrationsPairRangeRejectsTamperedTreeHistoryMergeBlockedAndShallow`
- Test: `internal/desk/orchestration/integration/pair_merge_range_test.go#TestPairRangeScopedIsolationBlockedAndLegacyStrict`

### Requirement: Diff-scoped AST-мутационный гейт в read-only Evaluator (ADR-0036)

Компоненты `eval` (`internal/eval/mutation.go`, `internal/eval/evaluator.go`) и `agent` (`vrn agent evaluate -mutate`, `-mutate-base`, `-mutate-max`, `-mutate-min-score`) SHALL генерировать до `MaxMutants` (по умолчанию `16`) детерминированных Go AST-мутантов (`rel_op`, `bool_op`, `bool_lit`, `boundary`) строго на добавленных и изменённых строках продакшен-файлов диффа (исключая `*_test.go`, `*.pb.go`, `*.sql.go`, `const` и сгенерированный код), возвращать `MutationSummary` в `Report.Mutation`, переводить `Passed` в `false` при `MinMutationScore > 0` и `mutation_score < MinMutationScore`, и восстанавливать слот до `dirty_after_eval == false` согласно [ADR-0036](../../../docs/adr/ADR-0036-diff-scoped-mutation-gate.md).

#### Scenario: Дифф-мутация Go AST, проверка порога mutation_score и сохранение dirty_after_eval == false

- **WHEN** `Evaluator` или `vrn agent evaluate -mutate` запускается на Go-диффе с сильными тестами, слабыми тестами при `-mutate-min-score 0.8`, падающей базой либо нулём применимых мутантов
- **THEN** сильные тесты убивают мутантов (`mutation_score == 1.0`), слабые тесты ниже порога переводят `Passed` в `false`, падающая база пропускает мутации, ноль мутантов даёт `mutation_score == 1.0`, а инвариант `dirty_after_eval == false` соблюдается во всех случаях
- Test: `internal/eval/mutation_test.go#TestExtractGoMutantsDiffScoped`
- Test: `internal/eval/mutation_test.go#TestParseUnifiedDiffAddedLinesFiltering`
- Test: `internal/eval/mutation_test.go#TestEvaluateMutateStrongTests`
- Test: `internal/eval/mutation_test.go#TestEvaluateMutateWeakTests`
- Test: `internal/eval/mutation_test.go#TestEvaluateMutateSkippedAndZeroMutants`
- Test: `internal/eval/mutation_test.go#TestClassifyMutantFailureAndValidation`
- Test: `internal/agentcli/eval_test.go#TestAgentCLIEvaluateMutate`

### Requirement: Спекулятивная бинарная бисекция батча и Batch-Level Risk Diagnostics (ADR-0038)

Компонент `merge` (`internal/desk/merge/bisect.go`, `internal/desk/merge/batch.go`) SHALL изолировать падающих кандидатов батча через `BisectBatch` за `O(log N)` проб с немедленным продвижением зелёных половин в `Passed`, обнаружением конфликтов взаимодействия `InteractionConflict` в `Sequential` и соблюдением отмены контекста и `MaxProbes`, а также SHALL рассчитывать риск батча `EvaluateBatchRisk`/`AssessBatchRisk` и детерминированно разбивать очередь на порядкосохраняющие подбатчи `PartitionSafeBatches`/`SelectSafeBatches` по `MaxBatchRisk`, `MaxBatchFiles` и `MaxBatchSize` без дробления одиночного кандидата согласно [ADR-0038](../../../docs/adr/ADR-0038-speculative-batch-bisection-and-blrd.md).

#### Scenario: Бинарная бисекция падающего батча за O(log N) проб и выявление InteractionConflict

- **WHEN** `BisectBatch` получает батч из `8` или `16` кандидатов с одним или двумя виновниками, конфликт взаимодействия двух зелёных половин либо отмену контекста и предел `MaxProbes`
- **THEN** одиночный виновник выделяется за `<= 7` проб для `N=8` (`<= 9` для `N=16`) с продвижением здоровых половин в `Passed`, конфликт половин выставляет `InteractionConflict == true` и помещает обе половины в `Sequential` без потери кандидатов, а отмена или лимит проб останавливают бисекцию с ошибкой
- Test: `internal/desk/merge/bisect_test.go#TestBisectBatchSingleCulpritOfEight`
- Test: `internal/desk/merge/bisect_test.go#TestBisectBatchLogarithmicScalingSixteen`
- Test: `internal/desk/merge/bisect_test.go#TestBisectBatchTwoCulpritsInDifferentHalves`
- Test: `internal/desk/merge/bisect_test.go#TestBisectBatchInteractionConflict`
- Test: `internal/desk/merge/bisect_test.go#TestBisectBatchContextCancellationAndLimits`

#### Scenario: Расчёт риска BLRD и разбиение на безопасные подбатчи с сохранением порядка

- **WHEN** `EvaluateBatchRisk`/`AssessBatchRisk` и `PartitionSafeBatches`/`SelectSafeBatches` обрабатывают батчи с путями критичных зон, межплановыми пересечениями и одиночным крупным кандидатом
- **THEN** профиль BLRD точно подсчитывает файлы, пакеты, критичные зоны и `RiskLevel`, очередь детерминированно делится на подбатчи в пределах `MaxBatchRisk`/`MaxBatchFiles`/`MaxBatchSize` с сохранением исходного порядка, а одиночный крупный кандидат не дробится и помечается `ExceedsLimit == true`
- Test: `internal/desk/merge/bisect_test.go#TestEvaluateBatchRiskBLRD`
- Test: `internal/desk/merge/bisect_test.go#TestPartitionSafeBatches`
- Test: `internal/desk/merge/batch_test.go#TestAssessBatchRisk`
- Test: `internal/desk/merge/batch_test.go#TestSelectSafeBatches`

### Requirement: Опциональный адаптер структурного 3-way слияния mergiraf с fail-safe откатом (ADR-0041)

Компонент `gitcheck` (`internal/gitcheck/merge/structural.go`, `internal/gitcheck/merge/threeway.go`) SHALL предоставлять опциональный адаптер `StructuralMerger` (`mergiraf`) с обнаружением `DetectMergiraf`, фильтром 12 поддерживаемых расширений, таймаутом `DefaultStructuralMergeTimeout` (`5s`), проверкой отсутствия маркеров конфликта (`<<<<<<<`, `=======`, `>>>>>>>`) и непустого вывода, и прозрачным fail-safe откатом на стандартный конфликт `git merge-tree` без изменения ссылок, индекса и рабочего дерева согласно [ADR-0041](../../../docs/adr/ADR-0041-structural-threeway-merge-mergiraf.md).

#### Scenario: Обнаружение mergiraf, фильтрация расширений, таймаут и fail-closed отклонение маркеров конфликта

- **WHEN** `StructuralMerger.TryResolveFile` вызывается для поддерживаемого или неподдерживаемого расширения, отключённого или отсутствующего бинарника, конфликта (`exit 1`), таймаута, кода ошибки (`exit 2`) либо вывода с маркерами конфликта или пустого файла при `exit 0`
- **THEN** успешный прогон сохраняет расширение файла и возвращает `Resolved == true`, а любой отказ возвращает `Resolved == false` и `err == nil` с явной причиной `FallbackReason` (`disabled`, `unavailable`, `unsupported_ext`, `conflict`, `timeout`, `invalid_output`, `error`)
- Test: `internal/gitcheck/merge/structural_test.go#TestSupportsStructuralMerge`
- Test: `internal/gitcheck/merge/structural_test.go#TestStructuralMergerDisabledAndNil`
- Test: `internal/gitcheck/merge/structural_test.go#TestStructuralMergerUnavailableBinary`
- Test: `internal/gitcheck/merge/structural_test.go#TestStructuralMergerUnsupportedExtension`
- Test: `internal/gitcheck/merge/structural_test.go#TestStructuralMergerMockSuccessPreservesExtensionAndArgs`
- Test: `internal/gitcheck/merge/structural_test.go#TestStructuralMergerMockConflictExit1`
- Test: `internal/gitcheck/merge/structural_test.go#TestStructuralMergerRejectsInvalidOutputFailClosed`
- Test: `internal/gitcheck/merge/structural_test.go#TestStructuralMergerMockTimeoutAndExitError`
- Test: `internal/gitcheck/merge/structural_test.go#TestDetectMergiraf`

#### Scenario: Бесконтактное разрешение конфликта и атомарный откат в WriteMergeTreeWithStructural

- **WHEN** `WriteMergeTreeWithStructural` сталкивается с конфликтом `git merge-tree` на всех поддерживаемых файлах, частичным разрешением одного из двух файлов, маркерами конфликта на `exit 0`, delete/modify конфликтом либо чистым 3-way слиянием
- **THEN** полное разрешение формирует валидный `treeOID` во временном индексе без изменения веток и checkout, частичное разрешение, маркеры и delete/modify откатываются к ошибке конфликта `git merge-tree`, а чистое слияние не запускает `mergiraf`
- Test: `internal/gitcheck/merge/structural_test.go#TestWriteMergeTreeWithStructuralResolvesConflictContactlessly`
- Test: `internal/gitcheck/merge/structural_test.go#TestWriteMergeTreeWithStructuralFallsBackFailClosed`

### Requirement: Frozen holdout и canary проверки с fail-closed защитой ProtectedPaths (ADR-0044)

Компонент `merge` (`internal/desk/mergepolicy/parse.go`, `internal/desk/mergepolicy/holdout.go`) SHALL поддерживать опциональные поля `holdout`, `canary` и `protected_paths` в `mergepolicy.Check` (JSON и YAML со строгой валидацией шаблонов путей), безусловно включать все holdout и canary проверки в `Check.MatchesPaths` и `SelectChecksWithHoldouts` независимо от фильтра `paths` и возвращать нарушения `HoldoutViolation` через `ValidateHoldoutIntegrity`/`ValidateNamedHoldoutIntegrity` при любом пересечении диффа с `ProtectedPaths` для fail-closed блокировки подмены тестов на A4 согласно [ADR-0044](../../../docs/adr/ADR-0044-openspec-invariants-and-holdout-checks.md).

#### Scenario: Разбор holdout/canary правил и безусловный отбор в SelectChecksWithHoldouts

- **WHEN** `mergepolicy.Parse` разбирает валидные и невалидные конфигурации `holdout`/`canary`/`protected_paths`, а `SelectChecksWithHoldouts` отбирает проверки для узкого диффа
- **THEN** валидные правила проходят JSON/YAML round-trip, небезопасные `protected_paths` отклоняются, а все `holdout`/`canary` проверки включаются безусловно без дублей и с сохранением порядка независимо от `paths`
- Test: `internal/desk/mergepolicy/holdout_test.go#TestParseHoldoutAndCanaryChecks`
- Test: `internal/desk/mergepolicy/holdout_test.go#TestCheckYAMLRoundTripWithHoldoutFields`
- Test: `internal/desk/mergepolicy/holdout_test.go#TestParseRejectsInvalidHoldoutConfig`
- Test: `internal/desk/mergepolicy/holdout_test.go#TestIsAlwaysRunCheckAndMatchesPaths`
- Test: `internal/desk/mergepolicy/holdout_test.go#TestSelectChecksWithHoldouts`

#### Scenario: Fail-closed обнаружение модификации ProtectedPaths в ValidateHoldoutIntegrity

- **WHEN** `ValidateHoldoutIntegrity` и `ValidateNamedHoldoutIntegrity` проверяют дифф, затрагивающий файл или glob из `ProtectedPaths` holdout или canary проверки
- **THEN** валидатор возвращает структурированные записи `HoldoutViolation` с типом (`holdout`/`canary`), именем проверки, нарушенным путём и шаблоном, а непересекающиеся диффы возвращают пустой список нарушений
- Test: `internal/desk/mergepolicy/holdout_test.go#TestValidateHoldoutIntegrity`

## Invariants

### Invariant: INV-015 Инвариант probe(Passed) == true при бинарной бисекции батча BisectBatch
- Property: После завершения `BisectBatch` объединённый набор продвинутых кандидатов `Passed` гарантированно удовлетворяет `probe(Passed) == true`, а конфликтующие пары переводятся в `Sequential` без потери кандидатов.
- Test: `internal/desk/merge/bisect_test.go#TestBisectBatchCombinedPassedVerification`
- Test: `internal/desk/merge/bisect_test.go#TestBisectBatchInteractionConflict`

### Invariant: INV-016 Безусловный запуск holdout/canary проверок и fail-closed защита ProtectedPaths при слиянии
- Property: Все проверки с признаком `holdout` или `canary` безусловно включаются в набор слияния независимо от фильтра `paths`, а любое изменение пути из `ProtectedPaths` в диффе кандидата fail-closed порождает `HoldoutViolation` и блокирует слияние.
- Test: `internal/desk/mergepolicy/holdout_test.go#TestSelectChecksWithHoldouts`
- Test: `internal/desk/mergepolicy/holdout_test.go#TestValidateHoldoutIntegrity`
