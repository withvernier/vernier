package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli"
	"vernier/internal/i18n"
)

var publicRootCommands = []string{
	"login", "logout", "setup", "init", "doctor", "status", "open", "desk", "demo", "backup",
	"worktree", "pair", "close", "journal", "metrics", "rag", "trace",
	"mcp", "version", "completion", "i18n", "agent",
}

var operatorHelpTopics = map[string]string{
	"init":     "cli.help.init",
	"doctor":   "cli.help.doctor",
	"desk":     "cli.help.desk",
	"backup":   "cli.help.backup",
	"worktree": "cli.help.worktree",
	"i18n":     "cli.help.i18n",
}

func printOperatorHelp(out io.Writer, cmd string) error {
	return printOperatorHelpLocalized(out, agentcli.ResolveCLILocale(""), cmd)
}

func printOperatorHelpLocalized(out io.Writer, loc i18n.Locale, cmd string) error {
	key, ok := operatorHelpTopics[cmd]
	if !ok {
		return nil
	}
	_, err := fmt.Fprintln(out, i18n.T(loc, key))
	return err
}

func localizedRootKongHelp(loc i18n.Locale) kong.HelpPrinter {
	return func(options kong.HelpOptions, ctx *kong.Context) error {
		var buf bytes.Buffer
		origOut := ctx.Stdout
		ctx.Stdout = &buf
		err := kong.DefaultHelpPrinter(options, ctx)
		ctx.Stdout = origOut
		if err != nil {
			return err
		}
		text := buf.String()
		if label := i18n.T(loc, "cli.usage.label"); label != "" && label != "Usage" && strings.HasPrefix(text, "Usage:") {
			text = label + ":" + strings.TrimPrefix(text, "Usage:")
		}
		_, err = io.WriteString(origOut, text)
		return err
	}
}

func splitRootCommandAndArgs(args []string) (cmd string, rest []string, leadingMeta bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return "", nil, leadingMeta
		}
		if arg == "-h" || arg == "--help" || arg == "-V" || arg == "-version" || arg == "--version" {
			leadingMeta = true
			continue
		}
		if _, hasEq, ok := isRootValueFlag(arg); ok {
			if !hasEq {
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return arg, args[i+1:], leadingMeta
	}
	return "", nil, leadingMeta
}

func structuredSubcommandFlagSpecs(subcmd string) (valueFlags, boolFlags map[string]bool, ok bool) {
	valueFlags = map[string]bool{
		"port": true, "lang": true, "server": true, "project": true, "token": true, "ca-cert": true, "profile": true,
	}
	boolFlags = map[string]bool{}
	switch subcmd {
	case "setup":
		boolFlags = map[string]bool{"dry-run": true, "force": true, "install-bin": true, "diff": true}
	case "close":
		valueFlags["status"], valueFlags["by"], valueFlags["reason"] = true, true, true
	case "status", "version", "i18n", "login", "logout":
		boolFlags = map[string]bool{"json": true}
	case "open":
		boolFlags = map[string]bool{"print": true}
	case "trace":
		valueFlags["source"] = true
	case "demo":
		boolFlags = map[string]bool{"open": true, "reset": true}
		valueFlags["data"], valueFlags["pg-mode"], valueFlags["ui-dir"] = true, true, true
	case "mcp", "completion":
	default:
		return nil, nil, false
	}
	return valueFlags, boolFlags, true
}

func extractRootLangFlag(args []string) string {
	lang := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return lang
		}
		if val, consumed, matched := parseLangFlagToken(args, i); matched {
			lang = val
			i += consumed
			continue
		}
		if _, hasEq, ok := isRootValueFlag(arg); ok {
			if !hasEq {
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		valueFlags, _, isStructured := structuredSubcommandFlagSpecs(arg)
		if !isStructured {
			return lang
		}
		if subLang, found := extractStructuredSubcommandLang(args[i+1:], valueFlags); found {
			return subLang
		}
		return lang
	}
	return lang
}

