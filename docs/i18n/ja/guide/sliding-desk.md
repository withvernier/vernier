# Sliding Desk と作業空間

**Sliding Desk**（`http://127.0.0.1:8791/`）は、固定サイドバーや大量のブラウザタブを排したローカル意思決定コックピットです。タスク・差分・計画・ADR・C4 コンポーネントが左から右へスライドシートとして展開され、番号付きの縦スパインで探索経路を保ったまま判断できます。**12 種類の適応型 OKLCH テーマ**（ライト 5 種 + ダーク 7 種、WCAG AA+）と **9 言語**に対応しています。

設計の背景は [コンセプト概要（EN）](/concepts/overview)、[ADR-0014](/adr/ADR-0014)、[ADR-0015](/adr/ADR-0015)、[ADR-0025](/adr/ADR-0025)、[ADR-0029](/adr/ADR-0029)、[ADR-0045](/adr/ADR-0045) を参照してください。

## 作業空間・「今日のシフト」・ネイティブ検索

開いているシートの軌跡を失うことなく、各空間、**今日のシフト（`S`）**、macOS ネイティブ Spotlight、Stream フィルターを切り替えられます：

| 空間 / オーバーレイ | 役割 | 開き方 |
| :--- | :--- | :--- |
| **Desk（Sliding Desk）** | Stream・Task・Diff・Plan・ADR・C4 を横に並べる主画面。固定アンカーと右端 **Links** レールを装備 | 標準キャンバス（`H` で Stream、`O` で Exposé） |
| **コーディネーターチャット** *（`AgentChatOverlay`）* | Chief コーディネーターとの対話、`Wave Plan Preview` 付きライブエージェントドック（`ChatLiveAgentsDock`）、セッションレール、グローバル設定（[詳細](/ja/guide/coordinator)） | `M` |
| **今日のシフト** *（`TodayShiftOverlay`）* | 並列実行数とコミット推移、`Review Fatigue`（`TodayShiftOversight`）、`Hedwig` キャリブレーション、1 クリックでタスク化できる**シフトの主な摩擦要因**（`TodayShiftFriction`） | `S` |
| **Knowledge** *（`KnowledgeOverlay`）* | OpenSpec 仕様、**16 のシステム不変条件 `INV-001..INV-016`** のライブカード（[ADR-0044](/adr/ADR-0044)）、ADR レジストリ、C4 マップ、コンテキストゾーン | `B` |
| **Graph** *（`GraphOverlay` / RealityGraph）* | `Working-Set Dual Projection`（[ADR-0045](/adr/ADR-0045)）、`Code Pin` 内蔵の右 `Node Inspector`（`340 px`）、フローティング HUD、`Kind Lens` | `G` |
| **検索（Spotlight / Stream / CLI）** | macOS ネイティブ Spotlight（タスク・ドキュメント・コード・コマンド）、Stream フィルター `/`、`vrn agent search` | `⌃⌥Space` / `⌥⌘K`（macOS）、`/`（Stream フィルター） |

## ネイティブ Spotlight・OKLCH テーマ・グローバル設定

- **macOS ネイティブ Spotlight・Stream フィルター・CLI：** macOS では `⌃⌥Space` / `⌥⌘K` で内蔵 PostgreSQL 17 検索（[ADR-0026](/adr/ADR-0026)）を `#`（タスク）、`@`（ドキュメント）、`/`（コード）、`>`（コマンド）で高速検索できます。ブラウザでは `/` で Stream を絞り込み、CLI では `vrn agent search` を利用できます。
- **グローバル設定・12 テーマ・ダイアログフォーカス：** 上部バーに制御レベル切替（`A0 | A1 | A2 | A3 | A4`）、グローバル**設定**（**制御**・**ランナー**・**ジャーナル**）、**12 種類の適応型 OKLCH テーマ**（ライト 5 + ダーク 7、WCAG AA+）が集約されています。`DeskApproveDialog` と `BatchMergeDialog` は初期フォーカスが確認ボタンに置かれ、`Enter` で確定、`Esc` でキャンセルできます。

## タスクカード・`DiffSheet`・交差しないフロー接続

- **整理されたタスクカード：** 課題設定の下に 5 つの折りたたみ可能な中立カード（**計画**、**結果**、**チェックとログ**、**変更ファイル**、**履歴**）が並びます。
- **構造化 `DiffSheet`（[ADR-0034](/adr/ADR-0034)、[ADR-0036](/adr/ADR-0036)）：**
  - **Architectural Flow Order：** ファイルを `contracts -> domain -> adapters -> tests -> other` の順で並べ、自動生成ノイズを非表示にします。
  - **`Intent vs. Diff Drift` バナーとクイックフィルター：** 計画パスと実差分を比較し、**`すべて`**・**`計画外`**・**`高リスク`**・**`コードのみ`**・**`生存ミュータント`** のチップで即座に絞り込めます。
  - **キーボード移動とミュータント強調：** **`[`** / **`]`** で表示中ファイルを移動できます。`l4_mutation_failed` 発生時は要約と行単位の生存ミュータント強調を差分内に表示します。
