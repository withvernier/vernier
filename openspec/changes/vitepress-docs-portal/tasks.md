## 1. Go exporter for VitePress
- [ ] Добавить `-format vitepress` в `scripts/gen_pages.go` (экспорт `index.md`, `guide/*`, `architecture/index.md` с Mermaid C4-диаграммой, `specs/*`, `adr/*` и `generated-sidebar.json`).
- [ ] Починить рендер `**...`code`...**` и добавить тесты `TestGenerateVitePressDocsFromOpenSpecAndADRs` в `scripts/gen_pages_test.go`.

## 2. VitePress site & theme
- [ ] Создать `docs-site/` (`package.json`, `bun.lock`, `.vitepress/config.mts`, `.vitepress/theme/`, `public/logo.svg`).
- [ ] Обновить `.github/workflows/pages.yml`, `.github/workflows/ci.yml`, `Makefile`, `.gitignore`.

## 3. Verification
- [ ] Прогнать `go test -race -tags pagesgen ./scripts`, `make pages` (VitePress build без dead links), `vrn agent spec validate`, `vrn agent test-guard`.
- [ ] Снять и проинспектировать реальные скриншоты в Chrome (`1440px` и `390px`, тёмная и светлая тема) перед сдачей.
