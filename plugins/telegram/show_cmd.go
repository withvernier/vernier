package telegram

import (
	"regexp"
	"strings"
)

const ShowCommandName = "show"

// ShowBotCommand returns the Telegram command menu entry for /show.
func ShowBotCommand() BotCommand {
	return BotCommand{Command: ShowCommandName, Description: "Детали задачи: /show TASK-N"}
}

func showInvalidHint(taskPrefix string) string {
	return "Укажите ключ задачи: /show " + NormalizeTaskPrefix(taskPrefix) + "-N"
}

func parseShowSlash(ev *InboundEvent, arg string, keyRe *regexp.Regexp) *InboundEvent {
	if keyRe == nil {
		keyRe = taskKeyRe
	}
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		return nil
	}
	key := strings.ToUpper(trimmed)
	if !keyRe.MatchString(key) {
		return nil
	}
	ev.Kind, ev.Command, ev.TaskKey = KindCommand, ShowCommandName, key
	return ev
}