- **交差しないフロー接続：** スパイン（`1`-`6`）やドラッグで並べ替えても関連線が滑らかに追従します。

## 今日のシフト（`S`、`TodayShiftOverlay`）

**`S`** キーでコーディネーターチャット（`M`）とは独立した **`TodayShiftOverlay`** を開きます：

- **並列実行とコミットのグラフ：** シフト中の並列ワーカー数と `main` へのコミット推移を可視化します。
- **`Review Fatigue`（`TodayShiftOversight`）と `Hedwig` キャリブレーション（[ADR-0043](/adr/ADR-0043)）：** レビュー疲労を監視し、12 時間 `A0–A4` キャリブレーションを上部バーではなく `TodayShiftOverlay` 内に静かに表示します。
- **主な摩擦要因（`TodayShiftFriction`）：** 差戻しや `A0` 失敗・競合をカテゴリ/C4 別に集計し、1 クリックでフォローアップタスクを作成できます。

## Stream・`KnowledgeOverlay`（`B`）・`C4NodeSheet`・`GraphOverlay`（`G`）

- **Stream・固定アンカー・Collision Radar：** **Stream** は **Awaiting Decision**・**External Signals**（`Git · main` 含む）・**Recently in main** を分離し、1 枚目をアンカー固定。右端 **Links** レールは `defaultLensForNode` で自動レンズ選択し、`!= Divergences`（[ADR-0016](/adr/ADR-0016)）を最上段に固定します。
- **16 システム不変条件のライブカード（`INV-001..INV-016`、[ADR-0044](/adr/ADR-0044)）：** `KnowledgeOverlay`（`B`）と `C4NodeSheet` から検証状態を確認し、検証テストファイルや OpenSpec 仕様へ 1 クリックで移動できます。
- **`GraphOverlay`（`G`、[ADR-0045](/adr/ADR-0045)）：**
  - **`Working-Set Dual Projection`：** 既定で進行中の作業に焦点を絞り、非表示ノード数カウンターと、アクティブなシードがない場合の正直な空状態（フルグラフへの切替付き）を表示します。
  - **右 `Node Inspector`（`340 px`）とフローティング HUD：** クリックで **`Code Pin`（`PinnedCodeExcerpt`）** 内蔵のインスペクターを開き、`drag-to-pan`、`Cmd/Ctrl+wheel` ズーム、フローティング HUD（`Zoom/Fit/Legend`）、`defaultLensForNode` + **`Kind Lens`**、`V` による **Desk Horizon** / **Layer Map** 切替を利用できます。

## 累積的な制御レベル（`Control Level A0..A4`）

制御レベルは統一された累積スケール **A0..A4**（[ADR-0029](/adr/ADR-0029)）に従い、決定論的な **A0** 機械チェック（`Evaluator`、`tree_sha`、`PreToolUse`、シークレット検出、`test-guard`、`reflexion`、`erosion`）は**すべてのレベルで常に必須**です。

| レベル | 責任境界と累積委任 |
| :--- | :--- |
| **A0** *（既定）* | 決定論的な機械チェックのみ自動実行し、**A1–A4** のすべての判断はオペレーターが行います。 |
| **A1** | 定型的な確認事項（`vrn agent ask`）と低リスクの内部取り込みをサーバー検証付きで委任し、1 クリックの Override を提供します。**A2–A4** はオペレーターが担当します。 |
| **A2** | **A1** に加え、計画承認と **A0** 100% 合格の低リスク差分（`<= 350 LOC`）の受入を委任します。**A3**・**A4** はオペレーター専任です。 |
| **A3** | 明示的に選択した場合、**A3** ゲート（重要判断、高リスク差分、保護境界、`> 350 LOC`、IFC テイント、隔離入力）も委任対象となります。**A0** と 1 クリック Override は必須で、**A4** マージはオペレーター専任のままです。 |
| **A4** | **A3** に加え、必須 **A0**・クリーンな統合先・拒否権ウィンドウ・1 クリック Undo 付きで `main` へのローカル Git マージを委任します。 |

主なショートカット：`⌃⌥Space` / `⌥⌘K`（Spotlight）、`/`（Stream フィルター）、`M`（コーディネーターチャット）、`S`（今日のシフト）、`B`（Knowledge）、`G`（Graph）、`[` / `]`（シートまたは `DiffSheet` 内ファイル移動）、`P`（計画）、`D`（差分）、`A`（承認）、`R`（差戻し）、`T`（テーマ）、`Esc`（閉じる）。

## 関連ドキュメント

- [クイックスタート](/ja/guide/getting-started)
- [コーディネーターチャットとエージェント管理](/ja/guide/coordinator)
- [ダウンロード（EN）](/guide/downloads) · [C4 アーキテクチャ](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
