// Package integrations implements Desk's remote PR and MCP adapters.
// The host supplies project access and owns all application transactions.
package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/rag"
	"vernier/internal/security"
)

// MCP binds the SDK tools to a single project. SearchResult is the host's
// concrete output schema, so the SDK can validate it without a second DTO.
type MCP[SearchResult any] struct {
	Repo      deskkit.RepoProvider[gitcheck.Repository]
	ListTasks func(context.Context, string) ([]MCPTaskSummary, error)
	Search    func(context.Context, string) SearchResult
	// ExternalStore serves audience-scoped published results for external consumers.
	ExternalStore MCPExternalReader
	// OutboundActions enables approved publication through a trusted host adapter.
	OutboundActions *MCPOutboundActions
	// Propose queues an untrusted letter and returns its stored title.
	// A nil callback indicates unavailable storage.
	Propose func(context.Context, string, string, []security.AuditFinding) (id int64, title string, err error)
}

const (
	MCPProtocolVersion = "2025-03-26"
	MCPMaxBodyBytes    = 128 << 10
	mcpMaxNoteBytes    = 32 << 10
)

var (
	mcpSlugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	mcpADRPattern  = regexp.MustCompile(`^ADR-[0-9]{4}$`)
)

type mcpGetSpecInput struct {
	Name       string `json:"name,omitempty" jsonschema:"Slug спецификации OpenSpec (например, context-sources)"`
	Capability string `json:"capability,omitempty" jsonschema:"Slug возможности OpenSpec (алиас для name)"`
	Change     string `json:"change,omitempty" jsonschema:"Опциональный slug изменения OpenSpec в openspec/changes/<change>"`
}

type mcpGetSpecOutput struct {
	Name         string                 `json:"name"`
	Path         string                 `json:"path"`
	Branch       string                 `json:"branch"`
	SHA          string                 `json:"sha"`
	Requirements []openspec.Requirement `json:"requirements"`
	Body         string                 `json:"body"`
}

type mcpGetADRInput struct {
	ID string `json:"id" jsonschema:"Идентификатор ADR в формате ADR-NNNN (например, ADR-0004)"`
}

type mcpGetADROutput struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Path         string   `json:"path"`
	Status       string   `json:"status"`
	AffectsC4    []string `json:"affects_c4"`
	Capabilities []string `json:"capabilities"`
	Branch       string   `json:"branch"`
	SHA          string   `json:"sha"`
	Body         string   `json:"body"`
}

type mcpListADRsInput struct {
	Status string `json:"status,omitempty" jsonschema:"Опциональный фильтр статуса ADR (например, accepted, proposed, deprecated)"`
}

type mcpListADRsOutput struct {
	Branch string         `json:"branch"`
	SHA    string         `json:"sha"`
	ADRs   []openspec.ADR `json:"adrs"`
}

type mcpProposeNoteInput struct {
	Title      string `json:"title" jsonschema:"Заголовок предложения (до 160 символов)"`
	Body       string `json:"body" jsonschema:"Текст предлагаемой заметки"`
	Provenance string `json:"provenance,omitempty" jsonschema:"Уровень доверия источника данных: trusted_local, endorsed или untrusted_external"`
	Endorsed   bool   `json:"endorsed,omitempty" jsonschema:"Явное подтверждение человека для внешних данных"`
	Source     string `json:"source,omitempty" jsonschema:"Опциональный идентификатор источника заметки"`
}

type mcpProposeNoteOutput struct {
	LetterID     int64          `json:"letter_id"`
	Status       string         `json:"status"`
	Sender       string         `json:"sender"`
	Title        string         `json:"title"`
	Provenance   rag.TrustLevel `json:"provenance"`
	Endorsed     bool           `json:"endorsed"`
	AutoApproved bool           `json:"auto_approved"`
}

func mcpBoolPtr(v bool) *bool { return &v }

func mcpToolErrorResult(msg, code string) *mcp.CallToolResult {
	payload := map[string]any{
		"error": msg,
		"code":  code,
	}
	raw, _ := json.Marshal(payload)
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: string(raw)}},
		StructuredContent: payload,
		IsError:           true,
	}
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func normalizeADR(adr openspec.ADR) openspec.ADR {
	adr.Affects = nonNilStrings(adr.Affects)
	adr.Capabilities = nonNilStrings(adr.Capabilities)
	return adr
}

