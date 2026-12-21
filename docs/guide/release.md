# Выпуск Vernier, `.dmg` и GitHub Pages

Релизы Vernier собираются из Git-тегов. Перед созданием тега убедитесь, что все нужные изменения уже в ветке `main` на GitHub, рабочее дерево чистое и CI прошёл для того же коммита.

---

## Сборка и проверка CLI-выпуска

1. Добавьте раздел `## [vX.Y.Z]` в [CHANGELOG.md](../../CHANGELOG.md) -- текст до следующего заголовка второго уровня станет описанием релиза на GitHub.
2. Запустите workflow [Release](https://github.com/withvernier/vernier/actions/workflows/release.yml) вручную на `main` с нужной версией. Ручной запуск проверяет сборку и сохраняет архив в Actions, не создавая тег и не публикуя релиз.
3. Проверьте оба бинарника (`vrn` и `vrn-desk`) для каждой платформы, установщики и файл `checksums.txt`. Архивы GitHub Actions могут сбрасывать права на запуск -- установщик для macOS и Linux восстанавливает их автоматически.
4. После проверки отправьте подписанный или аннотированный тег `v*` на проверенный коммит, чтобы опубликовать выпуск на [GitHub Releases](https://github.com/withvernier/vernier/releases). Никогда не переставляйте уже опубликованный тег на другой коммит.

Локальная сборка кандидата из корня репозитория обновляет выбранную версию в каталоге `dist/`:

```sh
make release VERSION=v0.6.1
cd dist/v0.6.1
shasum -a 256 -c checksums.txt
```

На Linux выполните `sha256sum -c checksums.txt`. Основной комплект включает `vrn` и `vrn-desk` для macOS и Linux (`amd64` и `arm64`). Сборка Windows экспериментальная: наличие `install.ps1` само по себе не гарантирует наличие обоих `.exe` файлов.

---

## Выпуск и установка macOS `.dmg` (`Vernier.app`)

Установочный образ **`Vernier-<version>-<arch>.dmg`** содержит самодостаточное настольное приложение `Vernier.app`, встроенные утилиты `vrn`, `vrn-agent` и `vrn-desk`, интерфейс Sliding Desk (9 языков) и проверенный по SHA-256 переносимый **PostgreSQL 17** ([ADR-0020](../adr/ADR-0020-macos-desktop-app-and-dmg.md)). Пользователю достаточно скачать `.dmg`, сверить контрольную сумму, перетащить `Vernier.app` в папку **Applications** и открыть приложение -- при первом запуске оно проведёт через спокойное подключение репозитория в режиме чтения или учебную песочницу.

### Локальная сборка и проверка `.dmg`

```sh
# 1. Полный автономный образ со встроенным PostgreSQL 17 (по умолчанию)
make macos-dmg VERSION=v0.6.1

# 2. Проверка SHA-256 контрольной суммы образа
(cd dist && shasum -a 256 -c Vernier-v0.6.1-*.dmg.sha256)

# 3. Облегчённая сборка приложения без встроенного PG17 (для системного PG17)
BUNDLE_POSTGRES=0 make macos-app
```

### Подпись, нотаризация и публикация

- Скрипт `macos/build-dmg.sh` собирает сжатый образ `.dmg` штатной утилитой `hdiutil` с ярлыком на `/Applications` и создаёт файл `.sha256`.
- Для публичного распространения на другие Mac без предупреждений Gatekeeper задайте переменные `DEVELOPER_ID` (сертификат Apple Developer ID Application) и `NOTARY_PROFILE` (профиль `notarytool`). Без них локальная сборка подписывается ad-hoc.
- Сборка по тегу использует [macos-release](https://github.com/withvernier/vernier/blob/main/docs/config-release.md). Если все шесть параметров Apple пусты, сборка подписывает Vernier.app в режиме ad hoc и добавляет в описание выпуска предупреждение о Gatekeeper. Полный комплект включает Developer ID и нотарификацию. При частичной настройке или ошибке подписи публикация останавливается. Ручная проверочная сборка всегда использует ad hoc.
- Прикрепите `Vernier-<version>-<arch>.dmg` и отдельный файл контрольной суммы `.dmg.sha256` к соответствующему выпуску на [GitHub Releases](https://github.com/withvernier/vernier/releases). Подробнее об установке и быстром обновлении приложения -- в руководстве [Нативное приложение macOS](macos-app.md).

---

## Проверка портала документации

Из корня проекта выполните команды ниже (потребуются Go, Bun и Make):

```sh
make test-pages
make pages
cd docs-site
bun run preview --host 127.0.0.1
```

Откройте путь `/vernier/` по адресу из вывода VitePress и проверьте главную страницу, быстрый старт, загрузки, переключение EN/RU и диаграмму C4 на настольном и мобильном экране. Редактируйте исходные документы в `docs/` и генератор в `scripts/pagesgen/`, так как следующая сборка перезапишет `docs-site/content`.

---

## Публикация портала на GitHub Pages

Workflow [Deploy GitHub Pages](https://github.com/withvernier/vernier/actions/workflows/pages.yml) собирает портал при отправке в `main` и при ручном запуске. Архив `github-pages` хранится семь дней. Если Pages отключены, сборка проходит в Actions, а шаг публикации пропускается.

Перед включением проверьте видимость сайта: портал публикует архитектурные диаграммы, ADR, исследования и спецификации. На тарифе GitHub Free для организаций Pages доступны только для публичных репозиториев (см. [документацию GitHub Pages](https://docs.github.com/en/pages/getting-started-with-github-pages/what-is-github-pages)).

Чтобы включить публикацию, выберите **Settings -> Pages -> Build and deployment -> Source -> GitHub Actions**, запустите workflow на `main` и проверьте адрес в итогах задания `deploy` (стандартный адрес: `https://withvernier.github.io/vernier/`).

## Связанные материалы

- [Нативное приложение macOS (`Vernier.app` и `.dmg`)](macos-app.md)
- [Быстрый старт с Vernier](getting-started.md)
- [ADR-0020: Нативное приложение macOS (`Vernier.app`) и `.dmg`](../adr/ADR-0020-macos-desktop-app-and-dmg.md)
- [ADR-0028: Интернационализация UI и двуязычная документация](../adr/ADR-0028-i18n-and-multilingual-docs.md)
