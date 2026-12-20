# Design: VitePress Documentation Portal for Vernier

1. **Single Source of Truth**: `scripts/gen_pages.go -format vitepress -out docs-site/content` читает `openspec/architecture.yaml`, `openspec/specs/*/spec.md`, `docs/adr/*.md`, `docs/agent.md`, `docs/c4.md`, `README.md` и `CHANGELOG.md` и генерирует чистый CommonMark/VitePress Markdown + `docs-site/.vitepress/generated-sidebar.json`.
2. **Mermaid C4 Diagram**: Из `people`, `containers`, `components`, `external` и `relations` в `openspec/architecture.yaml` строится читаемая Mermaid-диаграмма контейнеров/компонентов на странице `/architecture/`.
3. **VitePress Configuration (`docs-site/.vitepress/config.mts`)**: `base: '/sdd-harness-next/'`, `cleanUrls: true`, локальный поиск `provider: 'local'` с русской локализацией, Shiki-подсветка, `vitepress-plugin-mermaid`, кастомная спокойная типографика в `docs-site/.vitepress/theme/custom.css`.
4. **Honest Downloads**: Страница `/guide/downloads` использует полноширинные вкладки `::: code-group` (без обрезки `curl`) и таблицу доступных ассетов (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`) с пометкой про сборку под Windows из исходников.
5. **CI & Pages**: `pages.yml` запускает Go-экспорт контента + `bun install --frozen-lockfile && bun run build` и публикует `docs-site/.vitepress/dist`; `ci.yml` проверяет сборку VitePress и отсутствие мёртвых ссылок.
