package schedule

import (
	"context"
	"errors"
	"slices"
)

type AssessmentFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	cause   error
}

func (f *AssessmentFailure) Error() string { return f.Message }

func (f *AssessmentFailure) Unwrap() error { return f.cause }

func interruptedReport(report Report, tasks []Task, active map[[2]string]Active, err error) Report {
	failure := &AssessmentFailure{Code: "assessment_cancelled", Message: "Проверка расписания отменена", cause: err}
	if errors.Is(err, context.DeadlineExceeded) {
		failure.Code = "assessment_timeout"
		failure.Message = "Истекло время проверки расписания"
	}
	report.Failure = failure
	report.Compatible = []Part{}
	report.Waiting = []Waiting{}
	reason := Reason{Code: failure.Code, Message: failure.Message}
	for _, task := range tasks {
		if task.Kind == "group" || task.State != "results_due" || task.Verdict != "approve" {
			continue
		}
		for _, part := range task.Parts {
			if _, running := active[[2]string{task.Key(), part.Key}]; running || !part.Unfinished() {
				continue
			}
			report.Waiting = append(report.Waiting, Waiting{
				Task: task.Key(), Title: task.Title, Part: part.Key, Plan: task.Plan, Repo: task.Repo, State: part.State,
				Paths: slices.Clone(part.Paths), Depends: slices.Clone(part.Depends),
				Reason: reason.Message, Reasons: []Reason{reason}, UnblockHint: "Повторите проверку расписания",
			})
		}
	}
	return report
}
