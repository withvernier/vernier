package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"vernier/internal/ctx"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "vrn-compare:", err)
		os.Exit(1)
	}
}

func run(c context.Context, args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("vrn-compare", flag.ContinueOnError)
	flags.SetOutput(out)
	asJSON := flags.Bool("json", false, "вывести JSON")
	hub := flags.String("hub", "", "базовый URL Hub, токен в VRN_COMPARE_TOKEN")
	task := flags.String("task", "", "UUID задачи для чтения из Hub")
	flags.Usage = func() {
		fmt.Fprintln(out, "Сравнить решения CTX Hub без записи\n  vrn-compare [-json] FILE.json | -\n  vrn-compare [-json] -hub URL -task UUID")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	var snapshot ctx.Snapshot
	var err error
	switch {
	case *hub != "" && *task != "" && flags.NArg() == 0:
		snapshot, err = ctx.Fetch(c, *hub, *task, os.Getenv("VRN_COMPARE_TOKEN"))
	case *hub == "" && *task == "" && flags.NArg() == 1:
		if flags.Arg(0) != "-" {
			file, err := os.Open(flags.Arg(0))
			if err != nil {
				return err
			}
			defer file.Close()
			in = file
		}
		snapshot, err = ctx.Read(in)
	default:
		flags.Usage()
		return fmt.Errorf("нужен один источник данных")
	}
	if err != nil {
		return err
	}
	report, err := ctx.Compare(snapshot)
	if err != nil {
		return err
	}
	if *asJSON {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(report)
	}
	render(out, report)
	return nil
}

var messages = map[string]string{
	"accepted": "принят", "returned": "на доработке", "awaiting_review": "ожидает решения",
	"stale": "версия устарела", "withdrawn": "отозван", "unknown": "не хватает данных",
	"not_submitted": "не предъявлен", "missing_plan_approval": "нет подтверждения плана",
	"unapproved_draft": "новая редакция плана не утверждена", "missing_criteria": "нет критериев",
	"unassigned_criteria": "есть критерии без результата", "open_questions": "остались блокирующие вопросы",
	"invalid_request": "запрос решения не соответствует текущей версии",
	"pending_review":  "ожидается решение по запросу", "outstanding_results": "приняты не все результаты",
	"workflow_ready":        "признак готовности Workflow отличается от полноты решений",
	"continuity_acceptance": "статус приемки карточки отличается от полноты решений",
	"unknown_continuity":    "нет статуса приемки в карточке", "missing_continuity": "не получена карточка CTX",
	"missing_traceability": "нет данных о сценариях", "missing_spec_link": "нет явной связи со спецификацией",
	"no_declared_scenarios":    "нет обязательных сценариев в связи со спецификацией",
	"no_submission_check_link": "связь автоматических проверок с конкретной подачей не подтверждена",
	"passing":                  "пройден", "failing": "ошибка", "pending": "в ожидании", "unverified": "не проверен",
}

func render(out io.Writer, r ctx.Comparison) {
	card := r.Card
	fmt.Fprintf(out, "Задача %q   Workflow #%d\n", r.TaskID, r.Revision)
	fmt.Fprintf(out, "Принято %d из %d   ", card.Accepted, card.Required)
	if card.DecisionsComplete {
		fmt.Fprintln(out, "Решения подтверждены")
	} else {
		fmt.Fprintln(out, "Решения не завершены")
	}
	for _, p := range card.Parts {
		fmt.Fprintf(out, "  %q  %s", p.ID, messages[p.State])
		if p.Submission != "" {
			fmt.Fprintf(out, "  подача %q", p.Submission)
		}
		for _, criterion := range p.Criteria {
			fmt.Fprintf(out, "  %q v%d", criterion.Key, criterion.Submitted)
			if criterion.Submitted != criterion.Required {
				fmt.Fprintf(out, " -> v%d", criterion.Required)
			}
		}
		fmt.Fprintln(out)
	}
	for _, it := range card.Inbox {
		switch it.Action {
		case "approve":
			fmt.Fprintf(out, "Входящие для %q   согласовать план %.12q\n", it.Reviewer, it.Plan)
		case "accept", "return":
			action := "принять"
			if it.Action == "return" {
				action = "вернуть на доработку"
			}
			fmt.Fprintf(out, "Входящие для %q   %s %q, подача %q\n", it.Reviewer, action, it.Result, it.Submission)
		}
	}
	for _, k := range card.Uncovered {
		fmt.Fprintf(out, "Без результата   %q\n", k)
	}
	for _, item := range card.Blockers {
		fmt.Fprintln(out, "Ожидание  ", messages[item])
	}
	for _, check := range r.Scenarios {
		fmt.Fprintf(out, "Сценарий   %q / %q / %q   %s\n", check.Repo, check.Spec, check.Scenario, messages[check.State])
	}
	fmt.Fprintf(out, "CTX   ready=%t   приемка=%q   поиск=%q\n", *r.Ready, r.Continuity, r.Search)
	for _, item := range r.Differences {
		fmt.Fprintln(out, "Различие  ", messages[item])
	}
	for _, item := range r.Gaps {
		fmt.Fprintln(out, "Пробел    ", messages[item])
	}
}
