import type { Locale } from "@/lib/i18n";

export interface DiffReviewSubthreadLabels {
  panelTitle: string;
  panelAriaLabel: string;
  readOnlyBadge: string;
  ephemeralBadge: string;
  privateExcludedBadge: string;
  advisorBoundaryHint: string;
  scopeLabel: string;
  scopeHunk: string;
  scopeFile: string;
  scopeDecisionDelta: string;
  fileLabel: string;
  hunkLabel: string;
  wholeFileOption: string;
  allDeltaFilesOption: string;
  questionPlaceholder: string;
  askAction: string;
  dryRunAction: string;
  clearAction: string;
  loadingLabel: string;
  emptyState: string;
  missingSnapshotHint: string;
  accessDenied: string;
  serviceUnavailable: string;
  errorGeneric: string;
  summaryTitle: string;
  dryRunBadge: string;
  observedFactsTitle: string;
  hypothesesTitle: string;
  unknownsTitle: string;
  groundingSourcesTitle: string;
  citedBadge: string;
  showAllFactsAction: string;
  showCitedOnlyAction: string;
  noHypothesesHint: string;
  jumpToAnchorAction: string;
  confidenceGrounded: string;
  confidenceTentative: string;
  confidenceSpeculative: string;
  statusObserved: string;
  statusNotObserved: string;
  statusUnknown: string;
}

export const DIFF_REVIEW_SUBTHREAD_LABELS: Record<
  Locale,
  DiffReviewSubthreadLabels
