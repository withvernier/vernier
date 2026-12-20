package codecheck

import (
	"context"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/eval"
)

type (
	object    = deskclient.Object
	state     = deskclient.State
	task      = deskclient.Task
	part      = deskclient.Part
	row       = deskclient.Row
	multiFlag = deskclient.MultiFlag
)

type EvaluateHooks struct {
	RecordEvalArtifact       func(ctx context.Context, dir string, report eval.Report) bool
	RecordRegressionArtifact func(ctx context.Context, dir string, report eval.RegressionReport) bool
}

func excerpt(text string, n int) string { return deskclient.Excerpt(text, n) }
