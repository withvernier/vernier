# コーディネーターチャットとエージェント管理

**コーディネーターチャット（`M`、`AgentChatOverlay`）** は、複数の AI コーディングエージェントを安全に並列オーケストレーションするための制御面です（[ADR-0025](/adr/ADR-0025)）。シフト分析・`Review Fatigue`・`Hedwig` キャリブレーションは別の **今日のシフト（`S`、`TodayShiftOverlay`）** オーバーレイに分離されています。Chief コーディネーターとの対話、`Wave Plan Preview` を備えた**ライブエージェントドック（`ChatLiveAgentsDock`）**での監視、グローバル**設定**でのルール調整を一元化しつつ、すべての **A0–A4** ゲート、`PreToolUse`、`test-guard`、`ACP · Gatekeeper` を維持します。

詳細なアーキテクチャは [ADR-0021](/adr/ADR-0021)、[ADR-0029](/adr/ADR-0029)、[ADR-0035](/adr/ADR-0035)、[ADR-0038](/adr/ADR-0038)、[ADR-0041](/adr/ADR-0041)、[ADR-0042](/adr/ADR-0042)、[ADR-0043](/adr/ADR-0043)、および [コンセプト概要（EN）](/concepts/overview) を参照してください。

## コーディネーターチャット（`M`）と今日のシフト（`S`）

Sliding Desk のどこからでも **`M`** で**コーディネーターチャット（`AgentChatOverlay`）**、**`S`** で **`TodayShiftOverlay`**（[詳細](/ja/guide/sliding-desk)）を開けます：

- **ライブストリームと即時 Stop：** 応答はリアルタイムでストリーミングされ再読み込み後も継続。**Stop** で即座に停止し、生成済みの途中回答を履歴に残します。
- **下部ライブエージェントドック（`ChatLiveAgentsDock`）と `Wave Plan Preview`（[ADR-0035](/adr/ADR-0035)）：** コーディネーター起動と端末手動起動（`vrn agent start`）の実行を一元表示し、インラインログと 1 クリック起動を提供します。`POST /api/waves/plan` に基づく対話型 **`Wave Plan Preview`** は、起動前に決定論的 **DAG レイヤー**（`Layer 1 -> Layer 2`）、パス競合（`exact` / `nested` / `glob`）、結合度が高い場合の順次実行推奨、および折りたたみ可能な **`Shared Convention Block`** プレビューを表示します。
- **セッションレールとグローバル設定：** 日付別検索付きセッションレールに加え、上部バーのグローバル**設定**に **制御**・**ランナー**（`acp` / **`ACP · Gatekeeper`** 対応）・**ジャーナル**を集約しています。

## MWIS スケジューラ・`BatchMergeDialog`・`BisectBatch`・`mergiraf`

- **MWIS ウェーブスケジューラと DAG レイヤー（[ADR-0035](/adr/ADR-0035)）：** 実行可能パート（`schedule.compatible`）、正確な待機理由（`schedule.waiting`）、競合を解消する DAG レイヤーを算出し、PostgreSQL 17 の部分ユニークインデックス（`coordinator_dispatch_active_uniq`）で重複起動を防ぎます。
- **BLRD プレビュー付き `BatchMergeDialog`・`BisectBatch`・`mergiraf`（[ADR-0038](/adr/ADR-0038)、[ADR-0041](/adr/ADR-0041)、[ADR-0043](/adr/ADR-0043)）：**
  - **BLRD 計画（`POST /api/git/merge-batch/plan`）：** バッチ単位のリスクを評価し、安全なサブバッチへ自動分割します（初期フォーカスは確定ボタン：`Enter` 確定、`Esc` キャンセル）。
  - **`O(log N)` 原因二分探索（`BisectBatch`）：** バッチ検証が失敗した場合、厳格な不変条件 **`probe(Passed) == true`** を保ったまま `O(log N)` で原因ブランチを特定し、安全なブランチのみを統合します。
  - **構造的 3-way マージ（`mergiraf`、オプトイン）：** `VRN_STRUCTURAL_MERGE=1` を有効にすると、構文的に独立した変更を AST レベルで統合し、必須の `A0` 検証を行います。

## ディスパッチモード・制御レベル `A0..A4`・`Hedwig` キャリブレーション

| モード | 挙動 | 推奨用途 |
| :--- | :--- | :--- |
| **`suggest`** *（既定）* | 最適なウェーブと `Wave Plan Preview` を算出し、オペレーターのクリックまで起動を待機します。 | 全ウェーブを手動承認する通常のワークフロー。 |
| **`armed`** | `max_parallel` と `wave_budget` の範囲内で互換パートを自動起動し、予算消化や `FailFastBreaker` 作動時は理由を明示して一時停止します。 | 準備済みの独立タスク群のバッチ処理。 |
| **`paused`** | 新規ディスパッチを停止し、サーキットブレーカー作動時は原因とリセット操作を表示します。 | 手動一時停止、**Stop All** 緊急停止、障害調査。 |

**`Control Level A0..A4`**（[ADR-0029](/adr/ADR-0029)）と **`Hedwig`**（[ADR-0043](/adr/ADR-0043)）の原則：

- **`A0`〜`A4`：** 決定論的 **A0** 機械チェック（`Evaluator`、`test-guard`、`reflexion`、`erosion`）と 1 クリックの **Override / Veto / Undo** は全レベルで必須です。
- **12 時間動的キャリブレーション `Hedwig` と Anti-Rubber-Stamp Guard：** `TodayShiftOverlay`（`S`）に表示され、12 時間窓で `A0–A4` を校正します。**`A3`・高リスク変更・`Review Fatigue` 検知時の自動委任は厳格に禁止**されます。

## 3 ループ設計・ライブ ACP ランナーと `Gatekeeper`

- **3 ループ分離（[ADR-0021](/adr/ADR-0021)）：** **Loop 1**（ツール権限 0 の隔離インテーク）が外部入力を無害化し、**Loop 2** が編集可能な **Action Cards** を作成、**Loop 3** が `expected_state_digest` と `EvaluateControlGate` をサーバー検証したうえで `.worktrees/` にて実行します。
- **ライブ ACP ランナーと `Gatekeeper`（[ADR-0042](/adr/ADR-0042)）：** `codex`・`claude`・`agy` に加え、**設定 -> ランナー**で **`acp`** プロファイル（**`ACP · Gatekeeper`** バッジ表示）を選択可能です。実行時に **`AllowedPaths` の書き込み時強制**、**読み取り専用 MCP**、停滞ループを止める **`LoopDetector`** が機能します。
- **厳格なセキュリティ境界：** `/api/coordinator/*` と `/api/runners/*` はエージェントに対し `403 Forbidden` を返し、ワーカー環境からオペレータートークンやフック回避変数を除去します。

## 関連ドキュメント

- [クイックスタート](/ja/guide/getting-started)
- [Sliding Desk と作業空間](/ja/guide/sliding-desk)
- [外部シグナルと隔離（EN）](/guide/external-signals) · [ダウンロード（EN）](/guide/downloads)
- [C4 アーキテクチャ](/architecture/) · [OpenSpec](/specs/) · [ADR-0035](/adr/ADR-0035) · [ADR-0042](/adr/ADR-0042) · [ADR-0043](/adr/ADR-0043) · [GitHub](https://github.com/withvernier/vernier)
