# Быстрый старт с Vernier

В этом руководстве вы установите Vernier, познакомитесь со спокойным первым входом без скрытых записей в репозиторий, пройдёте первый цикл от предложения до приёмки в учебной базе и подключите рабочий проект в режиме `local_only` или `tracked`.

---

## Установка

На macOS и Linux нужен **Git 2.38+** (для бесконтактного 3-way `git merge-tree`). Для первого запуска учебного Desk вручную ставить PostgreSQL 17 в `PATH` не обязательно: `vrn demo` и `vrn-desk` автоматически находят локальную установку PostgreSQL 17 (в `PATH`, Homebrew, Postgres.app или `/usr/lib/postgresql/17/bin`), а на чистой машине без локального PG17 загружают верифицированный по SHA-256 портативный PostgreSQL 17 в `~/.vernier/runtime/` ([ADR-0019](../adr/ADR-0019-zero-config-postgres-and-demo.md)). Для штатного системного PostgreSQL 17 в `PATH` используйте `--pg-mode system` или `VRN_PG_MODE=system` ([настройка системного PostgreSQL 17](../dev/development.md)).

### Нативное приложение macOS (`Vernier.app` и `.dmg`)

На macOS самый быстрый способ начать работу -- скачать установочный образ **`Vernier-<version>-<arch>.dmg`** из последнего [выпуска на GitHub](https://github.com/withvernier/vernier/releases) (проверив SHA-256 по `checksums.txt`) или собрать его из исходников ([ADR-0020](../adr/ADR-0020-macos-desktop-app-and-dmg.md)). Единый бандл **`Vernier.app`** включает Swift 6 оболочку, встроенный `vrn-desk` со Sliding Desk UI (9 локалей по [ADR-0028](../adr/ADR-0028-i18n-and-multilingual-docs.md)), CLI `vrn`/`vrn-agent` и переносимый PostgreSQL 17:

```sh
make macos-install   # собрать и установить /Applications/Vernier.app
make macos-dmg       # собрать автономный образ dist/Vernier-<version>-<arch>.dmg
make macos-sync      # быстро обновить /Applications/Vernier.app (~5 с, не трогая PG17)
```

Если `vrn-desk` уже запущен на `127.0.0.1:8791`, `Vernier.app` подключится к нему; иначе сам запустит встроенный `vrn-desk` для выбранного репозитория (`Файл -> Открыть репозиторий...` / `Cmd+O`) или в учебном демо-режиме. Установить CLI-бинарники в `~/.local/bin` можно прямо из меню приложения **"Vernier -> Установить CLI `vrn` в `~/.local/bin`..."**. Подробнее -- в [Нативном приложении macOS](macos-app.md).

### Установщик CLI для публичного выпуска (macOS / Linux)

Скачайте установщик из последнего [выпуска на GitHub](https://github.com/withvernier/vernier/releases) и просмотрите скрипт перед запуском. Он проверит SHA-256 бинарников по `checksums.txt` и установит `vrn` и `vrn-desk` в `~/.local/bin`:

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

Если оболочка не находит `vrn`, добавьте `~/.local/bin` в `PATH`.

### Загрузка конкретной версии через GitHub CLI

Для загрузки через GitHub CLI выполните `gh auth login`. Пример для macOS на Apple Silicon; для другой платформы замените `darwin-arm64` на `darwin-amd64`, `linux-amd64` или `linux-arm64`. Запускайте команды в пустом каталоге:

```sh
(
  set -eu
  platform=darwin-arm64
  gh release download v0.4.0 -R withvernier/vernier \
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

Для Windows проверьте наличие обоих файлов `.exe` под вашу архитектуру в списке загрузок выбранного выпуска.

---

## Спокойный первый вход и онбординг репозитория

В Vernier открытие любого репозитория **строго read-only**: приложение и `vrn-desk` никогда не создают скрытые файлы, не модифицируют `.gitignore` и не устанавливают хуки без вашего явного подтверждения ([ADR-0025](../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).

Перед инициализацией нового проекта пройдите три предсказуемых шага:

1. **Проверка окружения (CLI, раннеры и навыки):** `vrn setup` и `vrn doctor` проверяют наличие бинарников `vrn`/`vrn-agent`/`vrn-desk`, установленных CLI-раннеров (`codex`, `claude`, `agy`), навыка `vernier` (`skills/vernier`), Git и PostgreSQL 17, а также состояние `adr_mediation`. В интерфейсе раннеры дополнительно проверяются кнопкой **Dry-run** в шторке `ChatSettingsDrawer`.
2. **Dry-run предпросмотр без записи:** прежде чем вносить какие-либо файлы в репозиторий, посмотрите точный план изменений:
   ```sh
   vrn init --dry-run
   vrn init --local-only --dry-run
   ```
3. **Выбор режима хранения (`local_only` vs `tracked`):**
   - **Режим `local_only` (`vrn init --local-only` или `--shadow`):** записывает правила игнорирования исключительно в локальный `.git/info/exclude` и **не трогает** отслеживаемый `.gitignore` команды. Оптимально, чтобы попробовать Vernier на рабочем репозитории без PR на настройку инструментов.
   - **Режим `tracked` (`vrn init --git-hooks`):** создаёт версионируемые `openspec/`, `.gitignore`, правила харнеса и управляемые Git-хуки для командной работы в репозитории.

---

## Учебная демо-песочница и тренировочный цикл

Команды в этом разделе выполняет **оператор**. Чтобы сразу осмотреть Sliding Desk с готовыми задачами, диффом, графом реальности и встроенным Git-примером без настройки PostgreSQL 17 и без записи в ваши проекты, запустите:

```sh
vrn demo --open
```

Команда поднимет изолированный учебный Desk на порту `8792` (`http://127.0.0.1:8792/#inbox`) с каталогом `~/.vernier-demo`. Полезные флаги: `--reset` (чистый сброс учебного каталога), `--data DIR`, `--port N` и `--pg-mode auto|system|managed`.

Для первого полного цикла от предложения до приёмки в отдельном временном Git-репозитории создайте песочницу на порту `8792`:

```sh
VRN_TRAINING_DIR=$(mktemp -d)
git init -b main "$VRN_TRAINING_DIR/repo"
git -C "$VRN_TRAINING_DIR/repo" commit --allow-empty -m "Учебная база"
cd "$VRN_TRAINING_DIR/repo"
vrn desk start -port 8792 -data "$VRN_TRAINING_DIR/desk" -project -repo "$PWD"
```

Сервер работает в этом терминале. Сохраните путь из `VRN_TRAINING_DIR` для повторного запуска. Откройте [учебный Desk](http://127.0.0.1:8792/) и укажите агенту каталог `repo` внутри временного каталога и порт `8792`.

---

## Первый результат

В примере `REV`, `TASK`, `RUN` и `REQUEST` обозначают значения из ответа CLI. Подставляйте текущую `rev` из `brief` или `next` перед каждой командой, которая её требует. Ссылки `url` открывают именно то письмо или ревью, которое вернула команда.

### 1. От предложения до утверждённого критерия

**Агент** запускает команды из учебного репозитория. Сначала он получает `rev`, затем подаёт предложение:

```sh
vrn agent -port 8792 brief
vrn agent -port 8792 proposal -rev "$REV" -title "Указать формат текстового файла" \
  -body "Добавить format.txt с одной строкой UTF-8." \
  -row "Файл format.txt содержит ровно строку UTF-8." \
  -path format.txt -check "Формат записан одной строкой"
```

**Оператор** открывает ссылку из ответа, сверяет путь и проверку и принимает предложение вместе с планом (**A2**). Передайте агенту ключ созданной задачи, например `VRN-1`. Агент задаёт `TASK=VRN-1` со своим номером и проверяет в `next`, что часть `R1` готова к запуску.

### 2. Изолированный worktree, дифф и доказательство

**Агент** создаёт отдельное рабочее дерево от учебной `main`, открывает запуск и проверяет, что `check-write` вернул `allowed: true`:

```sh
git worktree add -b feat/first-format ../first-format main
cd ../first-format
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 start "$TASK" -rev "$REV" -part R1
vrn agent -port 8792 check-write "$TASK" -run "$RUN" -part R1 -path format.txt
```

После разрешения агент записывает строку, создаёт один коммит и выполняет изолированную проверку на точном `HEAD`:

```sh
printf 'UTF-8\n' > format.txt
git add format.txt
git commit -m "Указать UTF-8"
vrn agent -port 8792 evaluate -ref HEAD -cmd "printf 'UTF-8\n' | cmp -s format.txt -"
```

Агент проверяет `passed: true` и `dirty_after_eval: false`, берёт свежую `rev` и подаёт результат с доказательством сценария:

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

**Оператор** открывает ссылку из результата. В **Дифф -> Файлы** видна добавленная строка `UTF-8`, а в **Дифф -> Сценарии** -- результат проверки (**A0**). Сверьте их с критерием из плана и нажмите **Утвердить** (**A2**). Локальное слияние в `main` (**A4**) подтверждается отдельно в подвале задачи (валидируется по `updated_rev` задачи и живым Git-пинам).

### 3. Проверка решения после перезапуска

Сохраните `request` и ссылку на результат. **Оператор** может остановить сервер через `Ctrl+C` в первом терминале, затем повторить `vrn desk start` с теми же портом, каталогом данных и путём учебного репозитория. Открытие сохранённой ссылки покажет утверждённое решение, а **агент** может прочитать актуальный статус без потерь:

```sh
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 review "$REQUEST"
vrn agent -port 8792 wait -request "$REQUEST" -timeout 2m
```

---

## Подключение рабочего проекта

Когда учебный цикл пройден, **оператор** выполняет команды из корня рабочего Git-репозитория. Сначала посмотрите dry-run, затем выберите локальный (`--local-only`) или командный (`--git-hooks`) режим:

```sh
# 1. Предпросмотр без записи
vrn init --local-only --dry-run

# 2а. Локальное подключение (игнорирование только в .git/info/exclude)
vrn init --local-only

# 2б. Или командное подключение с отслеживаемыми OpenSpec и Git-хуками
vrn init --git-hooks

# 3. Запуск рабочего Desk
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

В другом терминале из того же репозитория выполните `vrn doctor` и `vrn open inbox`. Передайте агенту рабочий каталог и порт `8791` (либо запускайте воркеров напрямую из Чата Координатора по клавише `M`).

---

## Как оценить первые результаты

Для первого рабочего задания выберите один файл и проверку с однозначным результатом. Чтобы сравнить два одинаковых по длительности периода, сохраните JSON отчёта `GET /api/metrics/optimization?window=7d` из авторизованного сеанса Desk и запустите из корня исходников Vernier:

```sh
python3 scripts/review_yield.py < report.json
```

Из 10 первых решений 8 одобрений и 2 возврата дадут 80% приёмки с первой попытки и 20% возвратов. Единица учёта -- часть задачи в конкретной версии плана. При пустой выборке процент не вычисляется.

Для подсчёта повторных проверок сохраните каждый JSON-ответ `vrn agent evaluate -scenario ...` одной части плана в отдельный файл (включая неудачные попытки) и передайте их тому же скрипту:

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
