import Foundation

struct LiveAgentLabels {
    let panel, pin, empty, open, editor, changes, result, remind: String

    static func localized(_ locale: String? = nil) -> Self {
        switch VernierL10n.normalizeLocale(locale) ?? VernierL10n.currentLocale() {
        case "ru":
            return Self(panel: "Панель агентов", pin: "Поверх окон", empty: "Нет активных запусков",
                        open: "Открыть задачу", editor: "Открыть в редакторе", changes: "Показать изменения",
                        result: "Открыть результат", remind: "Напомнить через 10 минут")
        case "de":
            return Self(panel: "Agentenfenster", pin: "Im Vordergrund halten", empty: "Keine aktiven Läufe",
                        open: "Aufgabe öffnen", editor: "Im Editor öffnen", changes: "Änderungen anzeigen",
                        result: "Ergebnis öffnen", remind: "In 10 Minuten erinnern")
        case "es":
            return Self(panel: "Panel de agentes", pin: "Siempre visible", empty: "No hay ejecuciones activas",
                        open: "Abrir tarea", editor: "Abrir en el editor", changes: "Ver cambios",
                        result: "Abrir resultado", remind: "Recordar en 10 minutos")
        case "fr":
            return Self(panel: "Panneau des agents", pin: "Toujours au premier plan", empty: "Aucune exécution active",
                        open: "Ouvrir la tâche", editor: "Ouvrir dans l’éditeur", changes: "Voir les modifications",
                        result: "Ouvrir le résultat", remind: "Rappeler dans 10 minutes")
        case "pt-BR":
            return Self(panel: "Painel de agentes", pin: "Sempre visível", empty: "Nenhuma execução ativa",
                        open: "Abrir tarefa", editor: "Abrir no editor", changes: "Ver alterações",
                        result: "Abrir resultado", remind: "Lembrar em 10 minutos")
        case "ja":
            return Self(panel: "エージェントパネル", pin: "常に手前に表示", empty: "実行中のエージェントはありません",
                        open: "タスクを開く", editor: "エディタで開く", changes: "変更を表示",
                        result: "結果を開く", remind: "10 分後に通知")
        case "zh-CN":
            return Self(panel: "智能体面板", pin: "窗口置顶", empty: "没有正在运行的智能体",
                        open: "打开任务", editor: "在编辑器中打开", changes: "查看更改",
                        result: "打开结果", remind: "10 分钟后提醒")
        case "ko":
            return Self(panel: "에이전트 패널", pin: "항상 위에 표시", empty: "실행 중인 작업 없음",
                        open: "작업 열기", editor: "편집기에서 열기", changes: "변경 사항 보기",
                        result: "결과 열기", remind: "10분 후 알림")
        default:
            return Self(panel: "Agent Panel", pin: "Keep on Top", empty: "No active runs",
                        open: "Open Task", editor: "Open in Editor", changes: "Show Changes",
                        result: "Open Result", remind: "Remind Me in 10 Minutes")
        }
    }
}
