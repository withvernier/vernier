# Выпуск Vernier и GitHub Pages

Изменения попадают в релиз из тега. Перед тегированием проверьте, что нужные изменения уже в `main` на GitHub, рабочее дерево чистое и CI прошёл для того же коммита.

## Проверка выпуска

1. Добавьте раздел `## [vX.Y.Z]` в [CHANGELOG.md](../../CHANGELOG.md). Текст до следующего заголовка второго уровня станет описанием выпуска.
2. Запустите [Release](https://github.com/withvernier/vernier/actions/workflows/release.yml) вручную на `main` с этой версией. Ручной запуск проверяет сборку и сохраняет архив в Actions. Тег и релиз при этом не создаются.
3. Проверьте обе программы для каждой целевой платформы, установщики и SHA-256. В архиве GitHub Actions могут потеряться права на запуск. Установщик для macOS и Linux восстанавливает их при копировании.
4. После проверки опубликуйте подписанный или аннотированный тег на проверенном коммите. Отправка тега `v*` запускает публикацию на [GitHub Releases](https://github.com/withvernier/vernier/releases). Не переносите уже опубликованный тег на другой коммит.

Локальная сборка кандидата из корня репозитория заменяет содержимое каталога выбранной версии в `dist`.

```sh
make release VERSION=v0.3.0
cd dist/v0.3.0
shasum -a 256 -c checksums.txt
```

На Linux можно выполнить `sha256sum -c checksums.txt`. Основной комплект содержит `vrn` и `vrn-desk` для macOS и Linux на amd64 и arm64. Сборка Windows экспериментальная. Файл `install.ps1` сам по себе не подтверждает наличие двух исполняемых файлов. Нативный [образ macOS](macos-app.md) собирается отдельно.

## Проверка портала

Из корня проекта выполните команды ниже. Потребуются Go, Bun и Make.

```sh
make test-pages
make pages
cd docs-site
bun run preview --host 127.0.0.1
```

Откройте путь `/vernier/` на адресе из вывода VitePress. Проверьте главную, быстрый старт, загрузки и диаграмму C4 на мобильной и настольной ширине. Правьте исходные документы и `scripts/pagesgen`, поскольку следующий запуск заменит `docs-site/content`.

## Публикация портала

[Deploy GitHub Pages](https://github.com/withvernier/vernier/actions/workflows/pages.yml) собирает сайт при отправке `main` и при ручном запуске. Архив `github-pages` хранится семь дней. При отключённых Pages сборка доступна в Actions, шаг публикации пропускается.

Перед включением проверьте, кому будет доступен сайт. В него входят архитектура, ADR, исследования и спецификации. На GitHub Free для организации Pages доступны только для публичных репозиториев. См. [условия GitHub Pages](https://docs.github.com/en/pages/getting-started-with-github-pages/what-is-github-pages).

Если Pages доступны и содержимое разрешено публиковать, выберите **Settings → Pages → Build and deployment → Source → GitHub Actions**. Запустите workflow на `main` и проверьте адрес в итогах задания `deploy`. Для стандартного домена это `https://withvernier.github.io/vernier/`.
