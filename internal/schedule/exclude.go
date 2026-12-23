package schedule

import (
	"context"
	"slices"
)

// BuildWithExcluded moves blocked candidates directly to Waiting before MWIS
// selection. The exclusion map uses TASK:PART keys and reason codes such as
// retry_cap and skipped. The snapshot still supplies all dependency states.
func BuildWithExcluded(ctx context.Context, snap Snapshot, requestedHolder string, opts Options, excluded map[string]string) Report {
	report, byKey := assess(ctx, snap, requestedHolder, opts, excluded)
	if report.Failure == nil {
		selectParts(snap, &report, byKey, opts.DerivedPaths)
	}
	return report
}

func excludedWaiting(t Task, p PartSpec, taskKey, code string) Waiting {
	message := "Automatic dispatch is blocked for this part."
	hint := "Ask the coordinator operator to review the dispatch."
	switch code {
	case "retry_cap":
		message = "The dispatch retry cap has been reached."
		hint = "Review the failed runs and ask the coordinator operator to retry the dispatch."
	case "skipped":
		message = "The dispatch for this plan version was skipped."
		hint = "Ask the coordinator operator to retry the skipped dispatch."
	}
	return Waiting{
		Task:        taskKey,
		Title:       t.Title,
		Part:        p.Key,
		Plan:        t.Plan,
		Repo:        t.Repo,
		Branch:      t.Branch,
		State:       p.State,
		Paths:       slices.Clone(p.Paths),
		Depends:     slices.Clone(p.Depends),
		Reason:      message,
		Reasons:     []Reason{{Code: code, Message: message}},
		UnblockHint: hint,
	}
}
