package deskcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"vernier/internal/agentcli/deskclient"
)

type DiscoveryCmd struct {
	Action string `arg:"" enum:"draft,check,promote" help:"draft выводит JSON, check проверяет файл, promote отправляет выбранную находку."`
	File   string `arg:"" optional:"" help:"JSON-черновик для check или promote."`
	ID     string `help:"Идентификатор одной находки для публикации."`
	Rev    int64  `help:"Текущая ревизия Desk из brief, только для promote."`
}

type DiscoveryDraft struct {
	Version  int                `json:"version"`
	Head     string             `json:"head"`
	Findings []DiscoveryFinding `json:"findings"`
}
type DiscoveryFinding struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Evidence string `json:"evidence"`
}

func (c *DiscoveryCmd) Run(r *Context) error {
	head, err := deskclient.RunLocalGit(r.Ctx, ".", "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	if c.Action != "promote" && (c.ID != "" || c.Rev != 0) {
		return errors.New("--id и --rev применимы только к promote")
	}
	if c.Action == "draft" {
		if c.File != "" {
			return errors.New("сохраните вывод draft в файл через перенаправление")
		}
		return deskclient.EncodeJSON(r.Out, DiscoveryDraft{1, head, []DiscoveryFinding{}}, true)
	}
	if c.File == "" {
		return errors.New("укажите файл черновика")
	}
	file, err := os.Open(c.File)
	if err != nil {
		return err
	}
	defer file.Close()
	var d DiscoveryDraft
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF || d.Version != 1 || d.Findings == nil {
		return errors.New("ожидается один черновик версии 1 с массивом findings")
	}
	if d.Head != head {
		return errors.New("HEAD изменился, перепроверьте находки на текущем коммите")
	}
	byID := map[string]DiscoveryFinding{}
	for i, f := range d.Findings {
		if f.ID == "" || f.ID != strings.TrimSpace(f.ID) || byID[f.ID].ID != "" ||
			strings.TrimSpace(f.Title) == "" || strings.TrimSpace(f.Evidence) == "" || strings.ContainsAny(f.ID+f.Title, "\r\n") {
			return fmt.Errorf("findings[%d] требует уникальный id, title и evidence", i)
		}
		switch f.Status {
		case "confirmed", "refuted", "inconclusive":
		default:
			return fmt.Errorf("findings[%d] требует статус confirmed, refuted или inconclusive", i)
		}
		byID[f.ID] = f
	}
	if c.Action == "check" {
		return r.WriteJSON(object{"head": head, "count": len(d.Findings), "valid": true}, nil)
	}
	f, ok := byID[c.ID]
	if !ok || c.Rev <= 0 {
		return errors.New("для promote укажите --id находки и --rev из brief")
	}
	body := fmt.Sprintf("Аудит %s (%s)\nКоммит %s\n\n%s", f.ID, f.Status, head, f.Evidence)
	if strings.Contains(body, "```vrn-plan") {
		return errors.New("находка не должна содержать план выполнения")
	}
	return (&ProposalCmd{Args: []string{"-rev", strconv.FormatInt(c.Rev, 10), "-title", f.Title, "-body", body}}).Run(r)
}
