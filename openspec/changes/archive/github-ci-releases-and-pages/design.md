# Проектирование: GitHub CI, Releases и Pages

1. **CI (`.github/workflows/ci.yml`)**: `go vet ./...`, `go test -race ./...`, `go test -race -tags pagesgen ./scripts`, Web `tsc --noEmit` + `bun test`, `go run ./cmd/vrn agent spec validate`, `go run ./cmd/vrn agent arch check`.
2. **Releases (`.github/workflows/release.yml`, `Makefile`, `scripts/install.sh`, `scripts/install.ps1`)**:
   - Сборка `vrn` и `vrn-desk` под `darwin/linux/windows` (`arm64`/`amd64`), `checksums.txt`, `install.sh`, `install.ps1`, публикация через `softprops/action-gh-release@v2` по тегам `v*` и `workflow_dispatch`.
3. **GitHub Pages (`.github/workflows/pages.yml`, `scripts/gen_pages.go`, `scripts/gen_pages_test.go`)**:
   - Статический генератор на Go без внешних зависимостей (build tag `pagesgen` + `go run ./scripts/gen_pages.go -out _site`), собирающий чистый двуязычный/русскоязычный портал из `README.md`, `openspec/architecture.yaml`, `openspec/specs/`, `docs/adr/` и `CHANGELOG.md` с чистой светлой/тёмной типографикой.
