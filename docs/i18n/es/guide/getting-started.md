# Primeros pasos con Vernier

Esta guía explica cómo instalar Vernier verificando sumas SHA-256, recorrer el primer inicio en modo de solo lectura sin cambios ocultos, probar la demostración sin configuración mediante `vrn demo --open` y conectar un repositorio Git real a la cabina local de decisiones.

## Requisitos previos

- **macOS o Linux** con **Git 2.38+** (necesario para fusiones 3-way sin contacto mediante `git merge-tree`).
- No hace falta instalar **PostgreSQL 17** manualmente en tu `PATH` para empezar: `vrn demo` y `vrn-desk` detectan una instalación existente o descargan un runtime portátil de PostgreSQL 17 verificado por SHA-256 en `~/.vernier/runtime/` ([ADR-0019](/adr/ADR-0019)). Para exigir PostgreSQL 17 del sistema, usa `--pg-mode system` o `VRN_PG_MODE=system`.

## Instalación y verificación de integridad

### Instalador desde GitHub Releases

Descarga `install.sh` desde la última versión en [GitHub Releases](https://github.com/withvernier/vernier/releases) y revísalo antes de ejecutarlo. El script comprueba el hash SHA-256 de cada binario contra `checksums.txt` e instala `vrn` y `vrn-desk` en `~/.local/bin`:

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
vrn setup
```

### Descarga de una versión fijada con GitHub CLI

Ejecuta este bloque dentro de un directorio vacío (ejemplo para macOS Apple Silicon; sustituye `darwin-arm64` por `darwin-amd64`, `linux-amd64` o `linux-arm64` según tu arquitectura):

```sh
(
  set -eu
  platform=darwin-arm64
  gh release download v0.5.0 -R withvernier/vernier \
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

Para compilar desde el código fuente (Go 1.26.10+, Bun y Make) o instalar la aplicación nativa de macOS `Vernier.app`, consulta [Descargas (EN)](/guide/downloads) y [App nativa de macOS (EN)](/guide/macos-app).

## Primer inicio en solo lectura y asistente de incorporación

Abrir cualquier repositorio en Vernier es **estrictamente de solo lectura**: ni `Vernier.app` ni `vrn-desk` crean archivos ocultos, modifican `.gitignore` ni instalan hooks sin tu confirmación explícita ([ADR-0025](/adr/ADR-0025)).

El asistente de incorporación organiza la puesta en marcha en cuatro pestañas claras:

1. **Apariencia (Appearance):** selecciona el idioma de la interfaz (9 idiomas) y el tema claro u oscuro.
2. **Entorno (Environment):** comprueba `vrn`, `vrn-agent`, `vrn-desk`, los runners CLI instalados (`codex`, `claude`, `agy`), Git, PostgreSQL 17 y el skill `vernier` (`vrn setup` / `vrn doctor`).
3. **Repositorio (Repository):** previsualiza cada archivo antes de escribir y permite elegir entre el modo local seguro (añade exclusiones solo en `.git/info/exclude` sin tocar el `.gitignore` compartido) o el modo de equipo con OpenSpec y hooks de Git:
   ```sh
   vrn init --local-only --dry-run
   vrn init --local-only
   ```
4. **Inicio rápido (Quickstart):** acceso directo a la sandbox de demostración o a tu primer proyecto real.

## Probar la demo sin configuración (`vrn demo --open`)

Explora Sliding Desk con tareas, diffs y mensajes en cuarentena de ejemplo sin tocar tus repositorios reales. El siguiente comando inicia un entorno aislado en el puerto `8792` (datos en `~/.vernier-demo`):

```sh
vrn demo --open
```

Opciones habituales:

- `--reset`: reinicia desde cero la base de datos y el repositorio Git de demostración.
- `--port N` / `--data DIR`: personaliza el puerto y la carpeta de datos.
- `--pg-mode auto|system|managed`: controla el origen del runtime PostgreSQL 17.

## Conectar un espacio de trabajo real

Cuando termines el recorrido en el entorno de pruebas, previsualiza primero los cambios sin escribir en el repositorio y elige entre el modo local o el modo de equipo antes de arrancar el Desk principal en el puerto `8791`:

```sh
# 1. Vista previa sin escrituras
vrn init --local-only --dry-run

# 2a. Modo local (solo .git/info/exclude) o 2b. Modo de equipo (OpenSpec + hooks de Git)
vrn init --local-only
# vrn init --git-hooks

# 3. Iniciar el Desk principal
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

En una segunda terminal dentro del mismo repositorio, valida el entorno y abre la bandeja de entrada (o lanza workers directamente desde el Chat con el Coordinador con `M`):

```sh
vrn doctor
vrn open inbox
```

A partir de ese momento, cada agente trabaja en su propio `.worktrees/`, valida sus rutas permitidas con `vrn agent check-write` y genera evidencia independiente sobre el commit `HEAD` exacto con `vrn agent evaluate`.

## Siguientes pasos

- [Sliding Desk y los cuatro espacios](/es/guide/sliding-desk)
- [Chat con el Coordinador y gestión de agentes](/es/guide/coordinator)
- [Descargas y Releases (EN)](/guide/downloads)
- [Referencia CLI (EN)](/guide/cli)
- [Arquitectura C4](/architecture/) · [Especificaciones OpenSpec](/specs/) · [Decisiones ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
