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
	searchResponse      = deskclient.SearchResponse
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
	unblockedTask       = deskclient.UnblockedTask
	optionUnblocks      = deskclient.OptionUnblocks
	decisionUnblocks    = deskclient.DecisionUnblocks
	affectSpec          = deskclient.AffectSpec
	inputRef            = deskclient.InputRef
	inputVersion        = deskclient.InputVersion
	inputCheck          = deskclient.InputCheck
	row                 = deskclient.Row
	journalQueryParams  = deskclient.JournalQueryParams
	multiFlag           = deskclient.MultiFlag
	revisionWaiter      = deskclient.RevisionWaiter
	notice              = delivery.Notice
	subscription        = delivery.Subscription
	scheduleReport      = workflow.ScheduleReport
	schedulePart        = workflow.SchedulePart
	scheduleActive      = workflow.ScheduleActive
	scheduleHolder      = workflow.ScheduleHolder
	scheduleReason      = workflow.ScheduleReason
	scheduleWaiting     = workflow.ScheduleWaiting
	scheduleStackBase   = workflow.ScheduleStackBase
	targetHeadCache     = workflow.TargetHeadCache
	hookExitError       = hooks.ExitError
	hookRunBinding      = hooks.RunBinding
	hookTaintWire       = hooks.TaintWire
	fileSnapshot        = contextpack.FileSnapshot
	compactSpec         = codecheck.CompactSpec
	compactADR          = codecheck.CompactADR
	compactComponent    = codecheck.CompactComponent
	compactArchitecture = codecheck.CompactArchitecture
	evalCmdList         = codecheck.EvalCmdList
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
	readyActive        = deskcmd.ReadyActive
	mergeWait          = deskcmd.MergeWait
	waitingResult      = deskcmd.WaitingResult
	auditWorktreeEntry = deskcmd.AuditWorktreeEntry
	proposalPlanRow    = deskcmd.ProposalPlanRow
	metricsProfile     = deskcmd.MetricsProfile
	metricsPhase       = deskcmd.MetricsPhase
)
