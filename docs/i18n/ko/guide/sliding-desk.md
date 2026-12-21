# Sliding Desk와 4가지 공간

**Sliding Desk**(`http://127.0.0.1:8791/`)는 고정 사이드바나 복잡한 브라우저 탭 없이 설계된 Vernier의 로컬 의사결정 콕핏입니다. 작업, diff, 계획, ADR, C4 컴포넌트가 왼쪽에서 오른쪽으로 슬라이딩 시트로 펼쳐지며, 번호가 매겨진 세로 스파인이 탐색 맥락을 유지합니다.

설계 배경은 [핵심 개념 개요(EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015), [ADR-0025](/adr/ADR-0025), [ADR-0029](/adr/ADR-0029)를 참고하세요.

## Vernier의 4가지 공간과 네이티브 검색

열려 있는 시트 흐름을 잃지 않고 4가지 작업 공간, macOS 네이티브 Spotlight, Stream 필터를 즉시 오갈 수 있습니다.

| 공간 | 역할 | 여는 방법 |
| :--- | :--- | :--- |
| **Desk(Sliding Desk)** | Stream, Task, Diff, Plan, ADR, C4를 가로로 전개하는 기본 캔버스. 고정 앵커와 우측 **Links** 레일 제공 | 기본 화면(`H` Stream 포커스, `O` Exposé) |
| **코디네이터 채팅** | Chief 코디네이터와의 실시간 대화, 입력창 위 실시간 에이전트 독, 세션 레일, 전역 설정([가이드](/ko/guide/coordinator)) | `M` 또는 `S` |
| **Knowledge(지식)** | 버전 관리 OpenSpec 카탈로그, ADR 레지스트리, 대화형 C4 맵, 컨텍스트 존 | `B` |
| **Graph(RealityGraph)** | 5개 컨텍스트 계층을 연결하는 이중 렌즈 실시간 그래프(`V`로 렌즈 전환) | `G` |
| **검색(Spotlight / Stream / CLI)** | 어느 창 위에서나 열리는 macOS 네이티브 Spotlight(작업·문서·코드·명령), Stream 필터 `/`, `vrn agent search` | `⌃⌥Space` / `⌥⌘K`(macOS), `/`(Stream 필터) |

## macOS 네이티브 Spotlight, Stream 필터와 상단 바 전역 설정

- **macOS 네이티브 Spotlight, Stream 필터 및 CLI:** 중복되던 브라우저 `Cmd+K` 오버레이는 제거되었습니다. macOS에서는 `⌃⌥Space` / `⌥⌘K`로 `Vernier.app`의 네이티브 Spotlight 패널을 열어 내장 PostgreSQL 17 로컬 검색([ADR-0026](/adr/ADR-0026))을 `#`(작업), `@`(ADR·OpenSpec·C4 등 문서), `/`(코드), `>`(명령) 접두사로 바로 좁힐 수 있으며, 브라우저에서는 `/`로 Stream을 필터링하고 CLI에서는 `vrn agent search`를 사용합니다.
- **상단 바의 전역 설정 버튼:** 제어 수준 전환기(`A0 | A1 | A2 | A3 | A4`) 옆의 전역 **설정** 버튼을 누르면 **제어**, **러너**, **저널** 3개 탭으로 구성된 설정 창이 열립니다.

## 작업 카드, 깔끔한 Diff 시트, 교차 없는 흐름 연결

- **정돈된 작업 카드 구조:** 작업 설명 아래에 접고 펼칠 수 있는 5개의 중립 카드(**계획**, **결과**, **검증 및 로그**, **변경된 파일**, **기록**)가 배치되어 진행 상황을 차분하게 확인할 수 있습니다.
- **깔끔한 Diff 시트:** 불필요한 중첩 테두리 없이 파일 변경 내용과 결정론적 **A0** 시나리오 검증 증거를 명확하게 대조합니다.
- **교차하는 호가 없는 실시간 흐름 연결:** 열린 시트 사이의 관계선이 서로 겹치거나 교차하지 않도록 정리되며, 스파인(`1`-`6`)이나 드래그로 시트 순서를 바꿔도 자연스럽게 이어집니다.

## Stream, 고정 앵커, Collision Radar

- **3개의 명확한 레인:** 맨 왼쪽 **Stream**은 **Awaiting Decision**(직접 판단이 필요한 A1–A4 항목만 표시), **External Signals**(격리된 `.eml`, Jira, 외부 AI 노트 및 `Git · main` 직접 커밋), **Recently in main**(`git_proof`로 검증된 커밋)을 분리합니다.
- **고정 앵커(Anchor):** 시트가 6개를 넘어도 1번 시트는 밀려나지 않고 중간의 오래된 시트만 접힙니다. `1`–`6` 키나 세로 스파인 클릭으로 빠르게 이동합니다.
- **Links 레일과 Collision Radar:** 활성 시트 오른쪽에 우선순위가 높은 링크를 표시하며, 병렬 작업이나 `Git · main`과의 파일 충돌(`concurrent_touch`, [ADR-0016](/adr/ADR-0016))을 포함한 `!= Divergences`를 최상단에 고정합니다.

## 이중 렌즈 RealityGraph(`G`)

`G` 키로 **RealityGraph**를 열고 `V` 키로 두 가지 결정론적 렌즈를 전환합니다(표준 `Tab` 포커스 이동은 유지됩니다):

1. **Desk Horizon(기본):** 열려 있는 시트 경로를 강조 표시하고 1-hop 이웃과 흐리게 처리된 2-hop 지평을 보여줍니다(`<= 20` 노드, `<= 35` 엣지).
2. **Layer Map(`V`):** `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / !=` 5개 열로 정렬해 복잡한 그래프 얽힘을 방지합니다.

노드를 클릭하면 해당 시트를 데스크 오른쪽에 붙이고 캔버스로 복귀하며, `Shift + 클릭`은 그래프를 유지한 채 트레일에 추가합니다.

## 누적 제어 수준(`Control Level A0..A4`)

상단 바와 설정 창의 제어 수준은 단일 누적 스케일 **A0..A4**([ADR-0029](/adr/ADR-0029))를 따릅니다. 결정론적 **A0** 기계 검증(`Evaluator`, `tree_sha`, `PreToolUse`, 시크릿 스캔, `test-guard`, `reflexion`, `erosion`)은 **모든 수준에서 항상 필수**입니다.

| 단계 | 책임과 누적 위임 범위 |
| :--- | :--- |
| **A0** *(기본값)* | 결정론적 기계 검증만 자동 실행되며, **A1–A4**의 모든 결정은 오퍼레이터가 직접 승인합니다. |
| **A1** | 일상적인 확인 요청(`vrn agent ask`)과 저위험 내부 제안을 서버 검증 하에 Chief 코디네이터에게 위임하며 1클릭 Override를 제공합니다. **A2–A4**는 오퍼레이터가 담당합니다. |
| **A2** | **A1**에 더해 계획 승인 및 **A0** 검증 100% 통과 저위험 제출(`<= 350 LOC`)의 자동 수락을 위임합니다. **A3**와 **A4**는 여전히 오퍼레이터 전용입니다. |
| **A3** | 오퍼레이터가 명시적으로 **A3**를 선택한 경우, **A3** 게이트(중요 차단 결정, 고위험 diff, 보호 보안 경계, `> 350 LOC`, IFC 테인트, 격리 입력)도 위임됩니다. **A0** 기계 검증과 1클릭 Override는 유지되며, **A4** 병합은 오퍼레이터 전용으로 남습니다. |
| **A4** | **A3**에 더해 `main`으로의 로컬 Git 병합(fast-forward 또는 비접촉 `git merge-tree`)까지 위임합니다. 필수 **A0** 검증, 깨끗한 대상 브랜치, 거부권(Veto) 대기 창, 1클릭 Undo로 보호됩니다. |

주요 단축키: `⌃⌥Space` / `⌥⌘K`(macOS 네이티브 Spotlight), `/`(Stream 필터), `M` / `S`(코디네이터 채팅 / 오늘), `P`(계획), `D`(diff), `A`(승인), `R`(반려), `T`(라이트/다크 테마), `Esc`(오버레이 닫기).

## 관련 문서

- [시작하기](/ko/guide/getting-started)
- [코디네이터 채팅 및 에이전트 관리](/ko/guide/coordinator)
- [다운로드(EN)](/guide/downloads) · [C4 아키텍처](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
