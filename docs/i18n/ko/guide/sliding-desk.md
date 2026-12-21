# Sliding Desk와 작업 공간

**Sliding Desk**(`http://127.0.0.1:8791/`)는 고정 사이드바나 복잡한 브라우저 탭 없이 설계된 Vernier의 로컬 의사결정 콕핏입니다. 작업, diff, 계획, ADR, C4 컴포넌트가 왼쪽에서 오른쪽으로 슬라이딩 시트로 펼쳐지며, 번호가 매겨진 세로 스파인이 탐색 맥락을 유지합니다. **12가지 적응형 OKLCH 테마**(라이트 5종 + 다크 7종, WCAG AA+)와 **9개 언어**를 지원합니다.

설계 배경은 [핵심 개념 개요(EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015), [ADR-0025](/adr/ADR-0025), [ADR-0029](/adr/ADR-0029), [ADR-0045](/adr/ADR-0045)를 참고하세요.

## 작업 공간, '오늘의 시프트'와 네이티브 검색

열려 있는 시트 흐름을 잃지 않고 각 작업 공간, **오늘의 시프트(`S`)**, macOS 네이티브 Spotlight, Stream 필터를 즉시 오갈 수 있습니다.

| 공간 / 오버레이 | 역할 | 여는 방법 |
| :--- | :--- | :--- |
| **Desk(Sliding Desk)** | Stream, Task, Diff, Plan, ADR, C4를 가로로 전개하는 기본 캔버스. 고정 앵커와 우측 **Links** 레일 제공 | 기본 화면(`H` Stream 포커스, `O` Exposé) |
| **코디네이터 채팅** *(`AgentChatOverlay`)* | Chief 코디네이터와의 대화, `Wave Plan Preview`가 포함된 실시간 에이전트 독(`ChatLiveAgentsDock`), 세션 레일, 전역 설정([가이드](/ko/guide/coordinator)) | `M` |
| **오늘의 시프트** *(`TodayShiftOverlay`)* | 병렬 실행 및 커밋 그래프, `Review Fatigue`(`TodayShiftOversight`), `Hedwig` 보정, 1클릭 작업 생성을 지원하는 **시프트 주요 마찰 원인**(`TodayShiftFriction`) | `S` |
| **Knowledge** *(`KnowledgeOverlay`)* | OpenSpec 카탈로그, **16개 시스템 불변식 `INV-001..INV-016`** 라이브 카드([ADR-0044](/adr/ADR-0044)), ADR 레지스트리, 대화형 C4 맵, 컨텍스트 존 | `B` |
| **Graph** *(`GraphOverlay` / RealityGraph)* | `Working-Set Dual Projection`([ADR-0045](/adr/ADR-0045)), `Code Pin` 내장 우측 `Node Inspector`(`340 px`), 플로팅 HUD, `Kind Lens` | `G` |
| **검색(Spotlight / Stream / CLI)** | macOS 네이티브 Spotlight(작업·문서·코드·명령), Stream 필터 `/`, `vrn agent search` | `⌃⌥Space` / `⌥⌘K`(macOS), `/`(Stream 필터) |

## 네이티브 Spotlight, OKLCH 테마 및 전역 설정

- **macOS 네이티브 Spotlight, Stream 필터 및 CLI:** macOS에서는 `⌃⌥Space` / `⌥⌘K`로 내장 PostgreSQL 17 검색([ADR-0026](/adr/ADR-0026))을 `#`(작업), `@`(문서), `/`(코드), `>`(명령) 접두사로 빠르게 조회하며, 브라우저에서는 `/`로 Stream을 필터링하고 CLI에서는 `vrn agent search`를 사용합니다.
- **전역 설정, 12가지 테마 및 대화상자 포커스:** 상단 바에 제어 수준 전환기(`A0 | A1 | A2 | A3 | A4`), 전역 **설정**(**제어**, **러너**, **저널**), **12가지 적응형 OKLCH 테마**(라이트 5 + 다크 7, WCAG AA+)가 배치되어 있습니다. `DeskApproveDialog`와 `BatchMergeDialog`는 초기 포커스가 확인 버튼에 놓여 `Enter`로 확정, `Esc`로 취소할 수 있습니다.

## 작업 카드, `DiffSheet` 및 교차 없는 흐름 연결

- **정돈된 작업 카드 구조:** 작업 설명 아래에 접고 펼칠 수 있는 5개의 중립 카드(**계획**, **결과**, **검증 및 로그**, **변경된 파일**, **기록**)가 배치됩니다.
- **구조화된 `DiffSheet`([ADR-0034](/adr/ADR-0034), [ADR-0036](/adr/ADR-0036)):**
  - **Architectural Flow Order:** 파일을 `contracts -> domain -> adapters -> tests -> other` 순서로 정렬하고 생성된 노이즈 파일을 자동 숨김 처리합니다.
  - **`Intent vs. Diff Drift` 배너 및 빠른 필터:** 승인된 계획 경로와 실제 diff를 비교하며 **`전체`**, **`계획 외`**, **`고위험`**, **`코드만`**, **`생존 뮤턴트`** 칩으로 즉시 필터링합니다.
  - **키보드 탐색 및 생존 뮤턴트 강조:** **`[`** / **`]`** 키로 표시된 파일 간을 이동하며, `l4_mutation_failed` 발생 시 요약 정보와 diff 내부의 행 단위 생존 뮤턴트 강조를 표시합니다.
- **교차 없는 실시간 흐름 연결:** 스파인(`1`-`6`)이나 드래그로 순서를 바꿔도 시트 간 관계선이 자연스럽게 유지됩니다.

## 오늘의 시프트(`S`, `TodayShiftOverlay`)

**`S`** 키로 코디네이터 채팅(`M`)과 분리된 **`TodayShiftOverlay`**를 열 수 있습니다.

- **병렬 실행 및 커밋 차트:** 시프트 동안의 동시 워커 활동과 `main`에 반영된 커밋 추이를 시각화합니다.
- **`Review Fatigue`(`TodayShiftOversight`) 및 `Hedwig` 보정([ADR-0043](/adr/ADR-0043)):** 리뷰 피로도를 추적하고, 12시간 `A0–A4` 신뢰 보정을 상단 바 대신 `TodayShiftOverlay` 안에 배치합니다.
- **주요 마찰 원인(`TodayShiftFriction`):** 반복 반려, `A0` 실패, 충돌을 카테고리 및 C4 컴포넌트별로 묶어 보여주며 1클릭으로 후속 작업을 생성할 수 있습니다.

## Stream, `KnowledgeOverlay`(`B`), `C4NodeSheet`, `GraphOverlay`(`G`)

- **Stream, 고정 앵커 및 Collision Radar:** **Stream**은 **Awaiting Decision**, **External Signals**(`Git · main` 포함), **Recently in main**을 분리하고 1번 시트를 앵커로 고정합니다. 우측 **Links** 레일은 `defaultLensForNode`로 렌즈를 자동 선택하며 `!= Divergences`([ADR-0016](/adr/ADR-0016))를 최상단에 고정합니다.
- **16개 시스템 불변식 라이브 카드(`INV-001..INV-016`, [ADR-0044](/adr/ADR-0044)):** `KnowledgeOverlay`(`B`)와 `C4NodeSheet`에서 검증 상태를 확인하고 해당 테스트 파일과 OpenSpec 명세로 바로 이동할 수 있습니다.
- **`GraphOverlay`(`G`, [ADR-0045](/adr/ADR-0045)):**
  - **`Working-Set Dual Projection`:** 기본적으로 진행 중인 작업에 초점을 맞추고 숨겨진 노드 수 배지와 활성 시드가 없을 때의 정직한 빈 상태(전체 그래프 전환 포함)를 제공합니다.
  - **우측 `Node Inspector`(`340 px`) 및 플로팅 HUD:** 노드 클릭 시 **`Code Pin`(`PinnedCodeExcerpt`)**이 내장된 인스펙터가 열리며 `drag-to-pan`, `Cmd/Ctrl+wheel` 줌, 플로팅 HUD(`Zoom/Fit/Legend`), `defaultLensForNode` + **`Kind Lens`**, `V` 키(**Desk Horizon** / **Layer Map** 전환)를 지원합니다.

## 누적 제어 수준(`Control Level A0..A4`)

제어 수준은 단일 누적 스케일 **A0..A4**([ADR-0029](/adr/ADR-0029))를 따르며, 결정론적 **A0** 기계 검증(`Evaluator`, `tree_sha`, `PreToolUse`, 시크릿 스캔, `test-guard`, `reflexion`, `erosion`)은 **모든 수준에서 항상 필수**입니다.

| 단계 | 책임과 누적 위임 범위 |
| :--- | :--- |
| **A0** *(기본값)* | 결정론적 기계 검증만 자동 실행되며, **A1–A4**의 모든 결정은 오퍼레이터가 직접 승인합니다. |
| **A1** | 일상적인 확인 요청(`vrn agent ask`)과 저위험 내부 제안을 서버 검증 하에 위임하며 1클릭 Override를 제공합니다. **A2–A4**는 오퍼레이터가 담당합니다. |
| **A2** | **A1**에 더해 계획 승인 및 **A0** 검증 100% 통과 저위험 제출(`<= 350 LOC`)의 자동 수락을 위임합니다. **A3**·**A4**는 오퍼레이터 전용입니다. |
| **A3** | 오퍼레이터가 명시적으로 **A3**를 선택한 경우 **A3** 게이트(중요 결정, 고위험 diff, 보호 경계, `> 350 LOC`, IFC 테인트, 격리 입력)도 위임됩니다. **A0**와 1클릭 Override는 필수이며 **A4** 병합은 오퍼레이터 전용으로 남습니다. |
| **A4** | **A3**에 더해 필수 **A0** 검증, 깨끗한 대상 브랜치, 거부권 창, 1클릭 Undo로 보호되는 `main` 로컬 Git 병합을 위임합니다. |

주요 단축키: `⌃⌥Space` / `⌥⌘K`(Spotlight), `/`(Stream 필터), `M`(코디네이터 채팅), `S`(오늘의 시프트), `B`(Knowledge), `G`(Graph), `[` / `]`(시트 또는 `DiffSheet` 내 파일 이동), `P`(계획), `D`(diff), `A`(승인), `R`(반려), `T`(테마), `Esc`(닫기).

## 관련 문서

- [시작하기](/ko/guide/getting-started)
- [코디네이터 채팅 및 에이전트 관리](/ko/guide/coordinator)
- [다운로드(EN)](/guide/downloads) · [C4 아키텍처](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
