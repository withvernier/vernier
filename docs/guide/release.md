# Выпуск Vernier, `.dmg` и GitHub Pages

Изменения попадают в релиз из тега. Перед тегированием проверьте, что нужные изменения уже в `main` на GitHub, рабочее дерево чистое и CI прошёл для того же коммита.

---

## Проверка выпуска CLI и архивов

1. Добавьте раздел `## [vX.Y.Z]` в [CHANGELOG.md](../../CHANGELOG.md). Текст до следующего заголовка второго уровня станет описанием выпуска.
2. Запустите workflow [Release](https://github.com/withvernier/vernier/actions/workflows/release.yml) вручную на `main` с этой версией. Ручной запуск проверяет сборку и сохраняет архив в Actions. Тег и релиз при этом не создаются.
3. Проверьте обе программы (`vrn` и `vrn-desk`) для каждой целевой платформы, установщики и SHA-256. В архиве GitHub Actions могут потеряться права на запуск; установщик для macOS и Linux восстанавливает их при копировании.
4. После проверки опубликуйте подписанный или аннотированный тег на проверенном коммите. Отправка тега `v*` запускает публикацию на [GitHub Releases](https://github.com/withvernier/vernier/releases). Не переносите уже опубликованный тег на другой коммит.

Локальная сборка кандидата из корня репозитория заменяет содержимое каталога выбранной версии в `dist`:

```sh
make release VERSION=v0.4.0
cd dist/v0.4.0
shasum -a 256 -c checksums.txt
```

На Linux выполните `sha256sum -c checksums.txt`. Основной комплект содержит `vrn` и `vrn-desk` для macOS и Linux на `amd64` и `arm64`. Сборка Windows экспериментальная: файл `install.ps1` сам по себе не подтверждает наличие обоих исполняемых файлов.

---

## Выпуск и распространение macOS `.dmg` (`Vernier.app`)

Нативный дистрибутив **`Vernier-<version>-<arch>.dmg`** упаковывает приложение `Vernier.app` (Swift 6 + AppKit + `WKWebView`), встроенные бинарники `vrn`/`vrn-agent`/`vrn-desk`, Sliding Desk UI (9 локалей) и верифицированный по SHA-256 переносимый **PostgreSQL 17** ([ADR-0020](../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

### Локальная сборка и проверка `.dmg`

```sh
# 1. Полный автономный образ со встроенным PostgreSQL 17 (BUNDLE_POSTGRES=1 по умолчанию)
make macos-dmg VERSION=v0.4.0

# 2. Проверка SHA-256 контрольной суммы образа
shasum -a 256 -c dist/Vernier-v0.4.0-*.dmg.sha256

# 3. Облегчённая сборка приложения без встроенного PG17 (для машин с системным PG17)
BUNDLE_POSTGRES=0 make macos-app
```

### Подпись, нотаризация и публикация

- Скрипт `macos/build-dmg.sh` создаёт сжатый образ `UDZO` штатным `/usr/bin/hdiutil` с симлинком на `/Applications` и записывает файл `.sha256`.
- Для публичного распространения на другие Mac без предупреждений Gatekeeper задайте переменные `DEVELOPER_ID` (сертификат Apple Developer ID Application) и `NOTARY_PROFILE` (профиль `notarytool`). Без этих переменных сборка подписывается ad-hoc (`codesign --sign -`).
- Приложите `Vernier-<version>-<arch>.dmg` и его контрольную сумму (включая запись в `checksums.txt`) к соответствующему выпуску на [GitHub Releases](https://github.com/withvernier/vernier/releases). Подробнее об устройстве бандла и быстром цикле разработки см. [Нативное приложение macOS](macos-app.md).

---

## Проверка портала документации

Из корня проекта выполните команды ниже. Потребуются Go, Bun и Make:

```sh
make test-pages
make pages
cd docs-site
bun run preview --host 127.0.0.1
```

Откройте путь `/vernier/` на адресе из вывода VitePress. Проверьте главную, быстрый старт, загрузки, EN/RU переключение и диаграмму C4 на мобильной и настольной ширине. Правьте исходные документы в `docs/` и генератор `scripts/pagesgen/`, поскольку следующий запуск заменит `docs-site/content`.

---

## Публикация портала на GitHub Pages

Workflow [Deploy GitHub Pages](https://github.com/withvernier/vernier/actions/workflows/pages.yml) собирает сайт при отправке в `main` и при ручном запуске. Архив `github-pages` хранится семь дней. При отключённых Pages сборка доступна в Actions, шаг публикации пропускается.

Перед включением проверьте, кому будет доступен сайт: в него входят архитектура, ADR, исследования и спецификации. На GitHub Free для организации Pages доступны только для публичных репозиториев (см. [условия GitHub Pages](https://docs.github.com/en/pages/getting-started-with-github-pages/what-is-github-pages)).

Если Pages доступны и содержимое разрешено публиковать, выберите **Settings -> Pages -> Build and deployment -> Source -> GitHub Actions**. Запустите workflow на `main` и проверьте адрес в итогах задания `deploy` (для стандартного домена: `https://withvernier.github.io/vernier/`).

## Связанные материалы

- [Нативное приложение macOS (`Vernier.app` и `.dmg`)](macos-app.md)
- [Быстрый старт с Vernier](getting-started.md)
- [ADR-0020: Единое нативное приложение macOS (`Vernier.app`) и `.dmg`](../adr/ADR-0020-macos-desktop-app-and-dmg.md)
- [ADR-0028: Интернационализация UI и двуязычная документация](../adr/ADR-0028-i18n-and-multilingual-docs.md)
