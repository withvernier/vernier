# 코디네이터 채팅 및 에이전트 관리

**코디네이터 채팅(`M`, `AgentChatOverlay`)**은 여러 AI 코딩 에이전트를 안전하게 병렬 오케스트레이션하는 Vernier의 제어 평면이며([ADR-0025](/adr/ADR-0025)), 시프트 분석·`Review Fatigue`·`Hedwig` 보정은 별도의 **오늘의 시프트(`S`, `TodayShiftOverlay`)**에 분리되어 있습니다. Chief 코디네이터와 대화하고 입력창 위의 **실시간 에이전트 독(`ChatLiveAgentsDock`)**에서 `Wave Plan Preview`와 실행 상태를 확인하며 전역 **설정**에서 정책을 조정하되, 모든 **A0–A4** 게이트, `PreToolUse`, `test-guard`, `ACP · Gatekeeper`가 유지됩니다.

전체 아키텍처는 [ADR-0021](/adr/ADR-0021), [ADR-0029](/adr/ADR-0029), [ADR-0035](/adr/ADR-0035), [ADR-0038](/adr/ADR-0038), [ADR-0041](/adr/ADR-0041), [ADR-0042](/adr/ADR-0042), [ADR-0043](/adr/ADR-0043), [핵심 개념 개요(EN)](/concepts/overview)를 참조하세요.

## 코디네이터 채팅(`M`)과 오늘의 시프트(`S`)

Sliding Desk 어디서든 **`M`**으로 **코디네이터 채팅(`AgentChatOverlay`)**, **`S`**로 **`TodayShiftOverlay`**([상세](/ko/guide/sliding-desk))를 엽니다.

- **실시간 스트리밍과 즉시 Stop:** 응답은 실시간으로 스트리밍되며 새로고침 이후에도 이어집니다. **Stop**을 누르면 프로세스를 즉시 중단하고 생성된 부분 응답을 기록에 유지합니다.
- **하단 실시간 에이전트 독(`ChatLiveAgentsDock`)과 `Wave Plan Preview`([ADR-0035](/adr/ADR-0035)):** 코디네이터 워커와 터미널 수동 실행(`vrn agent start`)을 한곳에 표시하며 인라인 로그와 1클릭 웨이브 실행을 지원합니다. `POST /api/waves/plan` 기반 대화형 **`Wave Plan Preview`**는 실행 전 결정론적 **DAG 레이어**(`Layer 1 -> Layer 2`), 경로 충돌(`exact` / `nested` / `glob`), 결합도가 높을 때의 순차 실행 권장, 접이식 **`Shared Convention Block`** 미리보기를 제공합니다.
- **세션 레일과 전역 설정:** 날짜별 그룹화·검색 레일과 상단 바 전역 **설정**(**제어**, **러너**(`acp` / **`ACP · Gatekeeper`** 지원), **저널**)을 제공합니다.

## MWIS 스케줄러, `BatchMergeDialog`, `BisectBatch`, `mergiraf`

- **MWIS 웨이브 스케줄러 및 DAG 레이어([ADR-0035](/adr/ADR-0035)):** 호환 파트(`schedule.compatible`), 대기 사유(`schedule.waiting`), 충돌 없는 DAG 레이어를 산출하며 부분 고유 인덱스(`coordinator_dispatch_active_uniq`)로 동일 `(task_key, part_key)`의 중복 실행을 차단합니다.
- **BLRD 미리보기 `BatchMergeDialog`, `BisectBatch`, `mergiraf`([ADR-0038](/adr/ADR-0038), [ADR-0041](/adr/ADR-0041), [ADR-0043](/adr/ADR-0043)):**
  - **BLRD 계획(`POST /api/git/merge-batch/plan`):** 배치 위험도를 평가해 안전한 하위 배치로 자동 분할합니다(초기 포커스는 확인 버튼: `Enter` 확정, `Esc` 취소).
  - **`O(log N)` 원인 이분 탐색(`BisectBatch`):** 배치 검증이 실패하면 엄격한 불변식 **`probe(Passed) == true`**를 유지하면서 `O(log N)` 단계로 원인 브랜치를 분리해 정상 브랜치만 반영합니다.
  - **구조적 3-way 병합(`mergiraf`, 옵트인):** `VRN_STRUCTURAL_MERGE=1` 설정 시 구문적으로 독립된 변경을 AST 수준에서 병합하고 필수 `A0` 검증을 다시 수행합니다.

