# Vernier 시작하기

이 가이드는 SHA-256 체크섬 검증을 포함한 Vernier 설치 방법, 설정 없는 데모 실행(`vrn demo --open`), 그리고 실제 Git 워크스페이스를 로컬 의사결정 콕핏에 연결하는 절차를 안내합니다.

## 사전 요구 사항

- **macOS 또는 Linux** 및 **Git 2.38+**(비접촉 3-way `git merge-tree` 병합에 필요).
- 시작하기 위해 **PostgreSQL 17**을 수동으로 `PATH`에 설치할 필요는 없습니다. `vrn demo`와 `vrn-desk`는 기존 PostgreSQL 17을 자동 감지하거나, 클린 환경에서 SHA-256 검증을 거친 포터블 런타임을 `~/.vernier/runtime/`에 내려받습니다([ADR-0019](/adr/ADR-0019)). 시스템 PostgreSQL 17만 사용하려면 `--pg-mode system` 또는 `VRN_PG_MODE=system`을 지정하세요.

## 설치 및 체크섬 검증

### 공식 릴리스 설치 스크립트

최신 [GitHub Releases](https://github.com/withvernier/vernier/releases)에서 `install.sh`를 내려받아 내용을 확인한 뒤 실행합니다. 스크립트는 `checksums.txt`를 기준으로 모든 바이너리의 SHA-256을 검증하고 `vrn`과 `vrn-desk`를 `~/.local/bin`에 설치합니다.

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
vrn setup
```

### GitHub CLI로 고정 버전 다운로드 및 수동 검증

빈 디렉터리에서 아래 명령을 실행하세요(Apple Silicon macOS 기준이며, 다른 플랫폼은 `darwin-arm64`를 `darwin-amd64`, `linux-amd64`, `linux-arm64`로 변경):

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

소스 빌드 방법(Go 1.26.10+, Bun, Make)과 네이티브 macOS 앱 `Vernier.app` 설치는 [다운로드(EN)](/guide/downloads) 및 [macOS 앱(EN)](/guide/macos-app)에서 확인할 수 있습니다.

## 설정 없이 `vrn demo --open` 체험하기

기존 저장소를 건드리지 않고 포트 `8792`(데이터 경로 `~/.vernier-demo`)에서 샘플 작업, diff, 격리 메시지가 포함된 로컬 데모를 즉시 실행할 수 있습니다.

```sh
vrn demo --open
```

주요 플래그:

- `--reset`: 데모 데이터베이스와 예제 Git 저장소를 초기화합니다.
- `--port N` / `--data DIR`: 포트 번호와 데이터 저장 경로를 변경합니다.
- `--pg-mode auto|system|managed`: PostgreSQL 17 런타임 모드를 지정합니다.

## 실제 Git 워크스페이스 연결

샌드박스 체험을 마친 뒤 작업 저장소 루트에서 다음 오퍼레이터 명령을 실행해 OpenSpec과 Git/에이전트 훅을 초기화하고 포트 `8791`로 기본 Desk를 시작합니다.

```sh
vrn init --git-hooks
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

다른 터미널에서 환경을 점검하고 인박스를 엽니다.

```sh
vrn doctor
vrn open inbox
```

연결 후 모든 AI 에이전트는 독립된 `.worktrees/`에서 작업하며, 수정 전 `vrn agent check-write`로 허용 경로를 검증하고 제출할 `HEAD` 커밋에 대해 읽기 전용 `vrn agent evaluate`로 독립 검증 증거를 기록합니다.

## 다음 단계

- [Sliding Desk와 4가지 공간](/ko/guide/sliding-desk)
- [내장 코디네이터와 HQ](/ko/guide/coordinator)
- [다운로드 및 릴리스(EN)](/guide/downloads)
- [CLI 레퍼런스(EN)](/guide/cli)
- [C4 아키텍처](/architecture/) · [OpenSpec 명세](/specs/) · [ADR 목록](/adr/) · [GitHub](https://github.com/withvernier/vernier)