func normalizeRequirements(in []openspec.Requirement) []openspec.Requirement {
	out := make([]openspec.Requirement, 0, len(in))
	for _, r := range in {
		scenarios := make([]openspec.Scenario, 0, len(r.Scenarios))
		for _, sc := range r.Scenarios {
			scenarios = append(scenarios, openspec.Scenario{
				Name:  sc.Name,
				Tests: nonNilStrings(sc.Tests),
			})
		}
		out = append(out, openspec.Requirement{
			Name:      r.Name,
			Scenarios: scenarios,
		})
	}
	return out
}

func normalizeComponents(in []openspec.Component) []openspec.Component {
	out := make([]openspec.Component, 0, len(in))
	for _, c := range in {
		c.Code = nonNilStrings(c.Code)
		c.Capabilities = nonNilStrings(c.Capabilities)
		out = append(out, c)
	}
	return out
}

func (a MCP[SearchResult]) newMCPServer() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "vrn-desk",
		Version: "1.0.0",
	}, nil)

	readOnly := &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: mcpBoolPtr(false),
		IdempotentHint:  true,
		OpenWorldHint:   mcpBoolPtr(false),
	}
	proposeOnly := &mcp.ToolAnnotations{
		ReadOnlyHint:    false,
		DestructiveHint: mcpBoolPtr(false),
		IdempotentHint:  false,
		OpenWorldHint:   mcpBoolPtr(false),
	}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "sdd_get_spec",
		Description: "Читает действующую спецификацию openspec/specs/<capability>/spec.md (или delta в change) и SHA целевой ветки (read-only).",
		Annotations: readOnly,
	}, a.mcpGetSpec)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "sdd_get_adr",
		Description: "Читает документ архитектурного решения ADR-NNNN из каталога проекта (read-only).",
		Annotations: readOnly,
	}, a.mcpGetADR)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "sdd_list_adrs",
		Description: "Возвращает метаданные ADR проекта (ID, заголовок, статус, affects_c4, capabilities) в режиме read-only.",
		Annotations: readOnly,
	}, a.mcpListADRs)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "sdd_get_context_pack",
		Description: "Собирает компактный read-only срез контекста: карта C4, релевантные спецификации, связанные ADR и статусы активных задач.",
		Annotations: readOnly,
	}, a.mcpGetContextPack)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "sdd_search_context",
		Description: "Выполняет локальный гибридный поиск по контексту в PostgreSQL 17 (tsvector + pg_trgm + RRF) с резервным Okapi BM25 (read-only).",
		Annotations: readOnly,
	}, a.mcpSearchContext)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "sdd_propose_note",
		Description: "Предлагает заметку как входящее письмо со статусом pending для решения человека (least privilege: проверка provenance no-write-up, без автоодобрения, без Jira и без записи в Git).",
		Annotations: proposeOnly,
	}, a.mcpProposeNote)

	a.OutboundActions.register(srv)
	return srv
}

func (a MCP[SearchResult]) Handler() http.Handler {
	srv := a.newMCPServer()
	external := newMCPExternalServer(a.ExternalStore)
	sdkHandler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		if isMCPExternalConsumer(r.Context()) {
			return external
		}
		return srv
	}, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: MCPMaxBodyBytes,
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Allow", "POST, DELETE")
			http.Error(w, "Метод GET для /mcp не используется; отправляйте JSON-RPC 2.0 через POST /mcp.", http.StatusMethodNotAllowed)
			return
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		case http.MethodPost:
			req := normalizeMCPPostRequest(r)
			if isMCPExternalConsumer(req.Context()) && !authorizeMCPExternalPost(w, req) {
				return
			}
			sdkHandler.ServeHTTP(w, req)
			return
		default:
			sdkHandler.ServeHTTP(w, r)
		}
	})
}