## 디스패치 모드, 제어 수준 `A0..A4` 및 `Hedwig` 보정

| 모드 | 동작 방식 | 적합한 상황 |
| :--- | :--- | :--- |
| **`suggest`** *(기본값)* | 최적 웨이브와 `Wave Plan Preview`를 계산해 독에 표시하며 오퍼레이터 클릭 전에는 시작하지 않습니다. | 모든 웨이브를 직접 승인하는 일상 워크플로. |
| **`armed`** | `max_parallel`과 `wave_budget` 범위 내에서 호환 파트를 자동 실행하며 예산 소진 또는 `FailFastBreaker` 작동 시 이유를 알리고 일시정지합니다. | 준비된 독립 작업 묶음의 일괄 실행. |
| **`paused`** | 신규 디스패치를 중단하고 서킷 브레이커 작동 시 정확한 사유와 재설정 버튼을 표시합니다. | 수동 일시정지, **Stop All** 긴급 중단, 장애 분석. |

**`Control Level A0..A4`**([ADR-0029](/adr/ADR-0029)) 및 **`Hedwig`**([ADR-0043](/adr/ADR-0043)) 원칙:

- **`A0`–`A4`:** 결정론적 **A0** 기계 검증(`Evaluator`, `test-guard`, `reflexion`, `erosion`)과 1클릭 **Override / Veto / Undo**는 모든 수준에서 필수입니다.
- **동적 12시간 `Hedwig` 보정 및 Anti-Rubber-Stamp Guard:** `TodayShiftOverlay`(`S`)에서 12시간 창 기준으로 `A0–A4` 신뢰도를 보정하며, **`A3`·고위험 변경·`Review Fatigue` 감지 시 자동 위임을 엄격히 금지**합니다.

## 3-루프 아키텍처, 라이브 ACP 러너 및 `Gatekeeper`

- **3-루프 격리([ADR-0021](/adr/ADR-0021)):** **루프 1**(도구 권한 0의 격리 인테이크)이 외부 신호를 정제하고, **루프 2**가 편집 가능한 **Action Cards**를 생성하며, **루프 3**이 `expected_state_digest`와 `EvaluateControlGate`를 서버에서 검증한 뒤 `.worktrees/`에서 실행합니다.
- **라이브 ACP 러너 및 `Gatekeeper`([ADR-0042](/adr/ADR-0042)):** `codex`, `claude`, `agy` 외에 **설정 -> 러너**에서 **`acp`** 프로필(**`ACP · Gatekeeper`** 배지 표시)을 선택할 수 있습니다. 실행 중 **쓰기 시점 `AllowedPaths` 강제**, **읽기 전용 MCP**, 무한 반복을 차단하는 **`LoopDetector`**가 동작합니다.
- **엄격한 보안 경계:** `/api/coordinator/*` 및 `/api/runners/*`는 에이전트에게 `403 Forbidden`을 반환하며, 워커 환경에서 오퍼레이터 토큰과 훅 우회 변수를 제거합니다.

## 관련 문서

- [시작하기](/ko/guide/getting-started)
- [Sliding Desk와 작업 공간](/ko/guide/sliding-desk)
- [외부 신호 및 격리(EN)](/guide/external-signals) · [다운로드(EN)](/guide/downloads)
- [C4 아키텍처](/architecture/) · [OpenSpec](/specs/) · [ADR-0035](/adr/ADR-0035) · [ADR-0042](/adr/ADR-0042) · [ADR-0043](/adr/ADR-0043) · [GitHub](https://github.com/withvernier/vernier)
