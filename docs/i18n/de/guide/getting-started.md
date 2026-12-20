# Erste Schritte mit Vernier

Dieser Leitfaden zeigt dir, wie du Vernier installierst, Release-Binaries per SHA-256-Prüfsumme verifizierst, den ruhigen schreibgeschützten Erststart durchläufst, die Zero-Config-Demo mit `vrn demo --open` startest und anschließend ein echtes Git-Repository verbindest.

## Voraussetzungen

- **macOS oder Linux** mit **Git 2.38+** (für kontaktlose 3-Wege-Merges via `git merge-tree`).
- **PostgreSQL 17** muss für den Einstieg nicht manuell im `PATH` installiert werden: `vrn demo` und `vrn-desk` erkennen vorhandene PostgreSQL-17-Installationen automatisch oder laden im Demo-/Managed-Modus eine per SHA-256 geprüfte portable Runtime nach `~/.vernier/runtime/` ([ADR-0019](/adr/ADR-0019)). Mit `--pg-mode system` oder `VRN_PG_MODE=system` erzwingst du eine Systeminstallation.

## Installation und Prüfsummen-Verifikation

### Öffentlicher Release-Installer

Lade `install.sh` aus dem aktuellen [GitHub Release](https://github.com/withvernier/vernier/releases) herunter und prüfe das Skript vor dem Ausführen. Es verifiziert die SHA-256-Prüfsumme jeder Datei gegen `checksums.txt` und installiert `vrn` sowie `vrn-desk` nach `~/.local/bin`:

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
vrn setup
```

### Gepinnte Version per GitHub CLI herunterladen und prüfen

Führe den folgenden Block in einem leeren Verzeichnis aus (Beispiel für Apple Silicon macOS; ersetze `darwin-arm64` je nach System durch `darwin-amd64`, `linux-amd64` oder `linux-arm64`):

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

Hinweise zum Quellcode-Build (Go 1.26.10+, Bun, Make) sowie zur nativen macOS-App `Vernier.app` findest du unter [Downloads (EN)](/guide/downloads) und [macOS-App (EN)](/guide/macos-app).

## Ruhiger schreibgeschützter Erststart und Onboarding

Das Öffnen eines Repositories in Vernier ist **strikt schreibgeschützt**: Weder `Vernier.app` noch `vrn-desk` legen versteckte Dateien an, ändern `.gitignore` oder installieren Hooks ohne deine ausdrückliche Bestätigung ([ADR-0025](/adr/ADR-0025)).

Der geführte Onboarding-Dialog gliedert die Einrichtung in vier übersichtliche Tabs:

1. **Erscheinungsbild (Appearance):** Sprache (9 UI-Sprachen) und helles oder dunkles Design wählen.
2. **Umgebung (Environment):** Prüft `vrn`, `vrn-agent`, `vrn-desk`, installierte CLI-Runner (`codex`, `claude`, `agy`), Git, PostgreSQL 17 und den `vernier`-Skill (`vrn setup` / `vrn doctor`).
3. **Repository:** Zeigt vor jeder Änderung eine genaue Vorschau und unterscheidet zwischen dem lokalen Modus (schreibt Ausschlussregeln nur in `.git/info/exclude`, ohne die gemeinsame `.gitignore` anzutasten) und dem Team-Modus mit OpenSpec und Git-Hooks:
   ```sh
   vrn init --local-only --dry-run
   vrn init --local-only
   ```
4. **Schnellstart (Quickstart):** Direkter Einstieg in die Demo-Sandbox oder das erste Projekt.

## Zero-Config-Demo mit `vrn demo --open`

Ohne ein produktives Repository anzufassen, startest du eine isolierte Demo-Instanz auf Port `8792` (Datenverzeichnis `~/.vernier-demo`) inklusive Beispiel-Aufgaben, Diffs und Quarantäne-Nachrichten:

```sh
vrn demo --open
```

Nützliche Flags:

- `--reset`: setzt Demo-Datenbank und Beispiel-Git-Repository sauber zurück.
- `--port N` / `--data DIR`: überschreibt Port und Datenverzeichnis.
- `--pg-mode auto|system|managed`: steuert die PostgreSQL-17-Laufzeitquelle.

## Echtes Git-Workspace verbinden

Führe nach dem Sandbox-Durchlauf im Wurzelverzeichnis deines Arbeits-Repositories zuerst eine Vorschau ohne Schreibzugriff aus und wähle dann den lokalen Modus oder den Team-Modus, bevor du den Haupt-Desk auf Port `8791` startest:

```sh
# 1. Vorschau ohne Änderungen am Repository
vrn init --local-only --dry-run

# 2a. Lokaler Modus (nur .git/info/exclude) oder 2b. Team-Modus (OpenSpec + Git-Hooks)
vrn init --local-only
# vrn init --git-hooks

# 3. Haupt-Desk starten
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

Prüfe in einem zweiten Terminal die Umgebung und öffne das Cockpit (oder starte Worker direkt über den Koordinator-Chat mit `M`):

```sh
vrn doctor
vrn open inbox
```

Ab diesem Zeitpunkt arbeiten KI-Agenten strikt in isolierten `.worktrees/`, prüfen Schreibgrenzen vorab über `vrn agent check-write` und liefern für den exakten `HEAD`-Commit unabhängige Testnachweise per `vrn agent evaluate`.

## Nächste Schritte

- [Sliding Desk und die vier Bereiche](/de/guide/sliding-desk)
- [Koordinator-Chat und Agentensteuerung](/de/guide/coordinator)
- [Downloads und Releases (EN)](/guide/downloads)
- [CLI-Referenz (EN)](/guide/cli)
- [C4-Architektur](/architecture/) · [OpenSpec-Spezifikationen](/specs/) · [ADR-Entscheidungen](/adr/) · [GitHub](https://github.com/withvernier/vernier)