func extractStructuredSubcommandLang(args []string, valueFlags map[string]bool) (string, bool) {
	lang := ""
	found := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return lang, found
		}
		if val, consumed, matched := parseLangFlagToken(args, i); matched {
			lang, found = val, true
			i += consumed
			continue
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			continue
		}
		trimmed := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
		name, _, hasEq := strings.Cut(trimmed, "=")
		if valueFlags[name] && !hasEq {
			i++
		}
	}
	return lang, found
}

func parseLangFlagToken(args []string, idx int) (val string, consumed int, matched bool) {
	arg := args[idx]
	if arg == "-lang" || arg == "--lang" {
		if idx+1 < len(args) {
			return args[idx+1], 1, true
		}
		return "", 0, true
	}
	if v, ok := strings.CutPrefix(arg, "-lang="); ok {
		return v, 0, true
	}
	if v, ok := strings.CutPrefix(arg, "--lang="); ok {
		return v, 0, true
	}
	return "", 0, false
}

type CompletionCmd struct {
	Shell string `arg:"" help:"Целевая оболочка: bash, zsh или fish."`
}

func (c *CompletionCmd) Run(env *ctxRunEnv) error {
	script, err := completionScriptLocalized(env.locale, c.Shell)
	if err != nil {
		return err
	}
	_, err = io.WriteString(env.out, script)
	return err
}

func completionScriptLocalized(loc i18n.Locale, shell string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "bash":
		return bashCompletionScript, nil
	case "zsh":
		return zshCompletionScript, nil
	case "fish":
		return fishCompletionScript, nil
	default:
		return "", errors.New(i18n.T(loc, "cli.error.unsupported_shell", "shell", shell))
	}
}

const bashCompletionScript = `# bash completion for vrn
_vrn_completions() {
  local cur prev cmd
  COMPREPLY=()
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev="${COMP_WORDS[COMP_CWORD-1]}"
  cmd="${COMP_WORDS[1]}"

  local root_cmds="login logout setup init doctor status open desk demo backup worktree pair close journal metrics rag trace mcp version completion i18n agent"
  local agent_cmds="brief show next thread review search proposal discover progress ask critical plan start stop submit metrics inbox watch ack doctor worktree spec adr arch code context check check-write test-guard evaluate artifact discovery audit consult handoff wait wave journal rag research friction merge-checks merge-sync intake fleet"

  if [[ $COMP_CWORD -eq 1 ]]; then
    COMPREPLY=( $(compgen -W "$root_cmds --server --project --token --ca-cert --profile --port --version --help" -- "$cur") )
    return 0
  fi

  case "$cmd" in
    agent)
      if [[ $COMP_CWORD -eq 2 ]]; then
        COMPREPLY=( $(compgen -W "$agent_cmds --port --pretty --help" -- "$cur") )
      fi
      ;;
    open)
      COMPREPLY=( $(compgen -W "inbox tasks proposals knowledge threads mail day activity --print" -- "$cur") )
      ;;
    desk)
      COMPREPLY=( $(compgen -W "start stop restart status --ui-dir --pg-mode" -- "$cur") )
      ;;
    demo)
      COMPREPLY=( $(compgen -W "--port --data --pg-mode --ui-dir --open --reset --help" -- "$cur") )
      ;;
    backup)
      COMPREPLY=( $(compgen -W "create verify restore prune" -- "$cur") )
      ;;
    worktree)
      COMPREPLY=( $(compgen -W "audit prune" -- "$cur") )
      ;;
    pair)
      COMPREPLY=( $(compgen -W "start finish abort" -- "$cur") )
      ;;
    journal)
      COMPREPLY=( $(compgen -W "export" -- "$cur") )
      ;;
    metrics)
      COMPREPLY=( $(compgen -W "--window --export --out --help" -- "$cur") )
      ;;
    rag)
      COMPREPLY=( $(compgen -W "mount unmount reindex status model" -- "$cur") )
      ;;
    trace)
      if [[ $COMP_CWORD -eq 2 ]]; then
        COMPREPLY=( $(compgen -W "import" -- "$cur") )
      elif [[ ${COMP_WORDS[2]} == import ]]; then
        if [[ $prev == --source ]]; then
          COMPREPLY=( $(compgen -W "codex agy claude cursor opencode auto" -- "$cur") )
        else
          COMPREPLY=( $(compgen -W "--source --help" -- "$cur") )
        fi
      fi
      ;;
    completion)
      COMPREPLY=( $(compgen -W "bash zsh fish" -- "$cur") )
      ;;
    status|version|i18n)
      COMPREPLY=( $(compgen -W "--json --help" -- "$cur") )
      ;;
  esac
}
complete -F _vrn_completions vrn
`

