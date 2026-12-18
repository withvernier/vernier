package desk

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/security"
	"vernier/internal/viking"
)

type mcpGetContextPackInput struct {
	Query      string `json:"query,omitempty" jsonschema:"Опциональный поисковый запрос для фильтрации спецификаций и ADR"`
	Task       string `json:"task,omitempty" jsonschema:"Опциональный идентификатор задачи (например, VRN-101 или UUID)"`
	Capability string `json:"capability,omitempty" jsonschema:"Опциональный slug возможности OpenSpec"`
}

type mcpTaskSummary struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Number int64  `json:"number"`
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	State  string `json:"state"`
}

type mcpSpecSummary struct {
	Name         string   `json:"name"`
	Path         string   `json:"path"`
	Requirements []string `json:"requirements"`
}

type mcpArchSummary struct {
	System     openspec.Entity      `json:"system"`
	Containers []openspec.Entity    `json:"containers"`
	Components []openspec.Component `json:"components"`
	Relations  []openspec.Relation  `json:"relations"`
}

type mcpGetContextPackOutput struct {
	Branch       string           `json:"branch"`
	SHA          string           `json:"sha"`
	Architecture *mcpArchSummary  `json:"architecture,omitempty"`
	Specs        []mcpSpecSummary `json:"specs"`
	ADRs         []openspec.ADR   `json:"adrs"`
	Tasks        []mcpTaskSummary `json:"tasks"`
	CatalogNote  string           `json:"catalog_note,omitempty"`
}

type mcpSearchContextInput struct {
	Query string `json:"query" jsonschema:"Поисковый запрос"`
}

func (a *App) mcpGetContextPack(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetContextPackInput) (*mcp.CallToolResult, mcpGetContextPackOutput, error) {
	capability := strings.TrimSpace(in.Capability)
	if capability != "" && !mcpSlugPattern.MatchString(capability) {
		return mcpToolErrorResult("Некорректный slug capability", "invalid_argument"), mcpGetContextPackOutput{}, nil
	}
	query := strings.TrimSpace(in.Query)
	if query != "" {
		if err := viking.ValidateQuery(query); err != nil {
			return mcpToolErrorResult("Некорректный параметр query", "invalid_argument"), mcpGetContextPackOutput{}, nil
		}
		if hasSecret, findings, err := security.HasSecrets(ctx, query); err != nil {
			return mcpToolErrorResult("Не удалось проверить параметр query на наличие секретов; запрос отклонён", "secret_detected"), mcpGetContextPackOutput{}, nil
		} else if hasSecret {
			return mcpToolErrorResult(fmt.Sprintf("Параметр query содержит возможный секрет (%s) и отклонён", security.FormatRuleIDs(findings)), "secret_detected"), mcpGetContextPackOutput{}, nil
		}
	}
	taskFilter := strings.TrimSpace(in.Task)

	lib, sha, branch, libErr := a.loadMCPLibrary(ctx)

	specsOut := []mcpSpecSummary{}
	adrsOut := []openspec.ADR{}
	var archOut *mcpArchSummary
	if libErr == nil {
		specsOut, adrsOut, archOut = buildContextPackCatalog(lib, capability, query)
	}

	tasksOut := []mcpTaskSummary{}
	if query == "" || taskFilter != "" {
		tasksOut, _ = a.mcpListTasks(ctx, taskFilter)
	}

	pack := mcpGetContextPackOutput{
		Branch:       branch,
		SHA:          sha,
		Architecture: archOut,
		Specs:        specsOut,
		ADRs:         adrsOut,
		Tasks:        tasksOut,
	}
	if libErr != nil {
		pack.CatalogNote = libErr.Error()
	}
	return nil, pack, nil
}

