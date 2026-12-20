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

// consultCmd opens the public task discussion for a colleague without granting write rights
// or altering the active work_run owner.
func ConsultCmd(c deskclient.Client, ctx context.Context, args []string, in io.Reader) (object, error) {
	if len(args) == 0 || !taskKeyPattern.MatchString(args[0]) {
		return nil, errors.New(deskclient.UsageText)
	}
	key, rest := args[0], args[1:]
	f := deskclient.Flags("consult")
	partFilter := f.String("part", "", "")
	recipient := f.String("to", "", "")
	rev := f.Int64("rev", 0, "")
	bodyFlag := f.String("body", "", "")
	reply := f.Int64("reply", 0, "")
	holder := f.String("holder", "", "")
	if f.Parse(rest) != nil || f.NArg() != 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	if *partFilter != "" && !deskclient.PartKey.MatchString(*partFilter) {
		return nil, errors.New("укажите часть в виде R1")
	}
	body, err := readBodyInput(*bodyFlag, in)
	if err != nil {
		return nil, err
	}
	to := strings.TrimSpace(*recipient)
	actor := strings.TrimSpace(*holder)

	s, err := c.Read(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.Lookup(key)
	if err != nil {
		return nil, err
	}
	if *partFilter != "" && !slices.ContainsFunc(t.Parts, func(p part) bool { return p.Key == *partFilter }) {
		return nil, fmt.Errorf("часть %s не найдена в действующем плане задачи %s", *partFilter, t.Key())
	}

	if body == "" {
		if *rev != 0 || *reply != 0 {
			return nil, errors.New(deskclient.UsageText)
		}
		return buildConsultPacket(c, s, t, *partFilter, to), nil
	}

	if *rev <= 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	if err := deskclient.CheckTaskRev(s, t, *rev); err != nil {
		return nil, err
	}
	if *reply != 0 {
		i := slices.IndexFunc(s.Data.Letters, func(l letter) bool {
			return l.ID == *reply && l.Task == t.ID && l.Private != nil && !*l.Private
		})
		if i < 0 {
			return nil, errors.New("для консультации выберите публичное письмо этой задачи")
		}
	}
	msg := object{"action": "consult", "rev": *rev, "task": t.ID, "body": body}
	if *partFilter != "" {
		msg["part"] = *partFilter
	}
	if to != "" {
		msg["recipient"] = to
	}
	if actor != "" {
		msg["holder"] = actor
	}
	if *reply != 0 {
		msg["id"] = *reply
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
	outRev := deskclient.CommittedRev(res.Rev, deskclient.EffectiveWriteRev(s, *rev))
	if fresh, err := c.Read(ctx); err == nil {
		if ft, err := fresh.Lookup(key); err == nil {
			s, t = fresh, ft
		}
	}
	out := buildConsultPacket(c, s, t, *partFilter, to)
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
