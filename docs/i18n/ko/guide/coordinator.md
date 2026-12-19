# 내장 코디네이터와 HQ

**HQ**(`vrn-desk` 내장 코디네이터)는 여러 AI 코딩 에이전트를 안전하게 병렬 오케스트레이션하는 제어 평면입니다. 터미널 탭을 수동으로 오가거나 `git worktree` 경로 충돌을 직접 추적할 필요 없이, 모든 **A0–A4** 게이트와 `PreToolUse` 훅, `test-guard` 불변식을 유지하면서 무충돌 웨이브를 운영할 수 있습니다.

전체 아키텍처는 [ADR-0021](/adr/ADR-0021)과 [핵심 개념 개요(EN)](/concepts/overview)를 참조하세요.

## 결정론적 MWIS 웨이브 스케줄러

코디네이터 핵심에는 의미 있는 리비전 변경마다 실행 가능한 웨이브를 재계산하는 결정론적 **MWIS**(*Maximum Weight Independent Set*, `internal/schedule`) 스케줄러가 있습니다.

1. **호환 파트(`schedule.compatible`):** **A2** 계획이 승인되었고, `allowed_paths`가 서로 겹치지 않으며 현재 실행 중인 런과도 충돌하지 않는 파트 목록.
2. **대기 파트(`schedule.waiting`):** 아직 시작할 수 없는 파트와 정확한 차단 사유(쓰기 경로 중복, `R1 -> R2` 선행 의존 미완료, 미해결 **A3** 에스컬레이션, 계획 미승인).
3. **DB 수준 동시성 유일성:** PostgreSQL 17의 부분 고유 인덱스(`coordinator_dispatch_active_uniq`)가 동일한 `(task_key, part_key)`의 중복 활성 실행을 원천 차단합니다.

## 세 가지 코디네이터 모드

상단 바 또는 **HQ** 내부에서 즉시 전환할 수 있습니다.

| 모드 | 동작 방식 | 적합한 상황 |
| :--- | :--- | :--- |
| **`suggest`**(기본값) | 최적의 MWIS 웨이브를 계산해 제안 바에 표시합니다. 오퍼레이터가 **Launch**를 클릭하기 전에는 워커를 실행하지 않습니다. | 모든 웨이브를 직접 승인하는 일상 워크플로. |
| **`armed`** | `max_parallel` 및 `wave_budget` 범위 내에서 저위험 호환 파트를 자동 실행합니다. 예산 소진 또는 `FailFastBreaker` 작동 시 자동 일시정지되며, **A1–A4**와 고위험 Action Cards는 절대 자동 실행되지 않습니다. | 사전 준비된 독립 작업 묶음을 일괄 실행할 때. |
| **`paused`** | 모든 신규 디스패치를 중단합니다. 서킷 브레이커로 중단된 경우 정확한 사유와 재설정 버튼을 표시합니다. | 수동 일시정지, **Stop All** 긴급 중단, 장애 분석. |

## 3-루프 Chief 코디네이터와 인테이크 격리

[ADR-0021](/adr/ADR-0021)에 따라 Vernier는 신뢰할 수 없는 외부 입력과 특권 오케스트레이션을 세 개의 루프로 엄격히 분리합니다.

1. **루프 1 — Quarantined Intake Spoke(도구 권한 0):** 외부 `.eml`, Jira, MCP, 노트를 도구 접근 없이 정제해 구조화된 `IntakeBrief`로 변환하여 간접 프롬프트 인젝션을 차단합니다.
2. **루프 2 — Event Coalescer 및 Chief 코디네이터:** SSE 이벤트를 우선순위 `P0..P3`으로 병합하고 `10–18%` 인간 개입 예산 내에서 필요 시 깨어나 편집 가능한 **Action Cards**(`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_l3`)를 작성합니다.
3. **루프 3 — 결정론적 실행 평면:** Action Card 승인 시 `expected_state_digest`를 검증(오래된 상태는 `409 Conflict`)한 뒤 독립 `.worktrees/`와 `-pgid` 프로세스 그룹에서 워커를 실행합니다.

## CLI 러너 프로필과 보안 경계

- **기본 프리셋:** `codex`, `claude`, `agy`를 기본 지원하며, 설치된 CLI 자동 탐지, **Dry-Run** 점검, 실시간 로그 스트림을 HQ에서 제공합니다.
- **오퍼레이터 전용 API:** 모든 `/api/coordinator/*` 및 `/api/runners/*` 엔드포인트는 `agent`와 `connector` 주체에 `403 Forbidden`을 반환합니다.
- **환경 변수 정화 및 장애 보호:** 자식 워커에는 허용 목록 환경 변수만 전달되고 `VRN_OPERATOR_TOKEN` 및 훅 우회 변수는 제거됩니다. 워치독과 `FailFastBreaker`가 멈춤과 연쇄 실패를 조기에 차단합니다.

## 관련 문서

- [시작하기](/ko/guide/getting-started)
- [Sliding Desk와 4가지 공간](/ko/guide/sliding-desk)
- [외부 신호 및 격리(EN)](/guide/external-signals) · [다운로드(EN)](/guide/downloads)
- [C4 아키텍처](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [GitHub](https://github.com/withvernier/vernier)