func normalizeMCPPostRequest(r *http.Request) *http.Request {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	acceptValues := r.Header.Values("Accept")
	acceptRaw := strings.TrimSpace(strings.Join(acceptValues, ", "))
	acceptLower := strings.ToLower(acceptRaw)

	needsCT := ct == ""
	needsAccept := acceptRaw == "" ||
		acceptLower == "*/*" ||
		(strings.Contains(acceptLower, "application/json") && !strings.Contains(acceptLower, "text/event-stream"))

	if !needsCT && !needsAccept {
		return r
	}

	req := r.Clone(r.Context())
	req.Body = r.Body
	if needsCT {
		req.Header.Set("Content-Type", "application/json")
	}
	if needsAccept {
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	return req
}

func (a MCP[SearchResult]) loadMCPLibrary(ctx context.Context) (openspec.Library, string, string, error) {
	repo, ok := a.Repo()
	if !ok {
		return openspec.Library{}, "", "", errors.New("рабочий репозиторий проекта не подключён")
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return openspec.Library{}, "", repo.Branch, errors.New("целевая ветка Git недоступна")
	}
	files, err := repo.Documents(ctx, sha, openspec.IsDocument, "openspec/architecture.yaml", "openspec/specs", "docs/adr")
	if err != nil {
		return openspec.Library{}, sha, repo.Branch, errors.New("не удалось прочитать каталог OpenSpec/ADR из Git")
	}
	if len(files) == 0 {
		return openspec.Library{}, sha, repo.Branch, errors.New("в целевой ветке нет каталога OpenSpec/ADR")
	}
	lib, err := openspec.ReadLibrary(files)
	if err != nil {
		return openspec.Library{}, sha, repo.Branch, errors.New("каталог OpenSpec/ADR содержит ошибки структуры")
	}
	return lib, sha, repo.Branch, nil
}

func (a MCP[SearchResult]) mcpGetSpec(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetSpecInput) (*mcp.CallToolResult, mcpGetSpecOutput, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = strings.TrimSpace(in.Capability)
	}
	if !mcpSlugPattern.MatchString(name) {
		return mcpToolErrorResult("Укажите корректный slug спецификации в параметре name или capability", "invalid_argument"), mcpGetSpecOutput{}, nil
	}
	change := strings.TrimSpace(in.Change)
	if change != "" {
		if !mcpSlugPattern.MatchString(change) {
			return mcpToolErrorResult("Укажите корректный slug изменения в параметре change", "invalid_argument"), mcpGetSpecOutput{}, nil
		}
		repo, ok := a.Repo()
		if !ok {
			return mcpToolErrorResult("рабочий репозиторий проекта не подключён", "catalog_unavailable"), mcpGetSpecOutput{}, nil
		}
		sha, err := repo.Head(ctx, repo.Branch)
		if err != nil {
			return mcpToolErrorResult("целевая ветка Git недоступна", "catalog_unavailable"), mcpGetSpecOutput{}, nil
		}
		relPath := fmt.Sprintf("openspec/changes/%s/specs/%s/spec.md", change, name)
		files, err := repo.Documents(ctx, sha, openspec.IsDocument, relPath)
		if err != nil {
			return mcpToolErrorResult("не удалось прочитать изменение OpenSpec из Git", "catalog_unavailable"), mcpGetSpecOutput{}, nil
		}
		body, found := files[relPath]
		if !found {
			return mcpToolErrorResult(fmt.Sprintf("Спецификация %q в изменении %q не найдена", name, change), "not_found"), mcpGetSpecOutput{}, nil
		}
		return nil, mcpGetSpecOutput{
			Name:         name,
			Path:         relPath,
			Branch:       repo.Branch,
			SHA:          sha,
			Requirements: []openspec.Requirement{},
			Body:         body,
		}, nil
	}

	lib, sha, branch, err := a.loadMCPLibrary(ctx)
	if err != nil {
		return mcpToolErrorResult(err.Error(), "catalog_unavailable"), mcpGetSpecOutput{}, nil
	}
	for _, spec := range lib.Specs {
		if spec.Name == name {
			return nil, mcpGetSpecOutput{
				Name:         spec.Name,
				Path:         spec.Path,
				Branch:       branch,
				SHA:          sha,
				Requirements: normalizeRequirements(spec.Requirements),
				Body:         spec.Body,
			}, nil
		}
	}
	return mcpToolErrorResult(fmt.Sprintf("Спецификация %q не найдена", name), "not_found"), mcpGetSpecOutput{}, nil
}

