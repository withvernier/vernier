package agentcli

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

type inputRef struct {
	Task string `json:"task"`
	Part string `json:"part"`
}

type inputVersion struct {
	TaskID       string `json:"task_id"`
	Task         string `json:"task"`
	Title        string `json:"title"`
	Part         string `json:"part"`
	RequestID    int64  `json:"request_id,omitempty"`
	Version      int    `json:"version,omitempty"`
	CriterionRev int    `json:"criterion_rev,omitempty"`
	ArtifactRef  string `json:"artifact_ref,omitempty"`
}

type inputCheck struct {
	ID         int64          `json:"id"`
	Plan       int64          `json:"plan"`
	Part       string         `json:"part"`
	Digest     string         `json:"digest"`
	Status     string         `json:"status"`
	IsLatest   bool           `json:"is_latest"`
	OpenedAt   string         `json:"opened_at,omitempty"`
	Passed     *bool          `json:"passed,omitempty"`
	Evidence   string         `json:"evidence,omitempty"`
	Actor      string         `json:"actor,omitempty"`
	ObservedAt string         `json:"observed_at,omitempty"`
	Inputs     []inputVersion `json:"inputs,omitempty"`
}

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func parseInputRef(s state, raw string) (inputRef, error) {
	raw = strings.TrimSpace(raw)
	taskPart, partStr, ok := strings.Cut(raw, ":")
	if !ok || !taskKey.MatchString(taskPart) || !partKey.MatchString(partStr) {
		return inputRef{}, errors.New("укажите входную зависимость в виде VRN-N:R1")
	}
	target, err := s.lookup(taskPart)
	if err != nil {
		return inputRef{}, fmt.Errorf("входная задача %s не найдена", taskPart)
	}
	if target.Kind == "group" {
		return inputRef{}, fmt.Errorf("входная зависимость %s не может указывать на группу", taskPart)
	}
	return inputRef{Task: target.ID, Part: partStr}, nil
}

func formatInputPair(inputs []inputVersion) string {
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

func (c client) formatInputVersion(in inputVersion) object {
	row := object{
		"task": in.Task,
		"part": in.Part,
	}
	if in.Title != "" {
		row["title"] = in.Title
	}
	if in.Task != "" {
		row["task_url"] = c.origin + "/#" + in.Task
	}
	if in.RequestID > 0 {
		row["request_id"] = in.RequestID
		row["url"] = c.link("review", in.RequestID)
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

func (c client) formatInputCheck(ic inputCheck) object {
	inputs := make([]object, 0, len(ic.Inputs))
	for _, in := range ic.Inputs {
		inputs = append(inputs, c.formatInputVersion(in))
	}
	row := object{
		"id":        ic.ID,
		"plan":      ic.Plan,
		"part":      ic.Part,
		"status":    ic.Status,
		"is_latest": ic.IsLatest,
		"digest":    ic.Digest,
		"summary":   formatInputPair(ic.Inputs),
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

func (c client) pendingRechecks(t task) []object {
	var out []object
	for _, ic := range t.InputChecks {
		if ic.IsLatest && (ic.Status == "pending" || ic.Status == "failed") {
			out = append(out, c.formatInputCheck(ic))
		}
	}
	return out
}

func (c client) inputCheckHistory(t task) []object {
	if len(t.InputChecks) == 0 {
		return nil
	}
	out := make([]object, 0, len(t.InputChecks))
	for _, ic := range t.InputChecks {
		out = append(out, c.formatInputCheck(ic))
	}
	return out
}

func (c client) checkCmd(ctx context.Context, s state, t task, args []string, in io.Reader) (object, error) {
	f := flags("check")
	rev := f.Int64("rev", 0, "")
	checkID := f.Int64("check", 0, "")
	pass := f.Bool("pass", false, "")
	fail := f.Bool("fail", false, "")
	body := f.String("body", "", "")
	digest := f.String("digest", "", "")
	if f.Parse(args) != nil || f.NArg() != 0 || *rev <= 0 || *checkID <= 0 || (*pass == *fail) {
		return nil, errors.New(usage)
	}
	if err := checkTaskRev(s, t, *rev); err != nil {
		return nil, err
	}
	text := *body
	if text == "-" {
		data, err := io.ReadAll(io.LimitReader(in, 128<<10))
		if err != nil || len(data) >= 128<<10 {
			return nil, errors.New("проверьте размер и формат ввода")
		}
		text = string(data)
	}
	text = strings.TrimSpace(text)
	if *fail && text == "" {
		return nil, errors.New("укажите причину непройденной проверки через -body")
	}
	if *pass && text == "" {
		text = "Подтверждено"
	}

	idx := slices.IndexFunc(t.InputChecks, func(ic inputCheck) bool { return ic.ID == *checkID })
	if idx < 0 {
		return nil, errors.New("проверка набора входов не найдена в задаче")
	}
	ic := t.InputChecks[idx]
	pinDigest := strings.TrimSpace(*digest)
	if pinDigest == "" {
		pinDigest = ic.Digest
	} else if !digestPattern.MatchString(pinDigest) {
		return nil, errors.New("отпечаток -digest должен быть 64-символьным SHA-256")
	}

	msg := object{
		"action": "record_input_check",
		"rev":    *rev,
		"task":   t.ID,
		"id":     *checkID,
		"passed": *pass,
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
	if err := c.requestForPart(ctx, "POST", "/api/action", raw, &res, "check"); err != nil {
		return nil, fmt.Errorf("%w. Перед повтором сверьте снимок и историю", err)
	}
	if res.Check < 1 {
		return nil, errors.New("нет номера проверки в ответе, сверьте show")
	}
	inputs := make([]object, 0, len(ic.Inputs))
	for _, inp := range ic.Inputs {
		inputs = append(inputs, c.formatInputVersion(inp))
	}
	return object{
		"action": "check",
		"rev":    committedRev(res.Rev, effectiveWriteRev(s, *rev)),
		"task":   t.key(),
		"check":  res.Check,
		"part":   ic.Part,
		"passed": *pass,
		"digest": pinDigest,
		"inputs": inputs,
	}, nil
}
