# Архитектура защиты shell-команд в PreToolUse (`internal/hook/`)

## Контекст кодовой базы

Базовая ветка `main` (`6a89fd6`) не содержит каталога `internal/hook/`. Задача создаёт самодостаточный пакет `internal/hook/` без внешних зависимостей (только стандартная библиотека Go), который реализует разбор shell-команд, детекцию секретов и защищённых контрактных путей, а также движок политики `PreToolUse`.

Выбранные имена типов (`Phase`, `ShellCommand`, `Redirection`, `SecretMatch`, `PolicyInput`, `PolicyDecision`, `EvaluatePreToolPolicy`) изолированы от протокольных адаптеров жизненного цикла хуков, что исключает конфликты при параллельном развитии пакета `internal/hook/`.

## Архитектура Go-модулей

### 1. Токенизатор и unwrapper (`internal/hook/shell_tokenize.go`)

- **Структуры данных**:
  - `Redirection`: `Op` (`>`, `>>`, `>|`, `<>`, `1>`, `2>`, `&>`, `&>>`, `<`, `<<`, `<<<`), `Target` (сырой и нормализованный путь), `Writes bool`.
  - `ShellCommand`: `Raw string`, `EnvAssigns []string`, `Args []string`, `Redirections []Redirection`, `HasSubshell bool`, `UnwrappedFrom []string`.
