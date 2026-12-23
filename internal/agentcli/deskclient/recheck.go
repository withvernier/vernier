package deskclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func ParseInputRef(s State, raw string) (InputRef, error) {
	raw = strings.TrimSpace(raw)
	taskPart, partStr, ok := strings.Cut(raw, ":")
	if !ok || !TaskKey.MatchString(taskPart) || !PartKey.MatchString(partStr) {
		return InputRef{}, errors.New("укажите входную зависимость в виде VRN-N:R1")
	}
	target, err := s.Lookup(taskPart)
	if err != nil {
		return InputRef{}, fmt.Errorf("входная задача %s не найдена", taskPart)
	}
	if target.Kind == "group" {
		return InputRef{}, fmt.Errorf("входная зависимость %s не может указывать на группу", taskPart)
	}
	return InputRef{Task: target.ID, Part: partStr}, nil
}

func FormatInputPair(inputs []InputVersion) string {
	labels := make([]string, 0, len(inputs))
	for _, in := range inputs {
		ver := ""
		if in.Version > 0 {
			ver = fmt.Sprintf(" v%d", in.Version)
		}
		if in.Title != "" {
			labels = append(labels, fmt.Sprintf("%s (%s %s%s)", in.Title, in.Task, in.Part, ver))
		} else {
			labels = append(labels, fmt.Sprintf("%s %s%s", in.Task, in.Part, ver))
		}
	}
	return strings.Join(labels, " + ")
}

func (c Client) FormatInputVersion(in InputVersion) Object {
	row := Object{
		"task": in.Task,
		"part": in.Part,
	}
	if in.Title != "" {
		row["title"] = in.Title
	}
	if in.Task != "" {
		row["task_url"] = c.EffectiveBaseURL() + "/#" + in.Task
	}
	if in.RequestID > 0 {
		row["request_id"] = in.RequestID
		row["url"] = c.Link("review", in.RequestID)
	}
	if in.Version > 0 {
		row["version"] = in.Version
	}
	if in.CriterionRev > 0 {
		row["criterion_rev"] = in.CriterionRev
	}
	if in.ArtifactRef != "" {
		row["artifact_ref"] = in.ArtifactRef
	}
	return row
}

func (c Client) FormatInputCheck(ic InputCheck) Object {
	inputs := make([]Object, 0, len(ic.Inputs))
	for _, in := range ic.Inputs {
		inputs = append(inputs, c.FormatInputVersion(in))
	}
	row := Object{
		"id":        ic.ID,
		"plan":      ic.Plan,
		"part":      ic.Part,
		"status":    ic.Status,
		"is_latest": ic.IsLatest,
		"digest":    ic.Digest,
		"summary":   FormatInputPair(ic.Inputs),
		"inputs":    inputs,
	}
	if ic.OpenedAt != "" {
		row["opened_at"] = ic.OpenedAt
	}
	if ic.Passed != nil {
		row["passed"] = *ic.Passed
	}
	if ic.Evidence != "" {
		row["evidence"] = ic.Evidence
	}
	if ic.Actor != "" {
		row["actor"] = ic.Actor
	}
	if ic.ObservedAt != "" {
		row["observed_at"] = ic.ObservedAt
	}
	return row
}

func (c Client) PendingRechecks(t Task) []Object {
	var out []Object
	for _, ic := range t.InputChecks {
		if ic.IsLatest && (ic.Status == "pending" || ic.Status == "failed") {
			out = append(out, c.FormatInputCheck(ic))
		}
	}
	return out
}

func (c Client) InputCheckHistory(t Task) []Object {
	if len(t.InputChecks) == 0 {
		return nil
	}
	out := make([]Object, 0, len(t.InputChecks))
	for _, ic := range t.InputChecks {
		out = append(out, c.FormatInputCheck(ic))
	}
	return out
}

type CheckOptions struct {
	Rev     int64
	CheckID int64
	Pass    bool
	Fail    bool
	Body    string
	Digest  string
}

func (c Client) RunCheck(ctx context.Context, s State, t Task, opts CheckOptions, in io.Reader) (Object, error) {
	if opts.Rev <= 0 || opts.CheckID <= 0 || (opts.Pass == opts.Fail) {
		return nil, errors.New(UsageText)
	}
	if err := CheckTaskRev(s, t, opts.Rev); err != nil {
		return nil, err
	}
	text := opts.Body
	if text == "-" {
		data, err := io.ReadAll(io.LimitReader(in, 128<<10))
		if err != nil || len(data) >= 128<<10 {
			return nil, errors.New("проверьте размер и формат ввода")
		}
		text = string(data)
	}
	text = strings.TrimSpace(text)
	if opts.Fail && text == "" {
		return nil, errors.New("укажите причину непройденной проверки через -body")
	}
	if opts.Pass && text == "" {
		text = "Подтверждено"
	}

	idx := slices.IndexFunc(t.InputChecks, func(ic InputCheck) bool { return ic.ID == opts.CheckID })
	if idx < 0 {
		return nil, errors.New("проверка набора входов не найдена в задаче")
	}
	ic := t.InputChecks[idx]
	pinDigest := strings.TrimSpace(opts.Digest)
	if pinDigest == "" {
		pinDigest = ic.Digest
	} else if !digestPattern.MatchString(pinDigest) {
		return nil, errors.New("отпечаток -digest должен быть 64-символьным SHA-256")
	}

	msg := Object{
		"action": "record_input_check",
		"rev":    opts.Rev,
		"task":   t.ID,
		"id":     opts.CheckID,
		"passed": opts.Pass,
		"body":   text,
		"digest": pinDigest,
	}
	raw, err := json.Marshal(msg)
	if err != nil || len(raw) > 128<<10 {
		return nil, errors.New("команда превышает 128 КиБ")
	}
	var res struct {
		Rev   int64
		Check int64 `json:"check"`
	}
	if err := c.RequestForPart(ctx, "POST", "/api/action", raw, &res, "check"); err != nil {
		return nil, fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Check < 1 {
		return nil, errors.New("нет номера проверки в ответе, сверьте show")
	}
	inputs := make([]Object, 0, len(ic.Inputs))
	for _, inp := range ic.Inputs {
		inputs = append(inputs, c.FormatInputVersion(inp))
	}
	return Object{
		"action": "check",
		"rev":    CommittedRev(res.Rev, EffectiveWriteRev(s, opts.Rev)),
		"task":   t.Key(),
		"check":  res.Check,
		"part":   ic.Part,
		"passed": opts.Pass,
		"digest": pinDigest,
		"inputs": inputs,
	}, nil
}
