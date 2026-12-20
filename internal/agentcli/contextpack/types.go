package contextpack

import (
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
)

type (
	object            = deskclient.Object
	state             = deskclient.State
	source            = deskclient.Source
	letter            = deskclient.Letter
	binding           = deskclient.Binding
	task              = deskclient.Task
	diffComment       = deskclient.DiffComment
	part              = deskclient.Part
	review            = deskclient.Review
	row               = deskclient.Row
	scheduleStackBase = workflow.ScheduleStackBase
	targetHeadCache   = workflow.TargetHeadCache
)

func excerpt(text string, n int) string { return deskclient.Excerpt(text, n) }
