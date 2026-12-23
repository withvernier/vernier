import { type Locale, useLocale } from "@/lib/i18n";

function queueLabels(
  [title, recheck, review, waiting]: [title: string, recheck: string, review: string, waiting: string],
  [added, removed, updated]: [added: string, removed: string, updated: string],
  [order, checkout, check]: [order: string, checkout: string, check: string],
) {
  return { title, recheck, review, waiting, added, removed, updated, order, checkout, check };
}

const labels: Record<Locale, ReturnType<typeof queueLabels>> = {
  ru: queueLabels(
    ["Очередь изменилась", "Перед слиянием Desk проверит новый состав целиком.",
      "Принять новый состав", "Ждут завершения задачи"],
    ["Добавлены", "Выбыли", "Обновлены"],
    ["Изменился порядок веток", "Изменился режим обновления рабочей копии", "Изменился статус предварительной проверки"],
  ),
  en: queueLabels(
    ["Queue changed", "Desk will check the entire new batch before merging.",
      "Accept new batch", "Waiting for task completion"],
    ["Added", "Removed", "Updated"],
    ["Branch order changed", "Checkout mode changed", "Preflight status changed"],
  ),
  "zh-CN": queueLabels(
    ["队列已更改", "合并前，Desk 将检查整个新批次。",
      "接受新批次", "等待任务完成"],
    ["已添加", "已移除", "已更新"],
    ["分支顺序已更改", "检出模式已更改", "预检状态已更改"],
  ),
  ja: queueLabels(
    ["キューが変更されました", "マージ前に Desk が新しい組み合わせ全体を検証します。",
      "新しい構成を承認", "タスクの完了待ち"],
    ["追加", "削除", "更新"],
    ["ブランチの順序が変わりました", "チェックアウト方式が変わりました", "事前確認の状態が変わりました"],
  ),
  de: queueLabels(
    ["Warteschlange geändert", "Desk prüft vor dem Merge die gesamte neue Gruppe.",
      "Neue Gruppe übernehmen", "Warten auf Aufgabenabschluss"],
    ["Hinzugefügt", "Entfernt", "Aktualisiert"],
    ["Branch-Reihenfolge geändert", "Checkout-Modus geändert", "Status der Vorprüfung geändert"],
  ),
  es: queueLabels(
    ["La cola cambió", "Desk comprobará todo el nuevo lote antes de fusionarlo.",
      "Aceptar el nuevo lote", "Esperan a que se complete la tarea"],
    ["Añadidas", "Eliminadas", "Actualizadas"],
    ["Cambió el orden de las ramas", "Cambió el modo de checkout", "Cambió el estado de la comprobación previa"],
  ),
  fr: queueLabels(
    ["File modifiée", "Desk vérifiera tout le nouveau lot avant la fusion.",
      "Accepter le nouveau lot", "En attente de la fin de la tâche"],
    ["Ajoutées", "Retirées", "Actualisées"],
    ["Ordre des branches modifié", "Mode de récupération modifié", "État de la vérification préalable modifié"],
  ),
  ko: queueLabels(
    ["대기열 변경됨", "병합 전 Desk에서 새 묶음 전체를 검사합니다.",
      "새 구성 수락", "작업 완료 대기 중"],
    ["추가됨", "제거됨", "업데이트됨"],
    ["브랜치 순서 변경됨", "체크아웃 방식 변경됨", "사전 검사 상태 변경됨"],
  ),
  "pt-BR": queueLabels(
    ["Fila alterada", "O Desk verificará todo o novo lote antes da mesclagem.",
      "Aceitar novo lote", "Aguardando conclusão da tarefa"],
    ["Adicionadas", "Removidas", "Atualizadas"],
    ["Ordem das branches alterada", "Modo de checkout alterado", "Status da verificação prévia alterado"],
  ),
};

export function useQueueLabels() {
  const [locale] = useLocale();
  return labels[locale];
}
