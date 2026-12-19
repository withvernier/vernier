# Sliding Desk와 4가지 공간

**Sliding Desk**(`http://127.0.0.1:8791/`)는 고정 사이드바나 복잡한 브라우저 탭 없이 설계된 Vernier의 로컬 의사결정 콕핏입니다. 작업, diff, 계획, ADR, C4 컴포넌트가 왼쪽에서 오른쪽으로 슬라이딩 시트로 펼쳐지며, 번호가 매겨진 세로 스파인이 탐색 맥락을 유지합니다.

설계 배경은 [핵심 개념 개요(EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015)를 참고하세요.

## Vernier의 4가지 공간

열려 있는 시트 흐름을 잃지 않고 4가지 작업 공간을 즉시 오갈 수 있습니다.

| 공간 | 역할 | 여는 방법 |
| :--- | :--- | :--- |
| **Desk(Sliding Desk)** | Stream, Task, Diff, Plan, ADR, C4를 가로로 전개하는 기본 캔버스. 고정 앵커와 우측 **Links** 레일 제공 | 기본 화면(`H` Stream 포커스, `O` Exposé, `S` Today) |
| **HQ(코디네이터)** | MWIS 기반 병렬 에이전트 웨이브, `suggest` / `armed` / `paused` 모드, 실시간 로그, Action Cards | 상단 바 코디네이터 필([가이드](/ko/guide/coordinator)) |
| **Knowledge(지식)** | 버전 관리 OpenSpec 카탈로그, ADR 레지스트리, 대화형 C4 맵, 하이브리드 검색 | `B` |
| **Graph(RealityGraph)** | 5개 컨텍스트 계층을 연결하는 이중 렌즈 실시간 그래프(`V`로 렌즈 전환) | `G` |

## Stream, 고정 앵커, Collision Radar

- **3개의 명확한 레인:** 맨 왼쪽 **Stream**은 **Awaiting Decision**(직접 판단이 필요한 A1–A4 항목만 표시), **External Signals**(격리된 `.eml`, Jira, 외부 AI 노트 및 `Git · main` 직접 커밋), **Recently in main**(`git_proof`로 검증된 커밋)을 분리합니다.
- **고정 앵커(Anchor):** 시트가 6개를 넘어도 1번 시트는 밀려나지 않고 중간의 오래된 시트만 접힙니다. `1`–`6` 키나 세로 스파인 클릭으로 빠르게 이동합니다.
- **Links 레일과 Collision Radar:** 활성 시트 오른쪽에 우선순위가 높은 최대 7개 링크를 표시하며, 병렬 작업이나 `Git · main`과의 파일 충돌(`concurrent_touch`)을 포함한 `≠ Divergences`를 최상단에 고정합니다.

## 이중 렌즈 RealityGraph(`G`)

`G` 키로 **RealityGraph**를 열고 `V` 키로 두 가지 결정론적 렌즈를 전환합니다(표준 `Tab` 포커스 이동은 유지됩니다):

1. **Desk Horizon(기본):** 열려 있는 시트 경로를 강조 표시하고 1-hop 이웃과 흐리게 처리된 2-hop 지평을 보여줍니다(`<= 20` 노드, `<= 35` 엣지).
2. **Layer Map(`V`):** `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / ≠` 5개 열로 정렬해 복잡한 그래프 얽힘을 방지합니다.

노드를 클릭하면 해당 시트를 데스크 오른쪽에 붙이고 캔버스로 복귀하며, `Shift + 클릭`은 그래프를 유지한 채 트레일에 추가합니다.

## A0–A4 단계별 승인 및 로컬 병합

| 단계 | 책임과 동작 |
| :--- | :--- |
| **A0** | 자동 결정론적 검증: `tree_sha` 일치, `PreToolUse` 쓰기 범위, 시크릿 스캔, `test-guard`, 격리 `evaluate`. |
| **A1** | 정보 부족이나 경로 추가가 필요할 때 에이전트가 보내는 확인 요청(`vrn agent ask`). |
| **A2** | OpenSpec 계획(허용 경로 및 필수 시나리오) 승인과 diff 및 검증 증거 기반의 파트별 독립 수락. |
| **A3** | 핵심 아키텍처 또는 계약 변경 에스컬레이션. 의존 작업을 즉시 중단하고 명시적 결정을 기다립니다. |
| **A4** | 명시적 로컬 병합: 파트 수락만으로 `main`에 자동 병합되지 않으며, 모든 파트 완료 후 오퍼레이터가 fast-forward 또는 비접촉 `git merge-tree` 병합을 실행합니다. |

주요 단축키: `P`(계획), `D`(diff), `A`(승인), `R`(반려), `T`(라이트/다크 테마), `Esc`(오버레이 닫기).

## 관련 문서

- [시작하기](/ko/guide/getting-started)
- [내장 코디네이터와 HQ](/ko/guide/coordinator)
- [다운로드(EN)](/guide/downloads) · [C4 아키텍처](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
