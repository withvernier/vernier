package deskcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/hooks"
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
	inputRef          = deskclient.InputRef
	inputCheck        = deskclient.InputCheck
	multiFlag         = deskclient.MultiFlag
	revisionWaiter    = deskclient.RevisionWaiter
	scheduleReport    = workflow.ScheduleReport
	schedulePart      = workflow.SchedulePart
	scheduleActive    = workflow.ScheduleActive
	scheduleHolder    = workflow.ScheduleHolder
	scheduleReason    = workflow.ScheduleReason
	scheduleWaiting   = workflow.ScheduleWaiting
	scheduleStackBase = workflow.ScheduleStackBase
	targetHeadCache   = workflow.TargetHeadCache
	hookRunBinding    = hooks.RunBinding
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

func (r *Context) RunJSONWriter(fn func(out io.Writer) error) error {
	if !r.Pretty {
		return fn(r.Out)
	}
	var buf bytes.Buffer
	runErr := fn(&buf)
	raw := bytes.TrimSpace(buf.Bytes())
	if len(raw) > 0 {
		var indented bytes.Buffer
		if err := json.Indent(&indented, raw, "", "  "); err == nil {
			indented.WriteByte('\n')
			_, _ = r.Out.Write(indented.Bytes())
		} else {
			_, _ = r.Out.Write(buf.Bytes())
		}
	}
	return runErr
}

func (r *Context) ReadTask(key string) (state, task, error) {
	if !deskclient.TaskKey.MatchString(key) {
		return state{}, task{}, errors.New(deskclient.UsageText)
	}
	s, err := r.Client.Read(r.Ctx)
	if err != nil {
		return state{}, task{}, err
	}
	t, err := s.Lookup(key)
	if err != nil {
		return state{}, task{}, err
	}
	return s, t, nil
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