func filterContextPackLibrary(lib openspec.Library, capability, query string) ([]openspec.SpecDocument, []openspec.DecisionDocument) {
	if capability != "" {
		var selectedSpecs []openspec.SpecDocument
		for _, s := range lib.Specs {
			if s.Name == capability {
				selectedSpecs = append(selectedSpecs, s)
			}
		}
		var selectedADRs []openspec.DecisionDocument
		for _, adr := range lib.ADRs {
			if slices.Contains(adr.Capabilities, capability) {
				selectedADRs = append(selectedADRs, adr)
			}
		}
		lib.Specs, lib.ADRs = selectedSpecs, selectedADRs
	}
	if query == "" {
		return lib.Specs, lib.ADRs
	}

	docs := make([]viking.Document, 0, len(lib.Specs)+len(lib.ADRs))
	for _, s := range lib.Specs {
		docs = append(docs, viking.Document{Path: s.Path, URI: s.Path, Title: s.Name, Body: s.Body})
	}
	for _, adr := range lib.ADRs {
		docs = append(docs, viking.Document{Path: adr.Path, URI: adr.Path, Title: adr.ID + " " + adr.Title, Body: adr.Body})
	}
	hits := viking.NewBM25Index(docs).Search(query, 8)
	if len(hits) == 0 {
		return nil, nil
	}
	matched := map[string]bool{}
	for _, h := range hits {
		matched[h.URI] = true
	}
	var fSpecs []openspec.SpecDocument
	for _, s := range lib.Specs {
		if matched[s.Path] {
			fSpecs = append(fSpecs, s)
		}
	}
	var fADRs []openspec.DecisionDocument
	for _, adr := range lib.ADRs {
		if matched[adr.Path] {
			fADRs = append(fADRs, adr)
		}
	}
	return fSpecs, fADRs
}

func buildContextPackCatalog(lib openspec.Library, capability, query string) ([]mcpSpecSummary, []openspec.ADR, *mcpArchSummary) {
	selectedSpecs, selectedADRs := filterContextPackLibrary(lib, capability, query)

	specsOut := make([]mcpSpecSummary, 0, len(selectedSpecs))
	for _, s := range selectedSpecs {
		reqNames := make([]string, 0, len(s.Requirements))
		for _, req := range s.Requirements {
			reqNames = append(reqNames, req.Name)
		}
		specsOut = append(specsOut, mcpSpecSummary{
			Name:         s.Name,
			Path:         s.Path,
			Requirements: reqNames,
		})
	}
	adrsOut := make([]openspec.ADR, 0, len(selectedADRs))
	for _, adr := range selectedADRs {
		adrsOut = append(adrsOut, normalizeADR(adr.ADR))
	}

	if query != "" {
		return specsOut, adrsOut, nil
	}
	components := lib.Architecture.Components
	if capability != "" {
		var filtered []openspec.Component
		for _, c := range components {
			if slices.Contains(c.Capabilities, capability) {
				filtered = append(filtered, c)
			}
		}
		if len(filtered) > 0 {
			components = filtered
		}
	}
	containers := lib.Architecture.Containers
	if containers == nil {
		containers = []openspec.Entity{}
	}
	relations := lib.Architecture.Relations
	if relations == nil {
		relations = []openspec.Relation{}
	}
	archOut := &mcpArchSummary{
		System:     lib.Architecture.System,
		Containers: containers,
		Components: normalizeComponents(components),
		Relations:  relations,
	}
	return specsOut, adrsOut, archOut
}

func (a *App) mcpListTasks(ctx context.Context, filter string) ([]mcpTaskSummary, error) {
	out := []mcpTaskSummary{}
	if a.db == nil {
		return out, nil
	}
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := dbgen.New(a.db).MCPListTasks(qCtx)
	if err != nil {
		return out, err
	}
	upperFilter := strings.ToUpper(filter)
	for _, r := range rows {
		var num int64
		if r.Number != nil {
			num = int64(*r.Number)
		}
		item := mcpTaskSummary{
			ID:     r.ID,
			Key:    fmt.Sprintf("VRN-%d", num),
			Number: num,
			Title:  r.Title,
			Kind:   r.Kind,
			State:  r.State,
		}
		if filter != "" && strings.ToUpper(item.Key) != upperFilter && item.ID != filter {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func (a *App) mcpSearchContext(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchContextInput) (*mcp.CallToolResult, SearchResponse, error) {
	if err := viking.ValidateQuery(in.Query); err != nil {
		return mcpToolErrorResult("Укажите непустой параметр query до 1000 байт", "invalid_argument"), SearchResponse{}, nil
	}
	if hasSecret, findings, err := security.HasSecrets(ctx, in.Query); err != nil {
		return mcpToolErrorResult("Не удалось проверить поисковый запрос на наличие секретов; запрос отклонён", "secret_detected"), SearchResponse{}, nil
	} else if hasSecret {
		return mcpToolErrorResult(fmt.Sprintf("Поисковый запрос содержит возможный секрет (%s) и отклонён", security.FormatRuleIDs(findings)), "secret_detected"), SearchResponse{}, nil
	}
	resp, _ := a.searchContext(ctx, in.Query)
	if resp.Hits == nil {
		resp.Hits = []viking.Hit{}
	}
	if resp.GitRef != nil && resp.GitRef.Refs == nil {
		resp.GitRef.Refs = []gitcheck.ResolvedRef{}
	}
	return nil, resp, nil
}
