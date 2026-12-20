package deskcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/deskclient"
)

var taskKeyPattern = regexp.MustCompile(`^VRN-[1-9][0-9]*$`)

func readBodyInput(body string, in io.Reader) (string, error) {
	if body != "-" {
		return strings.TrimSpace(body), nil
	}
	data, err := io.ReadAll(io.LimitReader(in, 128<<10))
	if err != nil || len(data) >= 128<<10 {
		return "", errors.New("проверьте размер и формат ввода")
	}
	return strings.TrimSpace(string(data)), nil
}

type ConsultOptions struct {
	Task   string
	Part   string
	To     string
	Rev    int64
	Body   string
	Reply  int64
	Holder string
}

// RunConsult opens the public task discussion for a colleague without granting write rights
// or altering the active work_run owner.
func RunConsult(c deskclient.Client, ctx context.Context, opts ConsultOptions, in io.Reader) (object, error) {
	if !taskKeyPattern.MatchString(opts.Task) {
		return nil, errors.New(deskclient.UsageText)
	}
	if opts.Part != "" && !deskclient.PartKey.MatchString(opts.Part) {
		return nil, errors.New("укажите часть в виде R1")
	}
	body, err := readBodyInput(opts.Body, in)
	if err != nil {
		return nil, err
	}
	to := strings.TrimSpace(opts.To)
	actor := strings.TrimSpace(opts.Holder)

	s, err := c.Read(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.Lookup(opts.Task)
	if err != nil {
		return nil, err
	}
	if opts.Part != "" && !slices.ContainsFunc(t.Parts, func(p part) bool { return p.Key == opts.Part }) {
		return nil, fmt.Errorf("часть %s не найдена в действующем плане задачи %s", opts.Part, t.Key())
	}

	if body == "" {
		if opts.Rev != 0 || opts.Reply != 0 {
			return nil, errors.New(deskclient.UsageText)
		}
		return buildConsultPacket(c, s, t, opts.Part, to), nil
	}

	if opts.Rev <= 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	if err := deskclient.CheckTaskRev(s, t, opts.Rev); err != nil {
		return nil, err
	}
	if opts.Reply != 0 {
		i := slices.IndexFunc(s.Data.Letters, func(l letter) bool {
			return l.ID == opts.Reply && l.Task == t.ID && l.Private != nil && !*l.Private
		})
		if i < 0 {
			return nil, errors.New("для консультации выберите публичное письмо этой задачи")
		}
	}
	msg := object{"action": "consult", "rev": opts.Rev, "task": t.ID, "body": body}
	if opts.Part != "" {
		msg["part"] = opts.Part
	}
	if to != "" {
		msg["recipient"] = to
	}
	if actor != "" {
		msg["holder"] = actor
	}
	if opts.Reply != 0 {
		msg["id"] = opts.Reply
	}
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return nil, errors.New("команда превышает 128 КиБ")
	}
	var res struct{ Rev, Letter int64 }
	if err := c.RequestForPart(ctx, "POST", "/api/action", raw, &res, "consult"); err != nil {
		return nil, fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Letter < 1 {
		return nil, errors.New("нет номера письма, проверьте почту до повтора")
	}
	outRev := deskclient.CommittedRev(res.Rev, deskclient.EffectiveWriteRev(s, opts.Rev))
	if fresh, err := c.Read(ctx); err == nil {
		if ft, err := fresh.Lookup(opts.Task); err == nil {
			s, t = fresh, ft
		}
	}
	out := buildConsultPacket(c, s, t, opts.Part, to)
	out["action"], out["letter"], out["url"], out["rev"] = "consult", res.Letter, c.Link("msg", res.Letter), outRev
	return out, nil
}

func buildConsultPacket(c deskclient.Client, s state, t task, partFilter, recipient string) object {
	levels := participation{}
	out := Describe(c, t, levels, s.Project)
	out["mode"] = "consult"
	out["write_access"] = false
	out["rev"] = s.Data.Rev
	out["project"] = s.Project
	out["participation"] = levels
	if recipient != "" {
		out["recipient"] = recipient
	}
	parts := make([]object, 0, len(t.Parts))
	for _, p := range t.Parts {
		item := object{"key": p.Key, "state": p.State, "version": p.Version, "criterion": p.Text, "paths": p.Paths}
		if p.Critical != nil {
			item["critical"] = p.Critical
		}
		parts = append(parts, item)
		if partFilter != "" && p.Key == partFilter {
			out["part"] = item
		}
	}
	out["parts"] = parts
	if pins, _, _ := contextpack.ProjectSources(c, s, t); len(pins) > 0 {
		out["sources"] = pins
	}
	// Strictly include only public task messages and exclude hidden parent references.
	visible := s.VisibleLetters()
	discussion := []object{}
	for _, l := range s.Data.Letters {
		if !visible[l.ID] || l.Task != t.ID {
			continue
		}
		row := object{
			"id": l.ID, "thread": l.Thread, "status": deskclient.LetterStatus(l),
			"title": l.Title, "body": l.Body, "sender": l.Sender, "url": c.Link("msg", l.ID),
		}
		if visible[l.Parent] {
			row["parent"] = l.Parent
		}
		if l.Critical != nil {
			row["critical"], row["obsolete"] = l.Critical, l.Obsolete
		}
		if len(l.Options) > 0 {
			row["options"], row["answer"], row["obsolete"] = l.Options, l.Answer, l.Obsolete
		}
		discussion = append(discussion, row)
	}
	sort.Slice(discussion, func(i, j int) bool { return discussion[i]["id"].(int64) < discussion[j]["id"].(int64) })
	out["discussion"] = discussion
	return out
}
