# Démarrage rapide avec Vernier

Ce guide présente l'installation de Vernier avec vérification des sommes SHA-256, l'essai sans configuration via `vrn demo --open`, puis la connexion d'un véritable dépôt Git au poste local de décision.

## Prérequis

- **macOS ou Linux** avec **Git 2.38+** (requis pour les fusions 3-way sans contact via `git merge-tree`).
- Il est inutile d'installer **PostgreSQL 17** manuellement dans votre `PATH` pour débuter : `vrn demo` et `vrn-desk` détectent automatiquement une installation existante ou téléchargent un runtime portable PostgreSQL 17 vérifié par SHA-256 dans `~/.vernier/runtime/` ([ADR-0019](/adr/ADR-0019)). Pour imposer PostgreSQL 17 système, passez `--pg-mode system` ou définissez `VRN_PG_MODE=system`.

## Installation et vérification SHA-256

### Script d'installation depuis GitHub Releases

Téléchargez `install.sh` depuis la dernière version sur [GitHub Releases](https://github.com/withvernier/vernier/releases) et relisez le script avant exécution. Il contrôle l'empreinte SHA-256 de chaque binaire face à `checksums.txt` et installe `vrn` et `vrn-desk` dans `~/.local/bin` :

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
vrn setup
```

### Téléchargement d'une version figée via GitHub CLI

Exécutez ce bloc dans un répertoire vide (exemple macOS Apple Silicon ; remplacez `darwin-arm64` par `darwin-amd64`, `linux-amd64` ou `linux-arm64` selon votre machine) :

```sh
(
  set -eu
  platform=darwin-arm64
  gh release download v0.3.0 -R withvernier/vernier \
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

Pour compiler depuis les sources (Go 1.26.10+, Bun, Make) ou installer l'application native macOS `Vernier.app`, consultez [Téléchargements (EN)](/guide/downloads) et [Application macOS native (EN)](/guide/macos-app).

## Essayer la démo sans configuration (`vrn demo --open`)

Découvrez Sliding Desk avec des tâches, diffs et messages en quarantaine pré-remplis, sans toucher à vos dépôts de travail. Cette commande démarre un environnement isolé sur le port `8792` (données dans `~/.vernier-demo`) :

```sh
vrn demo --open
```

Options utiles :

- `--reset` : réinitialise complètement la base de démo et le dépôt Git d'exemple.
- `--port N` / `--data DIR` : personnalise le port et le dossier de données.
- `--pg-mode auto|system|managed` : sélectionne la source du runtime PostgreSQL 17.

## Connecter un dépôt Git réel

Une fois le bac à sable testé, exécutez ces commandes opérateur à la racine de votre dépôt pour initialiser OpenSpec, installer les hooks Git et agents, puis lancer le Desk principal sur le port `8791` :

```sh
vrn init --git-hooks
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

Dans un second terminal du même dépôt, contrôlez l'installation et ouvrez la boîte de réception :

```sh
vrn doctor
vrn open inbox
```

Chaque agent travaille alors dans son propre `.worktrees/`, valide son périmètre d'écriture via `vrn agent check-write` et produit des preuves indépendantes sur le commit `HEAD` exact grâce à `vrn agent evaluate`.

## Étapes suivantes

- [Sliding Desk et les quatre espaces](/fr/guide/sliding-desk)
- [Coordinateur intégré et HQ](/fr/guide/coordinator)
- [Téléchargements et Releases (EN)](/guide/downloads)
- [Référence CLI (EN)](/guide/cli)
- [Architecture C4](/architecture/) · [Spécifications OpenSpec](/specs/) · [Décisions ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
