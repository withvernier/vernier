package deskcmd

import (
	"context"
	"errors"
	"io"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
)

type (
	object            = deskclient.Object
	state             = deskclient.State
	source            = deskclient.Source
	letter            = deskclient.Letter
	binding           = deskclient.Binding
	handoff           = deskclient.Handoff
	task              = deskclient.Task
	part              = deskclient.Part
	review            = deskclient.Review
	participation     = deskclient.Participation
	row               = deskclient.Row
	affectSpec        = deskclient.AffectSpec
	multiFlag         = deskclient.MultiFlag
	revisionWaiter    = deskclient.RevisionWaiter
	scheduleReport    = workflow.ScheduleReport
	scheduleWaiting   = workflow.ScheduleWaiting
	scheduleStackBase = workflow.ScheduleStackBase
	targetHeadCache   = workflow.TargetHeadCache
)

// Context holds the execution context and Desk client for Kong command handlers.
type Context struct {
	Ctx    context.Context
	In     io.Reader
	Out    io.Writer
	Pretty bool
	Client *deskclient.Client
}

func (r *Context) WriteJSON(result object, err error) error {
	if err != nil {
		if result != nil {
			_ = deskclient.EncodeJSON(r.Out, result, r.Pretty)
		}
		return err
	}
	return deskclient.EncodeJSON(r.Out, result, r.Pretty)
}

func (r *Context) ReadTask(key string) (state, task, error) {
	if !deskclient.TaskKey.MatchString(key) {
		return state{}, task{}, errors.New(deskclient.UsageText)
	}
	return r.Client.ReadTaskSummary(r.Ctx, key)
}

func isKongFlagExplicit(kctx *kong.Context, name string) bool {
	if kctx == nil {
		return false
	}
	for _, p := range kctx.Path {
		if p.Flag != nil && p.Flag.Name == name {
			return true
		}
	}
	return false
}

func excerpt(text string, n int) string               { return deskclient.Excerpt(text, n) }
func appendUnique(dst []string, item string) []string { return deskclient.AppendUnique(dst, item) }
