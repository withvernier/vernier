# Визуальная проверка UI и документации

## Обязательное правило

Модульные и интеграционные тесты (`bun test`, `go test`) **не ловят** наложение CSS, обрезанные команды, сломанную мобильную шапку, сырой markdown `**` в тексте или ошибки синтаксиса диаграмм Mermaid.

**Реальные скриншоты в headless Chrome обязательны перед `submit`** при любых изменениях в:
- `web/` и `internal/desk/ui/`;
- `docs-site/` и `scripts/pagesgen/`.

## Правило `web/node_modules` в Git worktree

В чистом Git worktree обычно отсутствует каталог `web/node_modules`:

1. Создай временный symlink на `web/node_modules` основного репозитория:
   ```text
   ln -s /abs/path/to/main-repo/web/node_modules web/node_modules
   ```
2. Запускай проверки из `web/`:
   - проверка типов: `./node_modules/.bin/tsc --noEmit` (**никогда не используй `bunx tsc`**);
   - тесты: `bun test`;
   - сборка: `bun run build`.
3. **Обязательно удали временный symlink до `git commit`** (`rm web/node_modules`) и проверь, что `git status` чист.

## Безопасный локальный preview-прокси

- **Никогда не останавливай и не ломай живой `vrn-desk` на порту `:8791`** и избегай устаревшего порта `:8799`.
- Для визуальной проверки сборки из worktree подними временный локальный сервер на свободном эфемерном порту (например, `18799`):
  - отдавай статику напрямую из `internal/desk/ui/` текущего worktree;
  - проксируй `/api/*` и `/events` на `http://127.0.0.1:8791`.
- После снятия всех скриншотов обязательно останови временный прокси и удали временные файлы/скрипты из worktree.

## Рецепт Headless Chrome (CDP)

Используй Chrome с DevTools Protocol:

```text
google-chrome --headless=new --remote-debugging-port=9222 --disable-gpu --no-first-run
```

Управляй страницей через CDP-команды по WebSocket:
1. `Emulation.setDeviceMetricsOverride` — задай точную ширину и высоту viewport (`mobile: true` для `390px`).
2. `Emulation.setEmulatedMedia` — переключи `features: [{ name: "prefers-color-scheme", value: "dark" | "light" }]` (и при наличии переключателя темы в UI синхронизируй `localStorage`).
3. `Page.navigate` — открой целевой URL.
4. Явная задержка стабилизации (например, 1–2 с после загрузки данных и рендера шрифтов/SVG).
5. `Page.captureScreenshot` — сохрани PNG.

> **Критично**: **никогда не используй `--virtual-time-budget`** — на живом SSE-потоке `/events` флаг зависает бесконечно.

## Матрица скриншотов и приёмка

Для каждого затронутого экрана сними матрицу из **6 кадров**:
- ширины: desktop `1440px`, tablet `1024px`, mobile `390px`;
- темы: `dark` и `light`.

Проверь на каждом кадре:
- `document.documentElement.scrollWidth <= window.innerWidth` (нет горизонтального скролла и вылезающих блоков);
- **ноль** ошибок в консоли браузера и необработанных runtime-исключений;
- **визуально открой и проверь каждый PNG** перед `submit` (вёрстка, контраст в обеих темах, шапка, таблицы, бейджи, перенос длинных строк, отсутствие сырого markdown `**`, а также переходы по глубоким ссылкам Desk `?open=...`, `#task-N`, `#day`).

## Проверки VitePress и GitHub Pages (`docs-site/`, `scripts/pagesgen/`)

1. Запусти полную сборку `make pages` и убедись, что:
   - в конфиге включена строгая проверка ссылок (`ignoreDeadLinks: false`);
   - в выходной директории присутствует `.nojekyll`.
2. Открой собранный сайт в headless Chrome и убедись, что все диаграммы **Mermaid** отрендерены в корректный SVG без сообщений `Syntax error in text`.
3. Экранируй случайные `<tag>` вне блоков кода (оборачивай в обратные кавычки `` `<tag>` `` или HTML-сущности), иначе компилятор шаблонов Vue прервёт сборку.
4. Проверь таблицы скачивания и ссылки на релизы: они должны вести **только** на реально опубликованные release assets.