- **Токенизация (`TokenizeShell(raw string) ([]ShellCommand, error)`)**:
  - Однопроходный конечный автомат без `regexp` для разбора слов:
    - одинарные кавычки `'...'` (буквальный текст без экранирования);
    - двойные кавычки `"..."` (поддержка `\"`, `\\`, `\$`, `` \` ``, фиксация подстановок `$(...)` и `` `...` ``);
    - ANSI-C кавычки `$'...'` (декодирование `\xHH`, `\uHHHH`, `\0NNN`, `\n`, `\t`, `\\`, `\'` для защиты от hex/octal-обфускации имён вроде `$'\x2eenv'`);
    - экранирование обратным слэшем `\` вне кавычек (например, `.\env` -> `.env`);
    - склейка смежных сегментов одного слова (например, `".e""nv"`, `'.'env`, `cat .""env` -> `.env`).
  - Разбиение на отдельные команды по операторам `|`, `&&`, `||`, `;`, `&`, `\n`.
  - Извлечение редиректов до, между и после аргументов команды; любой редирект вывода (`>`, `>>`, `>|`, `<>`, `1>`, `2>`, `&>`, `&>>`) помечается `Writes = true`, если цель не `/dev/null`.
  - Обнаружение подстановок команд `$(...)` и `` `...` ``: внутренний фрагмент рекурсивно токенизируется и включается в общий список команд, чтобы скрытый `$(cat .env)` или `` `sed -i ...` `` никогда не прошёл мимо проверки.
  - Fail-closed ошибки разбора: незакрытые кавычки, незакрытые `$(...)` / `` `...` ``, пустой ввод с подозрительными конструкциями, превышение лимита глубины рекурсии (16 уровней).
- **Разворачивание обёрток (`UnwrapCommand(cmd ShellCommand) ([]ShellCommand, error)`)**:
  - Снимает префиксные присваивания `KEY=VALUE` (одновременно проверяя значения на ссылки на секреты, если нужно).
  - Циклически (до 16 шагов, при превышении — fail-closed ошибка) снимает известные обёртки:
    - `env`: пропускает `-i`, `--ignore-environment`, `-0`, `--null`, `-v`, `-u NAME`, `-C DIR`, `--`, `KEY=VAL`; при `-S STR` / `--split-string=STR` повторно токенизирует `STR` и объединяет с оставшимися аргументами (например, `env -S "cat .env"` -> `cat .env`);
    - `sudo`: пропускает булевы флаги (`-A`, `-b`, `-E`, `-H`, `-k`, `-K`, `-n`, `-P`, `-S`, `-v`) и флаги со значением (`-u`, `-g`, `-C`, `-h`, `-p`, `-r`, `-t`, `-T`, `-U`), поддерживает `--`;
    - `command`: пропускает `-p`, `-v`, `-V`, `--`;
    - `nohup`: пропускает `--`;
    - `nice`: пропускает `-n N` и `-N` (например, `nice -n 10 cat .env`);
    - `time`: пропускает `-p`, `-l`, `-v`, `--`;
    - `timeout`: пропускает флаги (`-s`, `-k`, `--signal`, `--kill-after`, `--foreground`, `--preserve-status`) и позиционный аргумент длительности;
    - `stdbuf`: пропускает `-i`, `-o`, `-e` и их аргументы;
    - `sh`, `bash`, `zsh`, `dash` с `-c` / `-lc`: рекурсивно вызывает `TokenizeShell` и `UnwrapCommand` для строки скрипта; если передан скрипт без `-c` или интерактивный/неразбираемый вызов — помечается как не read-only (fail-closed в `spec`/`review`).
  - Разворачивание `xargs`: если команда `xargs`, извлекается целевая команда после флагов `xargs` и дополнительно проверяется сама целевая команда.

### 2. Детектор секретов и защищённых путей (`internal/hook/secrets.go`)

- **Нормализация и деобфускация (`NormalizeTokenPath(raw string) string`)**:
  - После токенизатора кавычки, экранирование и ANSI-C последовательности уже раскрыты.
  - Очищает `./`, повторяющиеся `/`, вычисляет базовое имя и нормализованный относительный путь (`path.Clean`), сохраняя исходный токен для проверки `..` и абсолютных путей (`~/.ssh/id_rsa`, `/etc/shadow`).
  - Проверяет части аргументов вида `--file=.env`, `if=.env`, `-f.env` (разделение по `=` и коротким флагам).
- **Чувствительные файлы (`CheckSensitivePath(token string) (SecretMatch, bool)`)**:
  - `.env` и `.env.*` (исключения только для явных шаблонов `.env.example`, `.env.sample`, `.env.template`, если они не содержат `secret`/`prod`/`local`).
  - Ключи и сертификаты: `*.key`, `*.pem`, `*.p12`, `*.pfx`, `*.jks`, `*.keystore`, `id_rsa`, `id_rsa.*`, `id_ed25519`, `id_ed25519.*`, `id_ecdsa`, `id_dsa`, `*.ppk`.
  - Конфиги с учётными данными: `.netrc`, `.npmrc`, `.pypirc`, `.pgpass`, `.docker/config.json`, `.aws/credentials`, `.kube/config`, `credentials.json`, `service-account*.json`, `*secret*.json`, `*secret*.yaml`, `*secret*.yml`, `*.secret`.
  - Glob-маски, способные захватить секреты (например, `.env*`, `*.key`, `*.pem`, `.e?v`, `.e[n]v`, `id_*`), также отклоняются как попытка обхода чтения секретов.
- **Защищённые контрактные пути (`IsProtectedContractPath(relPath string) bool`)**:
  - Префиксы `openspec/` (включая `openspec/architecture.yaml`, `openspec/specs/`, `openspec/changes/`) и `docs/adr/`.
  - При проверке учитываются пути с `./`, `..` (например, `cmd/../openspec/architecture.yaml` -> `openspec/architecture.yaml`) и регистр на case-insensitive ФС (через `strings.ToLower`).

### 3. Движок политики `PreToolUse` (`internal/hook/policy.go`)

- **Интерфейс**:
  - `Phase`: `PhaseSpec = "spec"`, `PhaseReview = "review"`, `PhaseImplement = "implement"`.
  - `PolicyInput`: `Phase Phase`, `Command string`, `WorkDir string`, `AllowedPaths []string`.
  - `PolicyDecision`: `Allowed bool`, `Rule string`, `Reason string`.
  - `EvaluatePreToolPolicy(in PolicyInput) PolicyDecision`.
- **Инварианты оценки**:
  1. **Fail-closed по фазе и синтаксису**: неизвестная фаза, пустая/неразбираемая команда, ошибка `TokenizeShell`/`UnwrapCommand`, динамическое имя команды (`$CMD`, `${CMD}`) или команды-обходы (`eval`, `exec`, `source`, `.`) немедленно отклоняются.
  2. **Безусловный запрет чтения секретов во ВСЕХ фазах (`spec`, `review`, `implement`)**: каждый аргумент и каждый входной/выходной редирект каждой развёрнутой подкоманды проверяется через `CheckSensitivePath`. В том числе блокируются `cat .env`, `env -S cat .env`, `sudo head ".e""nv"`, `command tail $'\x2eenv'`, `nohup cat server.key`, `grep KEY .env`, `cat < .env`.
  3. **Классификация read-only команд (`isReadOnlyCommand(cmd ShellCommand) (bool, string)`)**:
     - `ctx-agent` (имена `ctx-agent`, `./bin/ctx-agent`, `bin/ctx-agent`, абсолютный путь с базовым именем `ctx-agent`, а также `ctx` / `./bin/ctx` с первым аргументом `agent`).
     - `git`: строгий allowlist read-only подкоманд (`status`, `diff`, `log`, `show`, `rev-parse`, `ls-files`, `ls-tree`, `merge-base`, `cat-file`, `describe`, `shortlog`, `blame`, `grep`, `worktree list`, `branch` без `-d`/`-D`/`-m`/`-M`/`-c`/`-C`/`-f`/`--delete`/`--move`/`--copy`, `tag` только с `-l`/`--list` или без создания/удаления, `remote` без аргументов или с `-v`/`show`/`get-url`). Запрещаются `-c` с ключами исполнения (`core.fsmonitor`, `core.pager`, `diff.external`, `core.sshCommand`, `alias.*`) и флаг `--output=` в `git diff`.
     - `go`: только `test`, `vet`, `list`, `doc`, `version`, `env` (при `go test` запрещаются `-exec` и `-o` для записи бинарника).
     - Утилиты чтения: `ls`, `pwd`, `cat`, `head`, `tail`, `wc`, `grep`, `rg`, `stat`, `file`, `which`, `dirname`, `basename`, `realpath`, `readlink`, `sort` (без `-o`), `uniq`, `cut`, `tr`, `jq`, `diff`, `cmp`, `tree`, `echo`, `printf`, `true`, `false`, `test`, `[`, `find` (строго без `-exec`, `-execdir`, `-ok`, `-okdir`, `-delete`, `-fprint`, `-fls`), `sed` (строго без `-i`/`--in-place`, без записи `w` и без исполнения `e`).
     - Любые редиректы вывода (`Writes == true`), интерпретаторы (`python`, `python3`, `node`, `perl`, `ruby`, `php`, `lua`), `tee`, `mv`, `cp`, `rm`, `touch`, `mkdir`, `chmod`, `chown`, `ln`, `dd`, `patch`, `curl`, `wget` и любые команды вне allowlist считаются **НЕ read-only**.
  4. **Правила фаз `spec` и `review`**:
     - Каждая развёрнутая подкоманда (включая элементы конвейера и `$(...)`) обязана пройти `isReadOnlyCommand`. Если хотя бы одна подкоманда мутирующая или неизвестная — fail-closed отказ (`rule: "phase_read_only"`).
  5. **Правила фазы `implement`**:
     - Запрет чтения секретов действует безусловно (`rule: "secret_read_denied"`).
     - Из мутирующих команд извлекаются целевые пути записи: цели редиректов вывода, аргументы `tee`, `sed -i`, `rm`, `mv` (оба пути — источник и назначение), `cp` (назначение), `touch`, `mkdir`, `chmod`, `chown`, `ln`, `truncate`, `git checkout/restore/apply/rm`.
     - Если целевой путь относится к защищённым контрактным путям (`openspec/`, `docs/adr/`, `openspec/architecture.yaml`) и НЕ входит в `in.AllowedPaths` — fail-closed отказ (`rule: "protected_contract_path"`).
     - Если `len(in.AllowedPaths) > 0`, то любой целевой путь мутации вне `in.AllowedPaths` (или обход через `..`/абсолютный путь вне `WorkDir`) отклоняется (`rule: "write_scope_denied"`).
     - При невозможности определить целевые пути мутации для опасных команд (`python3 -c`, `node -e`, `sh -c` с записью), если активна строгая область `AllowedPaths` и в теле команды упоминаются защищённые пути (`openspec/`, `docs/adr/`, `architecture.yaml`) или секреты — команда отклоняется fail-closed.

## Краевые случаи

- Склейка кавычек и экранирование: `cat ".e""nv"`, `cat '.'env`, `cat .\\env`, `cat $'\x2e\x65\x6e\x76'`, `cat ./.env`, `cat dir/../.env` — все приводятся к `.env` и блокируются.
- Многослойные обёртки: `sudo -u root env -i -S "nohup nice -n 5 time command cat .env"` — разворачиваются до `cat .env` и блокируются.
- Составные конвейеры и подстановки: `git status && sed -i 's/a/b/' foo.go`, `echo $(cat .env)`, `git log | tee out.txt` — проверяется каждая подкоманда; отказ по одной блокирует всю строку.
- Различие флагов `sed`: `sed -n '1,10p' main.go` в `spec`/`review` — read-only (разрешён), `sed -i '' 's/a/b/' main.go` и `sed -i.bak 's/a/b/' main.go` — мутация (отказ).
- Перенаправление в `/dev/null` (`go test ./... 2>/dev/null` или `2>&1`) — не считается записью файла, разрешено в `spec`/`review`.
- Конкурентная безопасность: все структуры правил неизменяемы после инициализации, что гарантирует отсутствие гонок при `go test -race ./internal/hook/...`.

## План проверки

1. Юнит-тесты `internal/hook/shell_tokenize_test.go`: кавычки (`'`, `"`, `$'...'`), экранирование, склейка фрагментов, редиректы, конвейеры, `$(...)`, все обёртки (`env`, `env -S`, `sudo`, `command`, `nohup`, `nice`, `time`, `timeout`, `stdbuf`, `sh -c`), fail-closed при незакрытых кавычках и превышении глубины.
2. Юнит-тесты `internal/hook/secrets_test.go`: `.env`, `.env.local`, `*.key`, `*.pem`, SSH-ключи, кавычки/обфускация/glob-обходы, защищённые пути `openspec/`, `docs/adr/`, `openspec/architecture.yaml` с нормализацией `..` и `./`.
3. Табличные тесты `internal/hook/policy_test.go`:
   - фазы `spec` и `review`: `sed -i`, `echo > file`, `python3 -c`, `env -S cat .env` -> fail-closed отказ; `git status`, `go test ./...`, `ctx-agent next CTX-145` -> разрешено;
   - фаза `implement`: чтение `.env` и `*.key` через кавычки, обфускацию и обёртки -> отказ; мутация `openspec/architecture.yaml`, `docs/adr/ADR-0003-worktree-boundary.md`, `openspec/specs/worktree-git/spec.md` без разрешения -> отказ; мутация согласованного пути -> разрешено.
4. Финальный прогон: `go test -race -v ./internal/hook/...`.
