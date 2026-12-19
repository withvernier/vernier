# 内蔵コーディネーターと HQ

**HQ**（`vrn-desk` 内蔵コーディネーター）は、複数の AI コーディングエージェントを安全に並列オーケストレーションするための制御面です。端末タブの手動管理や `git worktree` のパス競合を避けながら、**A0–A4** ゲート、`PreToolUse` フック、`test-guard` 不変条件をすべて維持したまま並列ウェーブを運用できます。

詳細なアーキテクチャは [ADR-0021](/adr/ADR-0021) および [コンセプト概要（EN）](/concepts/overview) を参照してください。

## 決定論的 MWIS ウェーブスケジューラ

コーディネーターの中核には、重要なリビジョン更新ごとに再計算される決定論的 **MWIS**（最大重み独立集合、`internal/schedule`）スケジューラがあります：

1. **実行可能パート（`schedule.compatible`）：** **A2** 計画承認済みで、`allowed_paths` が互いに重複せず、実行中のどのランとも干渉しないパート群。
2. **待機パート（`schedule.waiting`）：** 開始できないパートとその正確な理由（書き込みパス重複、`R1 -> R2` 依存未完了、未解決の **A3** エスカレーション、計画未承認など）。
3. **DB レベルの排他保証：** PostgreSQL 17 の部分ユニークインデックス（`coordinator_dispatch_active_uniq`）により、同一 `(task_key, part_key)` の重複起動を物理的に防止します。

## 3 つのコーディネーターモード

上部バーまたは **HQ** 内から即座に切り替えられます：

| モード | 挙動 | 推奨用途 |
| :--- | :--- | :--- |
| **`suggest`**（既定） | 最適な MWIS ウェーブを算出し提案バーに表示。オペレーターが **Launch** を押すまでワーカーは起動しません。 | 全ウェーブを手動承認する通常のワークフロー。 |
| **`armed`** | `max_parallel` と `wave_budget` の範囲内で低リスクの互換パートを自動起動。予算消化や `FailFastBreaker` 作動時に自動一時停止します。**A1–A4** や高リスク Action Cards は自動実行されません。 | 準備済みの独立タスク群をバッチ処理する場合。 |
| **`paused`** | 新規ディスパッチを停止。ブレーカー作動時は停止理由とリセット操作を明示します。 | 手動一時停止、**Stop All** 緊急停止、障害調査。 |

## 3 ループ Chief コーディネーターとインテーク隔離

[ADR-0021](/adr/ADR-0021) に基づき、信頼できない外部入力と特権的な実行制御を 3 つのループで厳格に分離しています：

1. **Loop 1 — Quarantined Intake Spoke（ツール権限 0）：** 未検証の `.eml`・Jira・MCP・外部メモをツール一切なしで要約・無害化し、構造化 `IntakeBrief` に変換することで間接プロンプト注入を遮断します。
2. **Loop 2 — Event Coalescer と Chief コーディネーター：** SSE イベントを優先度 `P0..P3` で集約し、`10–18%` の人間介入予算内で必要に応じて起動。編集可能な **Action Cards**（`dispatch_batch`、`plan_proposal`、`triage_intake`、`unblock_conflict`、`recovery_action`、`escalation_l3`）を提示します。
3. **Loop 3 — 決定論的実行プレーン：** Action Card 承認時に `expected_state_digest` を検証（古い状態は `409 Conflict`）し、独立した `.worktrees/` と `-pgid` プロセスグループ上で実行します。

## CLI ランナープロファイルとセキュリティ境界

- **標準プリセット：** `codex`、`claude`、`agy` に対応。インストール済み CLI の自動検出、Dry-Run 検証、ストリームログ閲覧を HQ 内で完結できます。
- **オペレーター専用 API：** `/api/coordinator/*` と `/api/runners/*` は `agent`・`connector` からのアクセスに対して `403 Forbidden` を返します。
- **環境変数サニタイズと障害保護：** 子ワーカーには許可リストの環境変数のみを渡し、`VRN_OPERATOR_TOKEN` やフック回避用変数は物理的に除去します。ウォッチドッグと `FailFastBreaker` が停滞・連鎖失敗を検知して停止します。

## 関連ドキュメント

- [クイックスタート](/ja/guide/getting-started)
- [Sliding Desk と 4 つの空間](/ja/guide/sliding-desk)
- [外部シグナルと隔離（EN）](/guide/external-signals) · [ダウンロード（EN）](/guide/downloads)
- [C4 アーキテクチャ](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [GitHub](https://github.com/withvernier/vernier)