> = {
  en: {
    panelTitle: "Read-only Review Subthread",
    panelAriaLabel: "Ephemeral read-only advisor review subthread grounded on server facts",
    readOnlyBadge: "read-only · 0 tools",
    ephemeralBadge: "ephemeral",
    privateExcludedBadge: "private notes excluded",
    advisorBoundaryHint:
      "Ephemeral LLM-as-Advisor grounded on FactSheet, EpisodeTrace, snapshots, HunkProvenance, Evaluator, and specs. Zero write tools; private team hunk notes are never injected.",
    scopeLabel: "Anchor scope",
    scopeHunk: "Hunk",
    scopeFile: "File",
    scopeDecisionDelta: "decision_delta",
    fileLabel: "File",
    hunkLabel: "Hunk",
    wholeFileOption: "Whole file",
    allDeltaFilesOption: "All delta files",
    questionPlaceholder:
      "Ask the read-only advisor about this hunk, file, or decision_delta...",
    askAction: "Ask advisor",
    dryRunAction: "Preview facts (dry_run)",
    clearAction: "Clear",
    loadingLabel: "Assembling server facts and querying read-only advisor...",
    emptyState:
      "No advisor turns yet. Ask about intent drift, HunkProvenance, Evaluator checks, or decision_delta.",
    missingSnapshotHint:
      "Select a review snapshot (request_id or full tree_sha) to anchor the subthread.",
    accessDenied:
      "Read-only Review Subthread is restricted to project reviewers.",
    serviceUnavailable:
      "No advisor CLI profile is available on this host. Use dry_run to inspect server-verified grounding facts.",
    errorGeneric: "Could not complete the Review Subthread request.",
    summaryTitle: "Advisor summary",
    dryRunBadge: "dry_run · facts only",
    observedFactsTitle: "Observed facts (server)",
    hypothesesTitle: "Agent hypotheses",
    unknownsTitle: "Not observed / Unknown",
    groundingSourcesTitle: "Grounding sources",
    citedBadge: "cited",
    showAllFactsAction: "Show all facts",
    showCitedOnlyAction: "Show cited only",
    noHypothesesHint: "No model hypotheses in this turn.",
    jumpToAnchorAction: "Jump to diff",
    confidenceGrounded: "grounded",
    confidenceTentative: "tentative",
    confidenceSpeculative: "speculative",
    statusObserved: "observed",
    statusNotObserved: "not_observed",
    statusUnknown: "unknown",
  },
  ru: {
    panelTitle: "Read-only субтред ревью",
    panelAriaLabel:
      "Эфемерный read-only субтред с агентом-советником и grounding по серверным фактам",
    readOnlyBadge: "read-only · 0 tools",
    ephemeralBadge: "эфемерный",
    privateExcludedBadge: "private-треды изолированы",
    advisorBoundaryHint:
      "Эфемерный советник (LLM-as-Advisor) с опорой на FactSheet, EpisodeTrace, снимки, HunkProvenance, Evaluator и спеки. 0 write tools; приватные заметки команды никогда не инжектируются.",
    scopeLabel: "Область привязки",
    scopeHunk: "Hunk",
    scopeFile: "Файл",
    scopeDecisionDelta: "decision_delta",
    fileLabel: "Файл",
    hunkLabel: "Hunk",
    wholeFileOption: "Весь файл",
    allDeltaFilesOption: "Все файлы дельты",
    questionPlaceholder:
      "Задайте вопрос read-only советнику по этому hunk, файлу или decision_delta...",
    askAction: "Спросить советника",
    dryRunAction: "Собрать факты (dry_run)",
    clearAction: "Очистить",
    loadingLabel: "Собираем проверенные факты сервера и опрашиваем советника...",
    emptyState:
      "Вопросов пока нет. Уточните intent drift, HunkProvenance, проверки Evaluator или decision_delta.",
    missingSnapshotHint:
      "Выберите снимок ревью (request_id или полный tree_sha) для привязки субтреда.",
    accessDenied:
      "Доступ к Read-only Review Subthread ограничен ролями ревьюера проекта.",
    serviceUnavailable:
      "CLI-профиль советника недоступен на хосте. Можно просмотреть собранные факты через dry_run.",
    errorGeneric: "Не удалось выполнить запрос Read-only Review Subthread.",
    summaryTitle: "Сводка советника",
    dryRunBadge: "dry_run · только факты",
    observedFactsTitle: "Факты сервера (observed_fact)",
    hypothesesTitle: "Гипотезы модели (agent_hypothesis)",
    unknownsTitle: "Не наблюдалось / Неизвестно",
    groundingSourcesTitle: "Источники grounding",
    citedBadge: "цит.",
    showAllFactsAction: "Показать все факты",
    showCitedOnlyAction: "Только цитируемые",
    noHypothesesHint: "В этом ответе нет гипотез модели.",
    jumpToAnchorAction: "Перейти в diff",
    confidenceGrounded: "подтверждено",
    confidenceTentative: "предположительно",
    confidenceSpeculative: "гипотетично",
    statusObserved: "есть",
    statusNotObserved: "нет данных",
    statusUnknown: "неизвестно",
  },
  "zh-CN": {
    panelTitle: "只读评审子线程",
    panelAriaLabel: "基于服务端事实锚定的临时只读顾问评审子线程",
    readOnlyBadge: "只读 · 0 工具",
    ephemeralBadge: "临时会话",
    privateExcludedBadge: "已隔离私有备注",
    advisorBoundaryHint:
      "临时只读顾问（LLM-as-Advisor），仅基于 FactSheet、EpisodeTrace、快照、HunkProvenance、Evaluator 与规范。零写入工具，绝不注入团队私有 hunk 备注。",
    scopeLabel: "锚定范围",
    scopeHunk: "Hunk",
    scopeFile: "文件",
    scopeDecisionDelta: "decision_delta",
    fileLabel: "文件",
    hunkLabel: "Hunk",
    wholeFileOption: "整个文件",
    allDeltaFilesOption: "全部增量文件",
    questionPlaceholder:
      "就当前 hunk、文件或 decision_delta 向只读顾问提问...",
    askAction: "询问顾问",
    dryRunAction: "预览事实 (dry_run)",
    clearAction: "清空",
    loadingLabel: "正在汇总服务端事实并询问只读顾问...",
    emptyState:
      "尚无对话。可询问意图漂移、HunkProvenance、Evaluator 检查或 decision_delta。",
    missingSnapshotHint:
      "请选择评审快照（request_id 或完整 tree_sha）以锚定子线程。",
    accessDenied: "只读评审子线程仅限项目评审角色访问。",
    serviceUnavailable:
      "主机上暂无可用的顾问 CLI 配置。可使用 dry_run 查看服务端核验事实。",
    errorGeneric: "无法完成只读评审子线程请求。",
    summaryTitle: "顾问摘要",
    dryRunBadge: "dry_run · 仅服务端事实",
    observedFactsTitle: "服务端观测事实 (observed_fact)",
    hypothesesTitle: "模型假设 (agent_hypothesis)",
    unknownsTitle: "未观测 / 未知",
    groundingSourcesTitle: "事实依据来源",
    citedBadge: "已引用",
    showAllFactsAction: "显示全部事实",
    showCitedOnlyAction: "仅显示已引用",
    noHypothesesHint: "本轮回复不包含模型假设。",
    jumpToAnchorAction: "跳转到差异",
    confidenceGrounded: "有据",
    confidenceTentative: "暂定",
    confidenceSpeculative: "推测",
    statusObserved: "已观测",
    statusNotObserved: "未观测",
    statusUnknown: "未知",
  },
  ja: {
    panelTitle: "読み取り専用レビューサブスレッド",
    panelAriaLabel:
      "サーバー事実にグラウンディングされた一時的な読み取り専用アドバイザーサブスレッド",
    readOnlyBadge: "読取専用 · 0 tools",
    ephemeralBadge: "一時的",
    privateExcludedBadge: "非公開メモ除外",
    advisorBoundaryHint:
      "FactSheet・EpisodeTrace・スナップショット・HunkProvenance・Evaluator・仕様に基づく一時的アドバイザー。書き込みツール0、チームの非公開 hunk メモは注入されません。",
    scopeLabel: "アンカー範囲",
    scopeHunk: "Hunk",
    scopeFile: "ファイル",
    scopeDecisionDelta: "decision_delta",
    fileLabel: "ファイル",
    hunkLabel: "Hunk",
    wholeFileOption: "ファイル全体",
    allDeltaFilesOption: "全デルタファイル",
    questionPlaceholder:
      "この hunk・ファイル・decision_delta について読み取り専用アドバイザーに質問...",
    askAction: "アドバイザーに質問",
    dryRunAction: "事実をプレビュー (dry_run)",
    clearAction: "クリア",
    loadingLabel: "サーバー事実を収集しアドバイザーへ問い合わせ中...",
    emptyState:
      "質問はまだありません。意図ドリフト、HunkProvenance、Evaluator 結果、decision_delta について質問できます。",
    missingSnapshotHint:
      "サブスレッドを紐づけるレビュースナップショット（request_id または完全な tree_sha）を選択してください。",
    accessDenied:
      "読み取り専用レビューサブスレッドはプロジェクトレビュアー限定です。",
    serviceUnavailable:
      "ホスト上で利用可能なアドバイザー CLI プロファイルがありません。dry_run でサーバー検証済み事実を確認できます。",
    errorGeneric: "レビューサブスレッドのリクエストを完了できませんでした。",
    summaryTitle: "アドバイザー要約",
    dryRunBadge: "dry_run · 事実のみ",
    observedFactsTitle: "観測済み事実 (observed_fact)",
    hypothesesTitle: "モデル仮説 (agent_hypothesis)",
    unknownsTitle: "未観測 / 不明",
    groundingSourcesTitle: "グラウンディングソース",
    citedBadge: "引用",
    showAllFactsAction: "全事実を表示",
    showCitedOnlyAction: "引用のみ表示",
    noHypothesesHint: "このターンにモデル仮説はありません。",
    jumpToAnchorAction: "diff へ移動",
    confidenceGrounded: "根拠あり",
    confidenceTentative: "暫定",
    confidenceSpeculative: "推測",
    statusObserved: "観測済",
    statusNotObserved: "未観測",
    statusUnknown: "不明",
  },
  de: {
    panelTitle: "Read-only Review-Subthread",
    panelAriaLabel:
      "Ephemere schreibgeschützte Berater-Diskussion mit Server-Fakten-Grounding",
    readOnlyBadge: "read-only · 0 Tools",
    ephemeralBadge: "ephemer",
    privateExcludedBadge: "private Notizen isoliert",
    advisorBoundaryHint:
      "Ephemerer Berater (LLM-as-Advisor) auf Basis von FactSheet, EpisodeTrace, Snapshots, HunkProvenance, Evaluator und Spezifikationen. Keine Schreib-Tools; private Team-Notizen werden nie injiziert.",
    scopeLabel: "Ankerbereich",
    scopeHunk: "Hunk",
    scopeFile: "Datei",
    scopeDecisionDelta: "decision_delta",
    fileLabel: "Datei",
    hunkLabel: "Hunk",
    wholeFileOption: "Gesamte Datei",
    allDeltaFilesOption: "Alle Delta-Dateien",
    questionPlaceholder:
      "Stelle dem Read-only-Berater eine Frage zu diesem Hunk, dieser Datei oder decision_delta...",
    askAction: "Berater fragen",
    dryRunAction: "Fakten prüfen (dry_run)",
    clearAction: "Leeren",
    loadingLabel: "Server-Fakten werden gesammelt und Berater wird befragt...",
    emptyState:
      "Noch keine Fragen. Frage nach Intent-Drift, HunkProvenance, Evaluator-Checks oder decision_delta.",
    missingSnapshotHint:
      "Wähle einen Review-Snapshot (request_id oder vollständige tree_sha) als Anker.",
    accessDenied:
      "Der Read-only Review-Subthread ist auf Projekt-Reviewer beschränkt.",
    serviceUnavailable:
      "Auf diesem Host ist kein Berater-CLI-Profil verfügbar. Nutze dry_run, um verifizierte Server-Fakten anzuzeigen.",
    errorGeneric:
      "Die Review-Subthread-Anfrage konnte nicht abgeschlossen werden.",
    summaryTitle: "Zusammenfassung des Beraters",
    dryRunBadge: "dry_run · nur Fakten",
    observedFactsTitle: "Beobachtete Fakten (Server)",
    hypothesesTitle: "Modellhypothesen (agent_hypothesis)",
    unknownsTitle: "Nicht beobachtet / Unbekannt",
    groundingSourcesTitle: "Grounding-Quellen",
    citedBadge: "zitiert",
    showAllFactsAction: "Alle Fakten zeigen",
    showCitedOnlyAction: "Nur zitierte zeigen",
    noHypothesesHint: "Keine Modellhypothesen in dieser Antwort.",
    jumpToAnchorAction: "Zum Diff springen",
    confidenceGrounded: "belegt",
    confidenceTentative: "vorläufig",
    confidenceSpeculative: "spekulativ",
    statusObserved: "beobachtet",
    statusNotObserved: "nicht beobachtet",
    statusUnknown: "unbekannt",
  },
  es: {
    panelTitle: "Subhilo de revisión de solo lectura",
    panelAriaLabel:
      "Subhilo efímero de solo lectura con asesor basado en hechos verificados del servidor",
    readOnlyBadge: "solo lectura · 0 tools",
    ephemeralBadge: "efímero",
    privateExcludedBadge: "notas privadas excluidas",
    advisorBoundaryHint:
      "Asesor efímero (LLM-as-Advisor) basado en FactSheet, EpisodeTrace, snapshots, HunkProvenance, Evaluator y especificaciones. Cero herramientas de escritura; las notas privadas del equipo nunca se inyectan.",
    scopeLabel: "Ámbito de anclaje",
    scopeHunk: "Hunk",
    scopeFile: "Archivo",
    scopeDecisionDelta: "decision_delta",
    fileLabel: "Archivo",
    hunkLabel: "Hunk",
    wholeFileOption: "Archivo completo",
    allDeltaFilesOption: "Todos los archivos del delta",
    questionPlaceholder:
      "Pregunta al asesor de solo lectura sobre este hunk, archivo o decision_delta...",
    askAction: "Preguntar al asesor",
    dryRunAction: "Previsualizar hechos (dry_run)",
    clearAction: "Limpiar",
    loadingLabel:
      "Recopilando hechos del servidor y consultando al asesor...",
    emptyState:
      "Aún no hay preguntas. Consulta sobre deriva de intención, HunkProvenance, Evaluator o decision_delta.",
    missingSnapshotHint:
      "Selecciona una instantánea de revisión (request_id o tree_sha completo) para anclar el subhilo.",
    accessDenied:
      "El subhilo de revisión de solo lectura está restringido a revisores del proyecto.",
    serviceUnavailable:
      "No hay perfil CLI del asesor disponible en este host. Usa dry_run para inspeccionar hechos verificados del servidor.",
    errorGeneric:
      "No se pudo completar la solicitud del subhilo de revisión.",
    summaryTitle: "Resumen del asesor",
    dryRunBadge: "dry_run · solo hechos",
    observedFactsTitle: "Hechos observados (servidor)",
    hypothesesTitle: "Hipótesis del modelo (agent_hypothesis)",
    unknownsTitle: "No observado / Desconocido",
    groundingSourcesTitle: "Fuentes de grounding",
    citedBadge: "citado",
    showAllFactsAction: "Mostrar todos los hechos",
    showCitedOnlyAction: "Mostrar solo citados",
    noHypothesesHint: "No hay hipótesis del modelo en este turno.",
    jumpToAnchorAction: "Ir al diff",
    confidenceGrounded: "fundamentado",
    confidenceTentative: "tentativo",
    confidenceSpeculative: "especulativo",
    statusObserved: "observado",
    statusNotObserved: "no observado",
    statusUnknown: "desconocido",
  },
  fr: {
    panelTitle: "Sous-fil de revue en lecture seule",
    panelAriaLabel:
      "Sous-fil éphémère en lecture seule avec conseiller fondé sur des faits serveur vérifiés",
    readOnlyBadge: "lecture seule · 0 outil",
    ephemeralBadge: "éphémère",
    privateExcludedBadge: "notes privées exclues",
    advisorBoundaryHint:
      "Conseiller éphémère (LLM-as-Advisor) ancré sur FactSheet, EpisodeTrace, snapshots, HunkProvenance, Evaluator et spécifications. Zéro outil d'écriture ; les notes privées d'équipe ne sont jamais injectées.",
    scopeLabel: "Portée d'ancrage",
    scopeHunk: "Hunk",
    scopeFile: "Fichier",
    scopeDecisionDelta: "decision_delta",
    fileLabel: "Fichier",
    hunkLabel: "Hunk",
    wholeFileOption: "Fichier entier",
    allDeltaFilesOption: "Tous les fichiers du delta",
    questionPlaceholder:
      "Posez une question au conseiller en lecture seule sur ce hunk, ce fichier ou decision_delta...",
    askAction: "Interroger le conseiller",
    dryRunAction: "Aperçu des faits (dry_run)",
    clearAction: "Effacer",
    loadingLabel:
      "Assemblage des faits serveur et consultation du conseiller...",
    emptyState:
      "Aucune question pour l'instant. Demandez une analyse sur le drift, HunkProvenance, Evaluator ou decision_delta.",
    missingSnapshotHint:
      "Sélectionnez un snapshot de revue (request_id ou tree_sha complet) pour ancrer le sous-fil.",
    accessDenied:
      "Le sous-fil de revue en lecture seule est réservé aux relecteurs du projet.",
    serviceUnavailable:
      "Aucun profil CLI de conseiller n'est disponible sur cet hôte. Utilisez dry_run pour consulter les faits serveur vérifiés.",
    errorGeneric:
      "Impossible de traiter la requête du sous-fil de revue.",
    summaryTitle: "Synthèse du conseiller",
    dryRunBadge: "dry_run · faits seuls",
    observedFactsTitle: "Faits observés (serveur)",
    hypothesesTitle: "Hypothèses du modèle (agent_hypothesis)",
    unknownsTitle: "Non observé / Inconnu",
    groundingSourcesTitle: "Sources de grounding",
    citedBadge: "cité",
    showAllFactsAction: "Afficher tous les faits",
    showCitedOnlyAction: "Afficher les faits cités",
    noHypothesesHint: "Aucune hypothèse de modèle dans cette réponse.",
    jumpToAnchorAction: "Aller au diff",
    confidenceGrounded: "étayé",
    confidenceTentative: "provisoire",
    confidenceSpeculative: "spéculatif",
    statusObserved: "observé",
    statusNotObserved: "non observé",
    statusUnknown: "inconnu",
  },
  ko: {
    panelTitle: "읽기 전용 리뷰 서브스레드",
    panelAriaLabel:
      "서버 사실에 기반한 임시 읽기 전용 어드바이저 리뷰 서브스레드",
    readOnlyBadge: "읽기 전용 · 0 tools",
    ephemeralBadge: "임시",
    privateExcludedBadge: "비공개 메모 격리됨",
    advisorBoundaryHint:
      "FactSheet, EpisodeTrace, 스냅샷, HunkProvenance, Evaluator 및 스펙에 근거한 임시 어드바이저입니다. 쓰기 도구 0개이며 팀 비공개 hunk 메모는 절대 주입되지 않습니다.",
    scopeLabel: "앵커 범위",
    scopeHunk: "Hunk",
    scopeFile: "파일",
    scopeDecisionDelta: "decision_delta",
    fileLabel: "파일",
    hunkLabel: "Hunk",
    wholeFileOption: "전체 파일",
    allDeltaFilesOption: "전체 델타 파일",
    questionPlaceholder:
      "이 hunk, 파일 또는 decision_delta에 대해 읽기 전용 어드바이저에게 질문하세요...",
    askAction: "어드바이저에게 질문",
    dryRunAction: "사실 미리보기 (dry_run)",
    clearAction: "지우기",
    loadingLabel: "서버 사실을 수집하고 읽기 전용 어드바이저에 질의 중...",
    emptyState:
      "아직 질문이 없습니다. 의도 이탈, HunkProvenance, Evaluator 검사 또는 decision_delta에 대해 물어보세요.",
    missingSnapshotHint:
      "서브스레드를 고정할 리뷰 스냅샷(request_id 또는 전체 tree_sha)을 선택하세요.",
    accessDenied:
      "읽기 전용 리뷰 서브스레드는 프로젝트 리뷰어 역할로 제한됩니다.",
    serviceUnavailable:
      "이 호스트에서 사용 가능한 어드바이저 CLI 프로필이 없습니다. dry_run으로 서버 검증 사실을 확인할 수 있습니다.",
    errorGeneric: "리뷰 서브스레드 요청을 완료하지 못했습니다.",
    summaryTitle: "어드바이저 요약",
    dryRunBadge: "dry_run · 사실만",
    observedFactsTitle: "관측된 사실 (서버)",
    hypothesesTitle: "모델 가설 (agent_hypothesis)",
    unknownsTitle: "미관측 / 알 수 없음",
    groundingSourcesTitle: "근거 소스",
    citedBadge: "인용됨",
    showAllFactsAction: "모든 사실 보기",
    showCitedOnlyAction: "인용된 사실만",
    noHypothesesHint: "이 응답에는 모델 가설이 없습니다.",
    jumpToAnchorAction: "diff로 이동",
    confidenceGrounded: "근거 있음",
    confidenceTentative: "잠정적",
    confidenceSpeculative: "추정",
    statusObserved: "관측됨",
    statusNotObserved: "미관측",
    statusUnknown: "알 수 없음",
  },
  "pt-BR": {
    panelTitle: "Subthread de revisão somente leitura",
    panelAriaLabel:
      "Subthread efêmera somente leitura com consultor fundamentado em fatos do servidor",
    readOnlyBadge: "somente leitura · 0 tools",
    ephemeralBadge: "efêmero",
    privateExcludedBadge: "notas privadas excluídas",
    advisorBoundaryHint:
      "Consultor efêmero (LLM-as-Advisor) baseado em FactSheet, EpisodeTrace, snapshots, HunkProvenance, Evaluator e especificações. Zero ferramentas de escrita; notas privadas da equipe nunca são injetadas.",
    scopeLabel: "Escopo do âncora",
    scopeHunk: "Hunk",
    scopeFile: "Arquivo",
    scopeDecisionDelta: "decision_delta",
    fileLabel: "Arquivo",
    hunkLabel: "Hunk",
    wholeFileOption: "Arquivo inteiro",
    allDeltaFilesOption: "Todos os arquivos do delta",
    questionPlaceholder:
      "Pergunte ao consultor somente leitura sobre este hunk, arquivo ou decision_delta...",
    askAction: "Perguntar ao consultor",
    dryRunAction: "Ver fatos (dry_run)",
    clearAction: "Limpar",
    loadingLabel:
      "Reunindo fatos verificados do servidor e consultando o consultor...",
    emptyState:
      "Ainda sem perguntas. Pergunte sobre desvio de intenção, HunkProvenance, verificações do Evaluator ou decision_delta.",
    missingSnapshotHint:
      "Selecione um snapshot de revisão (request_id ou tree_sha completo) para ancorar a subthread.",
    accessDenied:
      "A subthread de revisão somente leitura é restrita aos revisores do projeto.",
    serviceUnavailable:
      "Nenhum perfil CLI de consultor está disponível neste host. Use dry_run para inspecionar fatos verificados do servidor.",
    errorGeneric:
      "Não foi possível concluir a solicitação da subthread de revisão.",
    summaryTitle: "Resumo do consultor",
    dryRunBadge: "dry_run · apenas fatos",
    observedFactsTitle: "Fatos observados (servidor)",
    hypothesesTitle: "Hipóteses do modelo (agent_hypothesis)",
    unknownsTitle: "Não observado / Desconhecido",
    groundingSourcesTitle: "Fontes de grounding",
    citedBadge: "citado",
    showAllFactsAction: "Mostrar todos os fatos",
    showCitedOnlyAction: "Mostrar apenas citados",
    noHypothesesHint: "Nenhuma hipótese do modelo nesta resposta.",
    jumpToAnchorAction: "Ir para o diff",
    confidenceGrounded: "fundamentado",
    confidenceTentative: "tentativo",
    confidenceSpeculative: "especulativo",
    statusObserved: "observado",
    statusNotObserved: "não observado",
    statusUnknown: "desconhecido",
  },
};

export function getDiffReviewSubthreadLabels(
  locale: Locale,
): DiffReviewSubthreadLabels {
  return (
    DIFF_REVIEW_SUBTHREAD_LABELS[locale] ?? DIFF_REVIEW_SUBTHREAD_LABELS.en
  );
}
