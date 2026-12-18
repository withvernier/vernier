# Привести интерфейс Почты, палитры поиска и адаптивной шапки в порядок

C4 `mail-ui`, `desk`. Разделено на две части: `R1` исправляет компоненты (`letter-list.tsx`, `semantic-search.tsx`, `command-palette.tsx`, `day-view.tsx`, `property-inspector.tsx`, `mail-modals.tsx`, `style.css`, `mail-workspace.css`, `theme.css`) и тесты (`web/test/`); `R2` добавляет адаптивный переключатель темы в `web/src/mail-header.tsx`, пересобирает `internal/desk/ui/{app.js,style.css}` и подтверждает вёрстку 6-кадровой матрицей скриншотов в headless Chrome (`1440px`/`1024px`/`390px`, light/dark).
