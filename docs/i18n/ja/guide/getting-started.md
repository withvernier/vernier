# Vernier クイックスタート

このガイドでは、Vernier のインストールと SHA-256 チェックサム検証、リポジトリへ隠し書き込みを行わない静かな読み取り専用の初回起動、ゼロ設定のデモ起動（`vrn demo --open`）、および実際の Git ワークスペースをローカルコックピットへ接続する手順を説明します。

## 前提条件

- **macOS または Linux** と **Git 2.38+**（非接触の 3-way `git merge-tree` マージに必要）。
- **PostgreSQL 17** を事前に `PATH` へ手動インストールする必要はありません。`vrn demo` と `vrn-desk` は既存の PostgreSQL 17 を自動検出し、クリーンな環境では SHA-256 検証済みのポータブルランタイムを `~/.vernier/runtime/` に取得します（[ADR-0019](/adr/ADR-0019)）。システム上の PostgreSQL 17 を強制する場合は `--pg-mode system` または `VRN_PG_MODE=system` を指定します。

## インストールとチェックサム検証

### リリースインストーラーを使用する場合

最新の [GitHub Releases](https://github.com/withvernier/vernier/releases) から `install.sh` を取得し、内容を確認してから実行します。スクリプトは `checksums.txt` に基づいて全バイナリの SHA-256 を検証し、`vrn` と `vrn-desk` を `~/.local/bin` に配置します。

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
vrn setup
```

### GitHub CLI でバージョン固定ダウンロードと手動検証

空のディレクトリで以下を実行します（Apple Silicon macOS の例。他環境では `darwin-arm64` を `darwin-amd64`、`linux-amd64`、`linux-arm64` に置き換えてください）：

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

ソースビルド手順（Go 1.26.10+、Bun、Make）や macOS ネイティブ版 `Vernier.app` については、[ダウンロード（EN）](/guide/downloads) および [macOS アプリ（EN）](/guide/macos-app) を参照してください。

## 静かな読み取り専用の初回起動とオンボーディング

Vernier でリポジトリを開く操作は**厳密に読み取り専用**です。`Vernier.app` も `vrn-desk` も、明示的な承認なしに隠しファイルを作成したり、`.gitignore` を書き換えたり、フックを導入したりすることはありません（[ADR-0025](/adr/ADR-0025)）。

初回オンボーディングは次の 4 つのタブで段階的に進めます：

1. **外観（Appearance）：** UI 言語（9 言語対応）とライト／ダークテーマを選択します。
2. **環境（Environment）：** `vrn`・`vrn-agent`・`vrn-desk`、インストール済み CLI ランナー（`codex`、`claude`、`agy`）、Git、PostgreSQL 17、`vernier` スキルを診断します（`vrn setup` / `vrn doctor`）。
3. **リポジトリ（Repository）：** 書き込み前に変更内容をプレビューし、共有 `.gitignore` を変更せず `.git/info/exclude` のみに除外ルールを書く安全なローカル専用モード、または OpenSpec と Git フックを導入するチームモードを選びます：
   ```sh
   vrn init --local-only --dry-run
   vrn init --local-only
   ```
4. **クイックスタート（Quickstart）：** デモサンドボックスの起動や最初のプロジェクト接続へすぐ進めます。

## ゼロ設定で `vrn demo --open` を試す

既存リポジトリを変更せず、サンプルタスク・差分・隔離データが入ったローカルデモをポート `8792`（データ保存先 `~/.vernier-demo`）で起動します：

```sh
vrn demo --open
```

主なオプション：

- `--reset`：デモ用データベースとサンプル Git リポジトリを初期化します。
- `--port N` / `--data DIR`：ポート番号とデータ保存先を変更します。
- `--pg-mode auto|system|managed`：PostgreSQL 17 の検出・取得モードを選択します。

## 実際の Git ワークスペースを接続する

デモで流れを確認したら、対象プロジェクトのルートでまず書き込みなしのプレビューを確認し、ローカル専用モードまたはチームモードを選んでポート `8791` で本体を起動します：

```sh
# 1. 書き込みなしのプレビュー
vrn init --local-only --dry-run

# 2a. ローカル専用モード（.git/info/exclude のみ）または 2b. チームモード（OpenSpec + Git フック）
vrn init --local-only
# vrn init --git-hooks

# 3. メイン Desk の起動
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

別ターミナルで環境診断を行い、受信トレイを開きます（または `M` キーで開くコーディネーターチャットから直接ワーカーを起動できます）：

```sh
vrn doctor
vrn open inbox
```

接続後のエージェントは常に独立した `.worktrees/` で作業し、編集前に `vrn agent check-write` で許可パスを確認し、提出する `HEAD` コミットに対して読み取り専用の `vrn agent evaluate` で独立した検証証跡を記録します。

## 次のステップ

- [Sliding Desk と 4 つの空間](/ja/guide/sliding-desk)
- [コーディネーターチャットとエージェント管理](/ja/guide/coordinator)
- [ダウンロード（EN）](/guide/downloads)
- [CLI リファレンス（EN）](/guide/cli)
- [C4 アーキテクチャ](/architecture/) · [OpenSpec 仕様](/specs/) · [ADR 一覧](/adr/) · [GitHub](https://github.com/withvernier/vernier)
