# Vernier 快速开始

本指南帮助你安装 Vernier、通过 SHA-256 校验验证发行包完整性、完成无隐藏写入的只读首次进入、在零配置沙盒中运行 `vrn demo --open`，并将真实 Git 工作区接入本地决策工作台。

## 前置条件

- **macOS 或 Linux**，安装 **Git 2.38+**（用于无接触三方 `git merge-tree` 合并）。
- 无需手动将 **PostgreSQL 17** 安装到 `PATH`：`vrn demo` 与 `vrn-desk` 会自动探测已有 PostgreSQL 17，或在隔离模式下下载经 SHA-256 校验的便携式运行时至 `~/.vernier/runtime/`（参见 [ADR-0019](/adr/ADR-0019)）。如需强制使用系统 PostgreSQL 17，可传入 `--pg-mode system` 或设置 `VRN_PG_MODE=system`。

## 安装与校验

### 通过官方安装脚本安装

从最新 [GitHub Releases](https://github.com/withvernier/vernier/releases) 下载安装脚本并在执行前审阅内容。脚本会对照 `checksums.txt` 验证每个二进制文件的 SHA-256 校验和，并将 `vrn` 与 `vrn-desk` 安装到 `~/.local/bin`：

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
vrn setup
```

### 使用 GitHub CLI 下载固定版本并手动校验

在空目录中运行以下命令（macOS Apple Silicon 示例；其他平台可将 `darwin-arm64` 替换为 `darwin-amd64`、`linux-amd64` 或 `linux-arm64`）：

```sh
(
  set -eu
  platform=darwin-arm64
  gh release download v0.7.0 -R withvernier/vernier \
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

更多平台、从源码构建（Go 1.26.10+、Bun、Make）以及原生 macOS `Vernier.app` 安装包说明，请查看 [下载与发布（EN）](/guide/downloads) 与 [macOS 原生应用（EN）](/guide/macos-app)。

## 只读首次进入与四标签页引导

在 Vernier 中打开任意仓库默认保持**严格只读**：未经明确确认，`Vernier.app` 与 `vrn-desk` 均不会写入隐藏文件、修改 `.gitignore` 或安装钩子（参见 [ADR-0025](/adr/ADR-0025)）。

引导向导将初始化拆分为四个清晰标签页：

1. **外观（Appearance）：** 选择界面语言（支持 9 种语言）及浅色或深色主题。
2. **环境（Environment）：** 检测 `vrn`、`vrn-agent`、`vrn-desk`、本机 CLI 运行器（`codex`、`claude`、`agy`）、Git、PostgreSQL 17 以及 `vernier` 技能状态（`vrn setup` / `vrn doctor`）。
3. **仓库（Repository）：** 写入前先完整预览变更列表，可选择安全的本地模式（仅将忽略规则写入 `.git/info/exclude`，不触碰团队共享的 `.gitignore`），或包含 OpenSpec 与受管 Git 钩子的团队模式：
   ```sh
   vrn init --local-only --dry-run
   vrn init --local-only
   ```
4. **快速开始（Quickstart）：** 一键进入演示沙盒或连接首个工作仓库。

## 零配置体验 `vrn demo --open`

无需改动任何工作仓库，运行以下命令即可在端口 `8792` 启动隔离演示环境（数据目录 `~/.vernier-demo`），并在浏览器中打开 Sliding Desk：

```sh
vrn demo --open
```

常用参数：

- `--reset`：清空并重建演示数据库与示例 Git 仓库。
- `--port N` / `--data DIR`：指定自定义端口与数据目录。
- `--pg-mode auto|system|managed`：控制 PostgreSQL 17 运行时来源。

## 接入真实 Git 工作区

完成沙盒体验后，在工作仓库根目录先执行无写入预览，再根据需要选择本地模式或团队模式，最后在端口 `8791` 启动主工作台：

```sh
# 1. 无写入预览
vrn init --local-only --dry-run

# 2a. 本地模式（仅写入 .git/info/exclude）或 2b. 团队模式（OpenSpec + Git 钩子）
vrn init --local-only
# vrn init --git-hooks

# 3. 启动主工作台
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

在第二个终端中运行健康检查并打开收件箱（也可直接按 `M` 打开协调器对话并从界面启动工作代理）：

```sh
vrn doctor
vrn open inbox
```

接入后，所有 AI 代理都在独立 `.worktrees/` 中执行，必须通过 `vrn agent check-write` 校验写入边界，并针对精确 `HEAD` 提交运行只读 `vrn agent evaluate` 以生成独立测试证据。

## 下一步

- [Sliding Desk 与四个核心空间](/zh/guide/sliding-desk)
- [协调器对话与代理管理](/zh/guide/coordinator)
- [下载与发布（EN）](/guide/downloads)
- [CLI 命令参考（EN）](/guide/cli)
- [C4 架构图](/architecture/) · [OpenSpec 规范](/specs/) · [ADR 决策记录](/adr/) · [GitHub 仓库](https://github.com/withvernier/vernier)
