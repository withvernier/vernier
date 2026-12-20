package agentcli

import (
	"vernier/internal/agentcli/codecheck"
	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/delivery"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/deskcmd"
	"vernier/internal/agentcli/hooks"
	"vernier/internal/agentcli/workflow"
)

type (
	state               = deskclient.State
	source              = deskclient.Source
	letterCriterion     = deskclient.LetterCriterion
	letter              = deskclient.Letter
	binding             = deskclient.Binding
	handoff             = deskclient.Handoff
	task                = deskclient.Task
	diffComment         = deskclient.DiffComment
	part                = deskclient.Part
	review              = deskclient.Review
	object              = deskclient.Object
	participation       = deskclient.Participation
	criticalLetter      = deskclient.CriticalLetter
	criticalRef         = deskclient.CriticalRef
	questionImpact      = deskclient.QuestionImpact
	inputCheck          = deskclient.InputCheck
	row                 = deskclient.Row
	subscription        = delivery.Subscription
	scheduleReport      = workflow.ScheduleReport
	schedulePart        = workflow.SchedulePart
	scheduleStackBase   = workflow.ScheduleStackBase
	hookExitError       = hooks.ExitError
	hookRunBinding      = hooks.RunBinding
	fileSnapshot        = contextpack.FileSnapshot
	compactSpec         = codecheck.CompactSpec
	compactArchitecture = codecheck.CompactArchitecture
	evalCLIReport       = codecheck.EvalCLIReport
	regressionCLIReport = codecheck.RegressionCLIReport

	// Kong commands and domain helpers aliased from deskcmd.
	BriefCmd           = deskcmd.BriefCmd
	ShowCmd            = deskcmd.ShowCmd
	NextCmd            = deskcmd.NextCmd
	ThreadCmd          = deskcmd.ThreadCmd
	SearchCmd          = deskcmd.SearchCmd
	AskCmd             = deskcmd.AskCmd
	PlanCmd            = deskcmd.PlanCmd
	StartCmd           = deskcmd.StartCmd
	StopCmd            = deskcmd.StopCmd
	SubmitCmd          = deskcmd.SubmitCmd
	DiscoveryCmd       = deskcmd.DiscoveryCmd
	MetricsCmd         = deskcmd.MetricsCmd
	readyPart          = deskcmd.ReadyPart
	readyBlocked       = deskcmd.ReadyBlocked
	mergeWait          = deskcmd.MergeWait
	waitingResult      = deskcmd.WaitingResult
	auditWorktreeEntry = deskcmd.AuditWorktreeEntry
	proposalPlanRow    = deskcmd.ProposalPlanRow
	metricsProfile     = deskcmd.MetricsProfile
	metricsPhase       = deskcmd.MetricsPhase
)