func (a MCP[SearchResult]) mcpGetADR(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetADRInput) (*mcp.CallToolResult, mcpGetADROutput, error) {
	id := strings.ToUpper(strings.TrimSpace(in.ID))
	if !mcpADRPattern.MatchString(id) {
		return mcpToolErrorResult("Укажите идентификатор ADR в формате ADR-NNNN", "invalid_argument"), mcpGetADROutput{}, nil
	}
	lib, sha, branch, err := a.loadMCPLibrary(ctx)
	if err != nil {
		return mcpToolErrorResult(err.Error(), "catalog_unavailable"), mcpGetADROutput{}, nil
	}
	for _, adr := range lib.ADRs {
		if adr.ID == id {
			return nil, mcpGetADROutput{
				ID:           adr.ID,
				Title:        adr.Title,
				Path:         adr.Path,
				Status:       adr.Status,
				AffectsC4:    nonNilStrings(adr.Affects),
				Capabilities: nonNilStrings(adr.Capabilities),
				Branch:       branch,
				SHA:          sha,
				Body:         adr.Body,
			}, nil
		}
	}
	return mcpToolErrorResult(fmt.Sprintf("Решение %s не найдено", id), "not_found"), mcpGetADROutput{}, nil
}

func (a MCP[SearchResult]) mcpListADRs(ctx context.Context, _ *mcp.CallToolRequest, in mcpListADRsInput) (*mcp.CallToolResult, mcpListADRsOutput, error) {
	lib, sha, branch, err := a.loadMCPLibrary(ctx)
	if err != nil {
		return mcpToolErrorResult(err.Error(), "catalog_unavailable"), mcpListADRsOutput{}, nil
	}
	statusFilter := strings.TrimSpace(in.Status)
	items := make([]openspec.ADR, 0, len(lib.ADRs))
	for _, adr := range lib.ADRs {
		if statusFilter != "" && !strings.EqualFold(adr.Status, statusFilter) {
			continue
		}
		items = append(items, normalizeADR(adr.ADR))
	}
	return nil, mcpListADRsOutput{
		Branch: branch,
		SHA:    sha,
		ADRs:   items,
	}, nil
}

func (a MCP[SearchResult]) mcpProposeNote(ctx context.Context, _ *mcp.CallToolRequest, in mcpProposeNoteInput) (*mcp.CallToolResult, mcpProposeNoteOutput, error) {
	title := strings.TrimSpace(in.Title)
	body := strings.TrimSpace(in.Body)
	if title == "" || body == "" || len([]rune(title)) > 160 || len(body) > mcpMaxNoteBytes || strings.ContainsRune(title, 0) || strings.ContainsRune(body, 0) {
		return mcpToolErrorResult("Укажите корректные title (до 160 символов) и body (до 32 КиБ)", "invalid_argument"), mcpProposeNoteOutput{}, nil
	}

	// Server-side trust boundary: client-declared provenance / endorsed flags are IGNORED.
	// Every MCP proposal enters quarantine (channel=mcp, integrity=untrusted, status=pending).
	rep, err := security.AuditText(ctx, "mcp:sdd_propose_note", title+"\n"+body)
	if err != nil {
		return mcpToolErrorResult("Не удалось проверить текст предложения на безопасность; предложение отклонено", "audit_failed"), mcpProposeNoteOutput{}, nil
	}
	if hasSecret, findings, err := security.HasSecrets(ctx, title+"\n"+body); err != nil {
		return mcpToolErrorResult("Не удалось проверить текст предложения на наличие секретов; предложение отклонено", "secret_detected"), mcpProposeNoteOutput{}, nil
	} else if hasSecret {
		return mcpToolErrorResult(fmt.Sprintf("Текст предложения содержит возможный секрет (%s) и отклонён", security.FormatRuleIDs(findings)), "secret_detected"), mcpProposeNoteOutput{}, nil
	}

	title, _ = security.StripIngressUnicode(title)
	body, _ = security.StripIngressUnicode(body)
	body = strings.TrimSpace(body)
	if body == "" {
		return mcpToolErrorResult("Текст предложения пуст после очистки", "invalid_argument"), mcpProposeNoteOutput{}, nil
	}

	if a.Propose == nil {
		return mcpToolErrorResult("Хранилище Почты недоступно", "storage_unavailable"), mcpProposeNoteOutput{}, nil
	}

	letterID, title, err := a.Propose(ctx, title, body, rep.Findings)
	if err != nil {
		return mcpToolErrorResult("Не удалось сохранить предложение в Почте", "storage_error"), mcpProposeNoteOutput{}, nil
	}

	return nil, mcpProposeNoteOutput{
		LetterID:     letterID,
		Status:       "pending",
		Sender:       "MCP",
		Title:        title,
		Provenance:   rag.TrustUntrustedExternal,
		Endorsed:     false,
		AutoApproved: false,
	}, nil
}
