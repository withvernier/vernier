import type { Locale } from "@/lib/i18n/types";

const ru = {
  checks: "Проверки", passed: "Пройдено", failed: "Ошибка", missing: "Нет данных",
  skipped: "Пропущено", stale: "Другая ревизия", uncertain: "Не подтверждено",
  dirty: "После проверки изменились файлы", required: "Обязательно",
  pair: "В парном режиме ручная отметка не подтверждает запуск тестов.",
  noLogs: "Для этой ревизии нет логов исполнителя", run: "Запуск",
  unknown: "Нет данных об условиях запуска",
  env: "Переданы", note: "Использование сервисов не подтверждено.",
};

export const proofLabels: Record<Locale, typeof ru> = {
  ru,
  en: {
    checks: "Checks", passed: "Passed", failed: "Failed", missing: "No evidence",
    skipped: "Skipped", stale: "Different revision", uncertain: "Unverified",
    dirty: "Files changed during evaluation", required: "Required",
    pair: "In pair mode, manual confirmation does not verify test execution.",
    noLogs: "No runner logs for this revision", run: "Run",
    unknown: "Run details unavailable", env: "Inherited", note: "Service use is unconfirmed.",
  },
  "zh-CN": {
    checks: "检查", passed: "通过", failed: "失败", missing: "没有证据",
    skipped: "已跳过", stale: "版本不同", uncertain: "未验证",
    dirty: "检查期间文件已更改", required: "必需",
    pair: "结对模式下，手动确认不能证明测试已运行。",
    noLogs: "此版本没有运行日志", run: "运行",
    unknown: "无运行详情", env: "继承", note: "尚未确认服务的使用情况。",
  },
  ja: {
    checks: "チェック", passed: "合格", failed: "失敗", missing: "証拠なし",
    skipped: "スキップ", stale: "別のリビジョン", uncertain: "未確認",
    dirty: "検証中にファイルが変更されました", required: "必須",
    pair: "ペアモードの手動確認ではテスト実行を証明できません。",
    noLogs: "このリビジョンの実行ログはありません", run: "実行",
    unknown: "実行情報なし", env: "継承", note: "サービスの使用は未確認です。",
  },
  de: {
    checks: "Prüfungen", passed: "Bestanden", failed: "Fehler", missing: "Kein Nachweis",
    skipped: "Übersprungen", stale: "Andere Revision", uncertain: "Unbestätigt",
    dirty: "Dateien bei der Prüfung geändert", required: "Erforderlich",
    pair: "Eine manuelle Bestätigung im Paarmodus belegt keinen Testlauf.",
    noLogs: "Keine Ausführungsprotokolle für diese Revision", run: "Ausführung",
    unknown: "Keine Laufdetails", env: "Geerbt", note: "Dienstnutzung unbestätigt.",
  },
  es: {
    checks: "Comprobaciones", passed: "Superada", failed: "Error", missing: "Sin pruebas",
    skipped: "Omitida", stale: "Otra revisión", uncertain: "Sin verificar",
    dirty: "Archivos modificados durante la comprobación", required: "Obligatoria",
    pair: "En modo pareja, la confirmación manual no acredita la ejecución de pruebas.",
    noLogs: "Sin registros de ejecución para esta revisión", run: "Ejecución",
    unknown: "Sin detalles de ejecución", env: "Heredado", note: "Uso de servicios sin confirmar.",
  },
  fr: {
    checks: "Vérifications", passed: "Réussie", failed: "Échec", missing: "Aucune preuve",
    skipped: "Ignorée", stale: "Autre révision", uncertain: "Non vérifiée",
    dirty: "Fichiers modifiés durant la vérification", required: "Obligatoire",
    pair: "En binôme, une confirmation manuelle ne prouve pas l’exécution des tests.",
    noLogs: "Aucun journal pour cette révision", run: "Exécution",
    unknown: "Détails indisponibles", env: "Hérité", note: "Utilisation des services non confirmée.",
  },
  ko: {
    checks: "검사", passed: "통과", failed: "실패", missing: "증거 없음",
    skipped: "건너뜀", stale: "다른 리비전", uncertain: "미확인",
    dirty: "검사 중 파일 변경됨", required: "필수",
    pair: "페어 모드의 수동 확인은 테스트 실행을 증명하지 않습니다.",
    noLogs: "이 리비전의 실행 로그 없음", run: "실행",
    unknown: "실행 정보 없음", env: "상속됨", note: "서비스 사용 미확인.",
  },
  "pt-BR": {
    checks: "Verificações", passed: "Aprovada", failed: "Falha", missing: "Sem evidência",
    skipped: "Ignorada", stale: "Outra revisão", uncertain: "Não confirmada",
    dirty: "Arquivos alterados durante a verificação", required: "Obrigatória",
    pair: "No modo em par, a confirmação manual não comprova a execução de testes.",
    noLogs: "Sem registros de execução para esta revisão", run: "Execução",
    unknown: "Detalhes indisponíveis", env: "Herdado", note: "Uso dos serviços não confirmado.",
  },
};
