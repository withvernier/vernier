package integrations

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vernier/internal/desk/projection"
	"vernier/internal/openspec"
	"vernier/internal/rag"
	"vernier/internal/security"
)

type mcpGetContextPackInput struct {
	Query      string `json:"query,omitempty" jsonschema:"Опциональный поисковый запрос для фильтрации спецификаций и ADR"`
	Task       string `json:"task,omitempty" jsonschema:"Опциональный идентификатор задачи (например, VRN-101 или UUID)"`
	Capability string `json:"capability,omitempty" jsonschema:"Опциональный slug возможности OpenSpec"`
}

type MCPTaskSummary struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Number int64  `json:"number"`
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	State  string `json:"state"`

	actionability *projection.TaskActionability
}

type MCPSpecSummary struct {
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
	Branch        string                         `json:"branch"`
	SHA           string                         `json:"sha"`
	Architecture  *mcpArchSummary                `json:"architecture,omitempty"`
	Specs         []MCPSpecSummary               `json:"specs"`
	ADRs          []openspec.ADR                 `json:"adrs"`
	Tasks         []MCPTaskSummary               `json:"tasks"`
	Actionability []projection.TaskActionability `json:"actionability"`
	CatalogNote   string                         `json:"catalog_note,omitempty"`
}

type mcpSearchContextInput struct {
	Query string `json:"query" jsonschema:"Поисковый запрос"`
}

func (a MCP[SearchResult]) mcpGetContextPack(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetContextPackInput) (*mcp.CallToolResult, mcpGetContextPackOutput, error) {
	capability := strings.TrimSpace(in.Capability)
	if capability != "" && !mcpSlugPattern.MatchString(capability) {
		return mcpToolErrorResult("Некорректный slug capability", "invalid_argument"), mcpGetContextPackOutput{}, nil
	}
	query := strings.TrimSpace(in.Query)
	if query != "" {
		if err := rag.ValidateQuery(query); err != nil {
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

	specsOut := []MCPSpecSummary{}
	adrsOut := []openspec.ADR{}
	var archOut *mcpArchSummary
	if libErr == nil {
		specsOut, adrsOut, archOut = buildContextPackCatalog(lib, capability, query)
	}

	tasksOut := []MCPTaskSummary{}
	if a.ListTasks != nil && (query == "" || taskFilter != "") {
		tasks, err := a.ListTasks(ctx, taskFilter)
		if err != nil {
			return mcpToolErrorResult("Не удалось прочитать задачи Desk", "storage_error"), mcpGetContextPackOutput{}, nil
		}
		tasksOut = append(tasksOut, tasks...)
	}
	actionability := []projection.TaskActionability{}
	for _, task := range tasksOut {
		if task.actionability != nil {
			actionability = append(actionability, *task.actionability)
		}
	}

	pack := mcpGetContextPackOutput{
		Branch:        branch,
		SHA:           sha,
		Architecture:  archOut,
		Specs:         specsOut,
		ADRs:          adrsOut,
		Tasks:         tasksOut,
		Actionability: actionability,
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

	docs := make([]rag.Document, 0, len(lib.Specs)+len(lib.ADRs))
	for _, s := range lib.Specs {
		docs = append(docs, rag.Document{Path: s.Path, URI: s.Path, Title: s.Name, Body: s.Body})
	}
	for _, adr := range lib.ADRs {
		docs = append(docs, rag.Document{Path: adr.Path, URI: adr.Path, Title: adr.ID + " " + adr.Title, Body: adr.Body})
	}
	hits := rag.NewBM25Index(docs).Search(query, 8)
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

func buildContextPackCatalog(lib openspec.Library, capability, query string) ([]MCPSpecSummary, []openspec.ADR, *mcpArchSummary) {
	selectedSpecs, selectedADRs := filterContextPackLibrary(lib, capability, query)

	specsOut := make([]MCPSpecSummary, 0, len(selectedSpecs))
	for _, s := range selectedSpecs {
		reqNames := make([]string, 0, len(s.Requirements))
		for _, req := range s.Requirements {
			reqNames = append(reqNames, req.Name)
		}
		specsOut = append(specsOut, MCPSpecSummary{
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

func (a MCP[SearchResult]) mcpSearchContext(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchContextInput) (*mcp.CallToolResult, SearchResult, error) {
	var zero SearchResult
	if err := rag.ValidateQuery(in.Query); err != nil {
		return mcpToolErrorResult("Укажите непустой параметр query до 1000 байт", "invalid_argument"), zero, nil
	}
	if hasSecret, findings, err := security.HasSecrets(ctx, in.Query); err != nil {
		return mcpToolErrorResult("Не удалось проверить поисковый запрос на наличие секретов; запрос отклонён", "secret_detected"), zero, nil
	} else if hasSecret {
		return mcpToolErrorResult(fmt.Sprintf("Поисковый запрос содержит возможный секрет (%s) и отклонён", security.FormatRuleIDs(findings)), "secret_detected"), zero, nil
	}
	return nil, a.Search(ctx, in.Query), nil
}
