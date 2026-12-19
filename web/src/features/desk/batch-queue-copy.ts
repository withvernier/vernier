import { type Locale, useLocale } from "@/lib/i18n";

interface QueueLabels {
  title: string;
  recheck: string;
  review: string;
  waiting: string;
  added: string;
  removed: string;
  updated: string;
  order: string;
  checkout: string;
  check: string;
}

const labels: Record<Locale, QueueLabels> = {
  ru: {
    title: "Очередь изменилась", recheck: "Перед слиянием Desk проверит новый состав целиком.",
    review: "Принять новый состав", waiting: "Ждут завершения задачи",
    added: "Добавлены", removed: "Выбыли", updated: "Обновлены",
    order: "Изменился порядок веток", checkout: "Изменился режим обновления рабочей копии", check: "Изменился статус предварительной проверки",
  },
  en: {
    title: "Queue changed", recheck: "Desk will check the entire new batch before merging.",
    review: "Accept new batch", waiting: "Waiting for task completion",
    added: "Added", removed: "Removed", updated: "Updated",
    order: "Branch order changed", checkout: "Checkout mode changed", check: "Preflight status changed",
  },
  "zh-CN": {
    title: "队列已更改", recheck: "合并前，Desk 将检查整个新批次。",
    review: "接受新批次", waiting: "等待任务完成",
    added: "已添加", removed: "已移除", updated: "已更新",
    order: "分支顺序已更改", checkout: "检出模式已更改", check: "预检状态已更改",
  },
  ja: {
    title: "キューが変更されました", recheck: "マージ前に Desk が新しい組み合わせ全体を検証します。",
    review: "新しい構成を承認", waiting: "タスクの完了待ち",
    added: "追加", removed: "削除", updated: "更新",
    order: "ブランチの順序が変わりました", checkout: "チェックアウト方式が変わりました", check: "事前確認の状態が変わりました",
  },
  de: {
    title: "Warteschlange geändert", recheck: "Desk prüft vor dem Merge die gesamte neue Gruppe.",
    review: "Neue Gruppe übernehmen", waiting: "Warten auf Aufgabenabschluss",
    added: "Hinzugefügt", removed: "Entfernt", updated: "Aktualisiert",
    order: "Branch-Reihenfolge geändert", checkout: "Checkout-Modus geändert", check: "Status der Vorprüfung geändert",
  },
  es: {
    title: "La cola cambió", recheck: "Desk comprobará todo el nuevo lote antes de fusionarlo.",
    review: "Aceptar el nuevo lote", waiting: "Esperan a que se complete la tarea",
    added: "Añadidas", removed: "Eliminadas", updated: "Actualizadas",
    order: "Cambió el orden de las ramas", checkout: "Cambió el modo de checkout", check: "Cambió el estado de la comprobación previa",
  },
  fr: {
    title: "File modifiée", recheck: "Desk vérifiera tout le nouveau lot avant la fusion.",
    review: "Accepter le nouveau lot", waiting: "En attente de la fin de la tâche",
    added: "Ajoutées", removed: "Retirées", updated: "Actualisées",
    order: "Ordre des branches modifié", checkout: "Mode de récupération modifié", check: "État de la vérification préalable modifié",
  },
  ko: {
    title: "대기열 변경됨", recheck: "병합 전 Desk에서 새 묶음 전체를 검사합니다.",
    review: "새 구성 수락", waiting: "작업 완료 대기 중",
    added: "추가됨", removed: "제거됨", updated: "업데이트됨",
    order: "브랜치 순서 변경됨", checkout: "체크아웃 방식 변경됨", check: "사전 검사 상태 변경됨",
  },
  "pt-BR": {
    title: "Fila alterada", recheck: "O Desk verificará todo o novo lote antes da mesclagem.",
    review: "Aceitar novo lote", waiting: "Aguardando conclusão da tarefa",
    added: "Adicionadas", removed: "Removidas", updated: "Atualizadas",
    order: "Ordem das branches alterada", checkout: "Modo de checkout alterado", check: "Status da verificação prévia alterado",
  },
};

export function useQueueLabels() {
  const [locale] = useLocale();
  return labels[locale];
}