const zshCompletionScript = `#compdef vrn

_vrn() {
  local -a root_cmds agent_cmds
  root_cmds=(
    'login:Войти на удалённый сервер vrn-desk'
    'logout:Удалить сохранённый токен удалённого сервера vrn-desk'
    'setup:Настроить навыки agy/codex, правила vrn.rules и окружение'
    'init:Инициализировать OpenSpec и хуки agy/codex в репозитории'
    'doctor:Проверить состояние среды, хуков, правил и vrn-desk'
    'status:Показать краткую сводку Почты, решений и слияний'
    'open:Открыть раздел Почты или сущность VRN-N в браузере'
    'desk:Управление локальным сервером vrn-desk'
    'demo:Запустить zero-config учебный Sliding Desk на порту 8792'
    'backup:Резервное копирование PostgreSQL'
    'worktree:Аудит и безопасная очистка Git worktree'
    'pair:Интерактивный операторский режим pair fast-track'
    'close:Закрыть одну или несколько задач'
    'journal:Экспорт Дневника Координатора в Markdown/JSON'
    'metrics:Метрики оптимизации харнеса и скилла (skill_sha), FPY и OTel'
    'rag:Управление локальной базой знаний RAG'
    'trace:Import scrubbed local agent traces'
    'mcp:Локальный stdio-прокси MCP'
    'version:Показать версию и метаданные сборки'
    'completion:Сгенерировать автодополнение для bash, zsh или fish'
    'i18n:Показать активную локаль CLI и каталоги локализации'
    'agent:Непривилегированный интерфейс ИИ-агента'
  )
  agent_cmds=(
    brief show next thread review search proposal discover progress ask critical
    plan start stop submit metrics inbox watch ack doctor worktree spec adr arch
    code context check check-write test-guard evaluate artifact discovery audit
    consult handoff wait wave journal rag research friction merge-checks
    merge-sync intake fleet
  )

  if (( CURRENT == 2 )); then
    _describe 'command' root_cmds
    return
  fi

  case "$words[2]" in
    agent)
      if (( CURRENT == 3 )); then
        compadd -- $agent_cmds --port --pretty --help
      fi
      ;;
    open)
      compadd -- inbox tasks proposals knowledge threads mail day activity --print
      ;;
    desk)
      compadd -- start stop restart status --ui-dir --pg-mode
      ;;
    demo)
      compadd -- --port --data --pg-mode --ui-dir --open --reset --help
      ;;
    backup)
      compadd -- create verify restore prune
      ;;
    worktree)
      compadd -- audit prune
      ;;
    pair)
      compadd -- start finish abort
      ;;
    journal)
      compadd -- export
      ;;
    metrics)
      compadd -- --window --export --out --help
      ;;
    rag)
      compadd -- mount unmount reindex status model
      ;;
    trace)
      if (( CURRENT == 3 )); then
        compadd -- import
      elif [[ $words[3] == import ]]; then
        if [[ $words[CURRENT-1] == --source ]]; then
          compadd -- codex agy claude cursor opencode auto
        else
          compadd -- --source --help
        fi
      fi
      ;;
    completion)
      compadd -- bash zsh fish
      ;;
    status|version|i18n)
      compadd -- --json --help
      ;;
  esac
}
compdef _vrn vrn
`

