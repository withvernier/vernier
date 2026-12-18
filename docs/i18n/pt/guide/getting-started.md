# Primeiros passos com o Vernier

Este guia mostra como instalar o Vernier com verificação de checksum SHA-256, testar a demonstração sem configuração via `vrn demo --open` e conectar um repositório Git real ao cockpit local de decisões.

## Pré-requisitos

- **macOS ou Linux** com **Git 2.38+** (necessário para merges 3-way sem contato via `git merge-tree`).
- Não é necessário instalar **PostgreSQL 17** manualmente no `PATH` para começar: `vrn demo` e `vrn-desk` detectam uma instalação existente ou baixam um runtime portátil do PostgreSQL 17 verificado por SHA-256 em `~/.vernier/runtime/` ([ADR-0019](/adr/ADR-0019)). Para exigir o PostgreSQL 17 do sistema, use `--pg-mode system` ou `VRN_PG_MODE=system`.

## Instalação e verificação de checksum

### Instalador oficial do GitHub Releases

Baixe o `install.sh` da versão mais recente em [GitHub Releases](https://github.com/withvernier/vernier/releases) e inspecione o script antes de executar. Ele valida o hash SHA-256 de cada binário contra `checksums.txt` e instala `vrn` e `vrn-desk` em `~/.local/bin`:

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
vrn setup
```

### Baixar uma versão fixada via GitHub CLI

Execute o bloco abaixo em um diretório vazio (exemplo para macOS Apple Silicon; troque `darwin-arm64` por `darwin-amd64`, `linux-amd64` ou `linux-arm64` conforme o sistema):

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

Para compilar a partir do código-fonte (Go 1.26.10+, Bun e Make) ou usar o aplicativo nativo macOS `Vernier.app`, consulte [Downloads (EN)](/guide/downloads) e [App nativo macOS (EN)](/guide/macos-app).

## Testar a demo sem configuração (`vrn demo --open`)

Explore o Sliding Desk com tarefas, diffs e mensagens em quarentena de exemplo sem alterar seus repositórios de trabalho. O comando abaixo inicia uma instância isolada na porta `8792` (dados em `~/.vernier-demo`):

```sh
vrn demo --open
```

Opções úteis:

- `--reset`: recria do zero o banco de demonstração e o repositório Git de exemplo.
- `--port N` / `--data DIR`: personaliza a porta e o diretório de dados.
- `--pg-mode auto|system|managed`: controla a origem do runtime PostgreSQL 17.

## Conectar um repositório Git real

Após testar a sandbox, execute os comandos de operador na raiz do seu repositório Git para inicializar o OpenSpec, instalar os hooks de Git e agentes e iniciar o Desk principal na porta `8791`:

```sh
vrn init --git-hooks
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

Em um segundo terminal dentro do mesmo repositório, verifique o ambiente e abra a caixa de entrada:

```sh
vrn doctor
vrn open inbox
```

A partir daí, cada agente trabalha em seu próprio `.worktrees/`, valida o escopo de escrita com `vrn agent check-write` e gera evidências independentes sobre o commit `HEAD` exato com `vrn agent evaluate`.

## Próximos passos

- [Sliding Desk e os quatro espaços](/pt/guide/sliding-desk)
- [Coordenador integrado e HQ](/pt/guide/coordinator)
- [Downloads e Releases (EN)](/guide/downloads)
- [Referência CLI (EN)](/guide/cli)
- [Arquitetura C4](/architecture/) · [Especificações OpenSpec](/specs/) · [Decisões ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
