# Быстрый старт с Vernier

В этом руководстве вы установите Vernier, пройдёте спокойный первый запуск без скрытых изменений в репозитории, выполните первый полный цикл от предложения до приёмки в изолированной песочнице и подключите рабочий проект.

---

## Установка

На macOS и Linux нужен **Git 2.38+** (для бесконтактного слияния веток). Устанавливать PostgreSQL 17 вручную не требуется: `vrn demo` и `vrn-desk` сами находят локальный PostgreSQL 17 (в `PATH`, Homebrew, Postgres.app или системных каталогах), а если его нет -- автоматически скачивают проверенную по SHA-256 переносимую версию в `~/.vernier/runtime/` ([ADR-0019](../adr/ADR-0019-zero-config-postgres-and-demo.md)). Чтобы использовать строго системный PostgreSQL 17, передайте `--pg-mode system` или задайте `VRN_PG_MODE=system` (см. [настройку для разработчиков](../dev/development.md)).

### Нативное приложение macOS (`Vernier.app` и `.dmg`)

На macOS проще всего начать с установочного образа **`Vernier-<version>-<arch>.dmg`** из последнего [выпуска на GitHub](https://github.com/withvernier/vernier/releases):

1. Скачайте `.dmg` под ваш Mac (Apple Silicon или Intel) и файл `checksums.txt`, затем проверьте контрольную сумму (`shasum -a 256 -c`).
2. Откройте образ и перетащите **`Vernier.app`** в папку **Applications**.
3. Запустите приложение. Внутри уже есть рабочий стол Sliding Desk (9 языков интерфейса по [ADR-0028](../adr/ADR-0028-i18n-and-multilingual-docs.md)), локальный сервер `vrn-desk`, утилиты `vrn` и `vrn-agent`, а также переносимый PostgreSQL 17 ([ADR-0020](../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

При первом запуске откройте любой репозиторий через **`Файл -> Открыть репозиторий...` (`Cmd+O`)** или запустите учебную песочницу прямо из стартового окна. Установить CLI-инструменты в `~/.local/bin` для терминальных агентов можно в один клик через меню **`Vernier -> Установить CLI vrn в ~/.local/bin...`**.

Если хотите собрать приложение из исходников:

```sh
make macos-install   # собрать и установить /Applications/Vernier.app
make macos-dmg       # собрать автономный образ dist/Vernier-<version>-<arch>.dmg
make macos-sync      # быстро обновить /Applications/Vernier.app (~5 с, не трогая PG17)
```

Подробнее -- в руководстве [Нативное приложение macOS](macos-app.md).

### Установщик CLI (macOS / Linux)

Скачайте установщик из последнего [выпуска на GitHub](https://github.com/withvernier/vernier/releases), просмотрите его и запустите. Скрипт проверит SHA-256 по `checksums.txt` и установит `vrn` и `vrn-desk` в `~/.local/bin`:

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
vrn setup
```

### Сборка из исходников

Нужны **Go 1.26.10+**, **Bun 1.2+** и **Make**:

```sh
git clone https://github.com/withvernier/vernier.git
cd vernier
make build
./bin/vrn setup --install-bin
```

Если терминал не находит `vrn`, добавьте `~/.local/bin` в `PATH`.

### Загрузка конкретной версии через GitHub CLI

Выполните `gh auth login`, затем запустите блок ниже в пустом каталоге. Пример приведён для macOS на Apple Silicon -- для другой платформы замените `darwin-arm64` на `darwin-amd64`, `linux-amd64` или `linux-arm64`:

```sh
(
  set -eu
  platform=darwin-arm64
  gh release download v0.5.2 -R withvernier/vernier \
    -p "vrn-$platform" -p "vrn-desk-$platform" -p checksums.txt
  for name in vrn vrn-desk; do
    awk -v file="$name-$platform" '$2 == file { print }' checksums.txt > "$name.sha256"
    test -s "$name.sha256"
    if command -v sha256sum >/dev/null; then
      sha256sum -c "$name.sha256"
    else
      shasum -a 256 -c "$name.sha256"
    fi
  done
  mkdir -p "$HOME/.local/bin"
  for name in vrn vrn-desk; do
    install -m 755 "$name-$platform" "$HOME/.local/bin/$name"
  done
  "$HOME/.local/bin/vrn" setup
)
```

Для Windows убедитесь, что в выбранном выпуске присутствуют оба `.exe` файла под вашу архитектуру.

---

## Спокойный первый вход и знакомство с репозиторием

Открытие любого репозитория в Vernier работает **строго в режиме чтения**: ни `Vernier.app`, ни `vrn-desk` не создают скрытые файлы, не редактируют `.gitignore` и не устанавливают хуки без вашего явного подтверждения ([ADR-0025](../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0030](../adr/ADR-0030-guided-onboarding-and-project-bootstrap.md)).

В интерфейсе вас встречает **4-вкладочный мастер онбординга** (его можно открыть повторно из верхней панели или через глобальные Настройки):

1. **Оформление (Внешний вид):** выбор языка интерфейса, светлой/тёмной темы и стартового уровня контроля **`A0 | A1 | A2 | A3 | A4`** (по умолчанию `A0`; машинные проверки `A0` обязательны на любом уровне).
2. **Среда (Окружение):** диагностика бинарников `vrn` / `vrn-agent`, синхронизация навыков агентов в один клик и обнаружение CLI-раннеров (`codex`, `claude`, `agy`). В любое время каждый раннер можно проверить кнопкой **Dry-run** в глобальных **Настройках** верхней панели -> вкладка **Раннеры** (или в терминале через `vrn setup` и `vrn doctor`).
3. **Репозиторий:** предпросмотр изменений без записи (`--dry-run`) и выбор режима подключения:
   ```sh
   vrn init --dry-run
   vrn init --local-only --dry-run
   ```
   - **Локальный режим (`vrn init --local-only` или `--shadow`):** добавляет правила игнорирования только в локальный `.git/info/exclude` и не трогает общий `.gitignore`. Удобно, чтобы попробовать Vernier на рабочем проекте без PR на настройку инструментов.
   - **Командный режим (`vrn init --git-hooks`):** создаёт версионируемый каталог `openspec/`, правила `.gitignore` и управляемые Git-хуки для всей команды.
4. **Быстрый старт:** запуск изолированной демо-песочницы без риска для вашего кода или создание стартовой задачи из 3 частей для подготовки карты C4, ADR и контрактов OpenSpec.

---

## Учебная база

Команды этого раздела выполняет **оператор**. Чтобы сразу посмотреть Sliding Desk с готовыми задачами, примером диффа и картой архитектуры без записи в ваши рабочие проекты, запустите:

```sh
vrn demo --open
```

Команда откроет изолированный учебный Desk на порту `8792` (`http://127.0.0.1:8792/#inbox`) с данными в `~/.vernier-demo`. Полезные флаги: `--reset` (сброс песочницы), `--data DIR`, `--port N` и `--pg-mode auto|system|managed`.

Если хотите пройти полный цикл от предложения до приёмки в чистом временном Git-репозитории, создайте учебную песочницу на порту `8792`:

```sh
VRN_TRAINING_DIR=$(mktemp -d)
git init -b main "$VRN_TRAINING_DIR/repo"
git -C "$VRN_TRAINING_DIR/repo" commit --allow-empty -m "Учебная база"
cd "$VRN_TRAINING_DIR/repo"
vrn desk start -port 8792 -data "$VRN_TRAINING_DIR/desk" -project -repo "$PWD"
```

Оставьте этот терминал открытым и сохраните путь из `VRN_TRAINING_DIR` для проверки перезапуска. Откройте [учебный Desk](http://127.0.0.1:8792/) в браузере и укажите агенту каталог `$VRN_TRAINING_DIR/repo` и порт `8792`.

---

## Первый результат

В командах ниже `REV`, `TASK`, `RUN` и `REQUEST` -- значения из ответов CLI. Всегда подставляйте свежую ревизию `rev` из `brief` или `next`. Ссылки из вывода открывают нужное письмо или карточку проверки в Desk.

### 1. От предложения до утверждённого критерия

**Агент** запускает команды из учебного репозитория, получает текущую ревизию и подаёт предложение с разрешённым файлом и проверкой:

```sh
vrn agent -port 8792 brief
vrn agent -port 8792 proposal -rev "$REV" -title "Указать формат текстового файла" \
  -body "Добавить format.txt с одной строкой UTF-8." \
  -row "Файл format.txt содержит ровно строку UTF-8." \
  -path format.txt -check "Формат записан одной строкой"
```

**Оператор** открывает ссылку из ответа, проверяет разрешённый путь и сценарий проверки и утверждает предложение вместе с планом (**A2**). Передайте агенту ключ созданной задачи (например, `VRN-1`). Агент задаёт `TASK=VRN-1` и проверяет через `next`, что часть `R1` готова к запуску.

### 2. Изолированная ветка, дифф и доказательство

**Агент** создаёт отдельный Git worktree от `main`, открывает запуск и проверяет право на запись через `check-write`:

```sh
git worktree add -b feat/first-format ../first-format main
cd ../first-format
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 start "$TASK" -rev "$REV" -part R1
vrn agent -port 8792 check-write "$TASK" -run "$RUN" -part R1 -path format.txt
```

Получив разрешение (`allowed: true`), агент записывает файл, делает один коммит и запускает независимую проверку на чистой копии `HEAD`:

```sh
printf 'UTF-8\n' > format.txt
git add format.txt
git commit -m "Указать UTF-8"
vrn agent -port 8792 evaluate -ref HEAD -cmd "printf 'UTF-8\n' | cmp -s format.txt -"
```

Убедившись, что проверка прошла и рабочее дерево осталось чистым, агент получает свежую `rev` и отправляет результат с доказательством:

```sh
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 submit "$TASK" -rev "$REV" -run "$RUN" -part R1 \
  -sha "$(git rev-parse HEAD)" -body "Добавлен format.txt. Проверка прошла." -evidence - <<'JSON'
[
  {
    "scenario": "Формат записан одной строкой",
    "required": true,
    "status": "passed",
    "test": "printf 'UTF-8\\n' | cmp -s format.txt -",
    "report": "Изолированный evaluate на предъявленном HEAD прошёл."
  }
]
JSON
```

**Оператор** открывает ссылку из ответа. В карточке задачи раскрывается блок **Проверки** (автоматические доказательства **A0**) и список **Изменённые файлы**, а клик по нему (или клавиша `D`) открывает чистый лист **Диффа** с добавленной строкой `UTF-8`. Сверьте результат с критерием плана и нажмите **Утвердить** (**A2**). Локальное слияние в `main` (**A4**) подтверждается отдельно в подвале задачи -- перед слиянием Vernier автоматически проверяет актуальность задачи и ветки.

### 3. Проверка решения после перезапуска

Сохраните идентификатор `request` и ссылку на результат. Остановите `vrn-desk` сочетанием `Ctrl+C` в первом терминале, а затем запустите его снова с теми же портом, каталогом данных и путём репозитория. Открытие сохранённой ссылки покажет утверждённое решение, а **агент** сможет без потерь прочитать актуальный статус:

```sh
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 review "$REQUEST"
vrn agent -port 8792 wait -request "$REQUEST" -timeout 2m
```

---

## Рабочий проект

Когда учебный цикл пройден, выполните команды ниже из корня вашего рабочего репозитория. Сначала посмотрите предпросмотр (`--dry-run`), затем выберите локальный или командный режим:

```sh
# 1. Предпросмотр без записи
vrn init --local-only --dry-run

# 2а. Локальное подключение (игнорирование только в .git/info/exclude)
vrn init --local-only

# 2б. Или командное подключение с OpenSpec и управляемыми Git-хуками
vrn init --git-hooks

# 3. Запуск рабочего Desk
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

В соседнем терминале из того же репозитория выполните `vrn doctor` и `vrn open inbox`. Передайте агенту путь к проекту и порт `8791` -- или запускайте воркеров напрямую из Чата с Координатором по клавише `M`.

---

## Как оценить первые результаты

Для первого рабочего задания выберите один файл и однозначную проверку. Чтобы сравнить два периода по доле приёмки с первой попытки и возвратов, экспортируйте JSON-отчёт метрик за 7 дней из авторизованной сессии Desk (см. [Справочник HTTP API](../dev/api-and-mcp.md)) и запустите из корня исходников Vernier:

```sh
python3 scripts/review_yield.py < report.json
```

Например, 8 одобрений и 2 возврата из 10 первых решений покажут 80% приёмки с первой попытки и 20% возвратов.

Чтобы подсчитать повторные прогоны проверки одной части плана, сохраните каждый JSON-ответ `vrn agent evaluate -scenario ...` (включая неудачные попытки) в отдельный файл и передайте их тому же скрипту:

```sh
python3 scripts/review_yield.py attempt-1.json attempt-2.json
```

Первый прогон каждого сценария считается исходным; каждый следующий с тем же названием -- повторным.

---

## Следующие шаги

- [Нативное приложение macOS (`Vernier.app` и `.dmg`)](macos-app.md)
- [Работа в Sliding Desk](sliding-desk.md)
- [Чат-Координатор и управление агентами](coordinator.md)
- [Внешние сигналы и карантин](external-signals.md)
- [Выпуск Vernier, `.dmg` и GitHub Pages](release.md)
- [Концепции: философия Vernier и A0-A4](../concepts/overview.md)
- [Справочник CLI (`vrn` и `vrn agent`)](../agent.md)