const fishCompletionScript = `# fish completion for vrn
complete -c vrn -f
complete -c vrn -n '__fish_use_subcommand' -a 'login' -d 'Войти на удалённый сервер vrn-desk'
complete -c vrn -n '__fish_use_subcommand' -a 'logout' -d 'Удалить сохранённый токен удалённого сервера'
complete -c vrn -n '__fish_use_subcommand' -a 'setup' -d 'Настроить навыки, правила и окружение'
complete -c vrn -n '__fish_use_subcommand' -a 'init' -d 'Инициализировать OpenSpec и хуки'
complete -c vrn -n '__fish_use_subcommand' -a 'doctor' -d 'Проверить среду и vrn-desk'
complete -c vrn -n '__fish_use_subcommand' -a 'status' -d 'Показать сводку Почты, задач и слияний'
complete -c vrn -n '__fish_use_subcommand' -a 'open' -d 'Открыть раздел Почты или VRN-N в браузере'
complete -c vrn -n '__fish_use_subcommand' -a 'desk' -d 'Управление сервером vrn-desk'
complete -c vrn -n '__fish_use_subcommand' -a 'demo' -d 'Запустить zero-config учебный Sliding Desk'
complete -c vrn -n '__fish_use_subcommand' -a 'backup' -d 'Резервное копирование PostgreSQL'
complete -c vrn -n '__fish_use_subcommand' -a 'worktree' -d 'Аудит и очистка Git worktree'
complete -c vrn -n '__fish_use_subcommand' -a 'pair' -d 'Операторский режим pair fast-track'
complete -c vrn -n '__fish_use_subcommand' -a 'close' -d 'Закрыть задачи (cancelled/superseded)'
complete -c vrn -n '__fish_use_subcommand' -a 'journal' -d 'Экспорт Дневника Координатора'
complete -c vrn -n '__fish_use_subcommand' -a 'metrics' -d 'Метрики оптимизации, FPY и OTel'
complete -c vrn -n '__fish_use_subcommand' -a 'rag' -d 'Управление базой знаний RAG'
complete -c vrn -n '__fish_use_subcommand' -a 'trace' -d 'Import scrubbed local agent traces'
complete -c vrn -n '__fish_use_subcommand' -a 'mcp' -d 'Локальный stdio-прокси MCP'
complete -c vrn -n '__fish_use_subcommand' -a 'version' -d 'Показать версию сборки'
complete -c vrn -n '__fish_use_subcommand' -a 'completion' -d 'Сгенерировать автодополнение оболочки'
complete -c vrn -n '__fish_use_subcommand' -a 'i18n' -d 'Показать локаль CLI и каталоги локализации'
complete -c vrn -n '__fish_use_subcommand' -a 'agent' -d 'Интерфейс ИИ-агента'
complete -c vrn -n '__fish_seen_subcommand_from open' -a 'inbox tasks proposals knowledge threads mail day activity'
complete -c vrn -n '__fish_seen_subcommand_from desk' -a 'start stop restart status'
complete -c vrn -n '__fish_seen_subcommand_from backup' -a 'create verify restore prune'
complete -c vrn -n '__fish_seen_subcommand_from worktree' -a 'audit prune'
complete -c vrn -n '__fish_seen_subcommand_from pair' -a 'start finish abort'
complete -c vrn -n '__fish_seen_subcommand_from journal' -a 'export'
complete -c vrn -n '__fish_seen_subcommand_from rag' -a 'mount unmount reindex status model'
complete -c vrn -n '__fish_seen_subcommand_from trace; and not __fish_seen_subcommand_from import' -a 'import'
complete -c vrn -n '__fish_seen_subcommand_from trace; and __fish_seen_subcommand_from import' -l source -x -a 'codex agy claude cursor opencode auto'
complete -c vrn -n '__fish_seen_subcommand_from completion' -a 'bash zsh fish'
complete -c vrn -n '__fish_seen_subcommand_from agent' -a 'brief show next thread review search proposal discover progress ask critical plan start stop submit metrics inbox watch ack doctor worktree spec adr arch code context check check-write test-guard evaluate artifact discovery audit consult handoff wait wave journal rag research friction merge-checks merge-sync intake fleet'
`
