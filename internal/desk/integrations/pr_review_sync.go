package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

const (
	prSyncMaxCommentBodyRunes = 8192
	prSyncNeutralizedTag      = "[NEUTRALIZED:prompt-injection]"
)

var (
	prSyncHTMLCommentRe = regexp.MustCompile(`<!--[\s\S]*?-->`)
	prSyncBearerRe      = regexp.MustCompile(`(?i)\b(Bearer\s+)([A-Za-z0-9._~+/=-]{8,})`)
	prSyncHeaderTokRe   = regexp.MustCompile(`(?im)^(\s*(?:authorization|private-token|x-api-key|x-auth-token)\s*:\s*)([^\r\n]+)$`)
	prSyncKnownTokRe    = regexp.MustCompile(`\b(?:glpat-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|sk-[A-Za-z0-9_-]{20,})\b`)
)

// PullRequests authorizes and validates requests before resolving credentials
// for the host project's remote. A nil client without an error means that the
// remote was resolved but no operator token is configured.
type PullRequests struct {
	Connect func(context.Context, string, string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error)
}

// Keep the Pr prefix on DTOs to preserve the published Huma schema names.
type PrRemoteStatusInput struct {
	PRNumber  string `query:"pr_number" required:"false" doc:"Pull request number"`
	Number    string `query:"number" required:"false" doc:"Alias for pr_number"`
	RemoteURL string `query:"remote_url" required:"false" doc:"Git remote URL"`
	Provider  string `query:"provider" required:"false" doc:"PR provider (gitlab, bitbucket, github)"`
}

type PrRemoteCreateRequest struct {
	ConfirmL4    bool     `json:"confirm_l4"`
	RemoteURL    string   `json:"remote_url,omitempty"`
	Provider     string   `json:"provider,omitempty"`
	SourceBranch string   `json:"source_branch"`
	TargetBranch string   `json:"target_branch"`
	Title        string   `json:"title"`
	Description  string   `json:"description,omitempty"`
	Draft        bool     `json:"draft,omitempty"`
	Reviewers    []string `json:"reviewers,omitempty" nullable:"false"`
}

type PrRemoteStatusResponse struct {
	Provider        string `json:"provider"`
	Number          int    `json:"number"`
	State           string `json:"state"`
	Approvals       int    `json:"approvals"`
	CIStatus        string `json:"ci_status"`
	WebURL          string `json:"web_url"`
	Title           string `json:"title,omitempty"`
	TokenConfigured bool   `json:"token_configured"`
}

type PrRemoteImportCommentsRequest struct {
	RemoteURL string `json:"remote_url,omitempty"`
	Provider  string `json:"provider,omitempty"`
	PRNumber  int    `json:"pr_number"`
	Number    int    `json:"number,omitempty"`
	TaskKey   string `json:"task_key,omitempty"`
	PartKey   string `json:"part_key,omitempty"`
}

type PrCommentAuditFinding struct {
	RuleID      string `json:"rule_id"`
	Severity    string `json:"severity"`
	Line        int    `json:"line,omitempty"`
	Description string `json:"description"`
}

type SanitizedPRComment struct {
	CommentID     string                  `json:"comment_id"`
	Author        string                  `json:"author"`
	FilePath      string                  `json:"file_path,omitempty"`
	Line          int                     `json:"line,omitempty"`
	Body          string                  `json:"body"`
	CreatedAt     string                  `json:"created_at,omitempty"`
	Tainted       bool                    `json:"tainted"`
	Redacted      bool                    `json:"redacted"`
	AuditFindings []PrCommentAuditFinding `json:"audit_findings" nullable:"false"`
	ReturnRemark  string                  `json:"return_remark"`
}

type PrRemoteImportCommentsResponse struct {
	Provider     string               `json:"provider"`
	PRNumber     int                  `json:"pr_number"`
	Total        int                  `json:"total"`
	TaintedCount int                  `json:"tainted_count"`
	Comments     []SanitizedPRComment `json:"comments" nullable:"false"`
}

func (p PullRequests) Create(ctx context.Context, rawBody []byte) (gitcheck.PRInfo, error) {
	if !deskkit.PrincipalFromContext(ctx).IsOperator() {
		return gitcheck.PRInfo{}, huma.Error403Forbidden("Only operator may create remote pull requests.")
	}
	var req PrRemoteCreateRequest
	if err := decodeStrictJSONBody(bytes.NewReader(rawBody), &req); err != nil {
		return gitcheck.PRInfo{}, huma.Error400BadRequest("Invalid JSON request body.")
	}
	if !req.ConfirmL4 {
		return gitcheck.PRInfo{}, huma.Error400BadRequest("Explicit A4 confirmation (confirm_l4: true) is required.")
	}
	client, _, err := p.Connect(ctx, req.RemoteURL, req.Provider)
	if err != nil {
		return gitcheck.PRInfo{}, err
	}
	if client == nil {
		return gitcheck.PRInfo{}, huma.Error412PreconditionFailed("Operator PR token is not configured.")
	}
	info, err := client.CreatePR(ctx, gitcheck.CreatePRRequest{
		SourceBranch: req.SourceBranch,
		TargetBranch: req.TargetBranch,
		Title:        req.Title,
		Description:  req.Description,
		Draft:        req.Draft,
		Reviewers:    req.Reviewers,
	})
	if err != nil {
		return gitcheck.PRInfo{}, huma.Error502BadGateway(err.Error())
	}
	return info, nil
}

func (p PullRequests) Status(ctx context.Context, in *PrRemoteStatusInput) (PrRemoteStatusResponse, error) {
	if !deskkit.PrincipalFromContext(ctx).IsOperator() {
		return PrRemoteStatusResponse{}, huma.Error403Forbidden("Only operator may inspect remote pull request status.")
	}
	prNum, err := parsePRNumberQuery(in.PRNumber, in.Number)
	if err != nil {
		return PrRemoteStatusResponse{}, huma.Error400BadRequest(err.Error())
	}
	client, remote, err := p.Connect(ctx, in.RemoteURL, in.Provider)
	if err != nil {
		return PrRemoteStatusResponse{}, err
	}
	if client == nil {
		return PrRemoteStatusResponse{
			Provider:        string(remote.Provider),
			Number:          prNum,
			State:           "unknown",
			CIStatus:        "unknown",
			TokenConfigured: false,
		}, nil
	}
	if prNum <= 0 {
		return PrRemoteStatusResponse{}, huma.Error400BadRequest("Query parameter pr_number must be a positive integer.")
	}
	prStatus, err := client.GetPRStatus(ctx, gitcheck.PRRef{Number: prNum})
	if err != nil {
		return PrRemoteStatusResponse{}, huma.Error502BadGateway(err.Error())
	}
	return PrRemoteStatusResponse{
		Provider:        prStatus.Provider,
		Number:          prStatus.Number,
		State:           prStatus.State,
		Approvals:       prStatus.Approvals,
		CIStatus:        prStatus.CIStatus,
		WebURL:          prStatus.WebURL,
		Title:           prStatus.Title,
		TokenConfigured: true,
	}, nil
}

func (p PullRequests) ImportComments(ctx context.Context, rawBody []byte) (PrRemoteImportCommentsResponse, error) {
	if !deskkit.PrincipalFromContext(ctx).IsOperator() {
		return PrRemoteImportCommentsResponse{}, huma.Error403Forbidden("Only operator may import remote pull request comments.")
	}
	var req PrRemoteImportCommentsRequest
	if err := decodeStrictJSONBody(bytes.NewReader(rawBody), &req); err != nil {
		return PrRemoteImportCommentsResponse{}, huma.Error400BadRequest("Invalid JSON request body.")
	}
	prNum := req.PRNumber
	if prNum == 0 {
		prNum = req.Number
	}
	if prNum <= 0 {
		return PrRemoteImportCommentsResponse{}, huma.Error400BadRequest("Field pr_number must be a positive integer.")
	}
	client, remote, err := p.Connect(ctx, req.RemoteURL, req.Provider)
	if err != nil {
		return PrRemoteImportCommentsResponse{}, err
	}
	if client == nil {
		return PrRemoteImportCommentsResponse{}, huma.Error412PreconditionFailed("Operator PR token is not configured.")
	}
	rawComments, err := client.ListPRComments(ctx, gitcheck.PRRef{Number: prNum})
	if err != nil {
		return PrRemoteImportCommentsResponse{}, huma.Error502BadGateway(err.Error())
	}

	sanitized := make([]SanitizedPRComment, 0, len(rawComments))
	taintedCount := 0
	for _, comment := range rawComments {
		item, err := sanitizePRReviewComment(ctx, string(remote.Provider), prNum, comment)
		if err != nil {
			return PrRemoteImportCommentsResponse{}, huma.Error500InternalServerError("Failed to audit imported PR comments.")
		}
		if item.Tainted {
			taintedCount++
		}
		sanitized = append(sanitized, item)
	}
	return PrRemoteImportCommentsResponse{
		Provider:     string(remote.Provider),
		PRNumber:     prNum,
		Total:        len(sanitized),
		TaintedCount: taintedCount,
		Comments:     sanitized,
	}, nil
}

func sanitizePRReviewComment(ctx context.Context, provider string, prNum int, c gitcheck.PRReviewComment) (SanitizedPRComment, error) {
	auditLabel := fmt.Sprintf("pr-comment:%s:%d:%s", provider, prNum, c.CommentID)
	rawBody := c.Body
	if len(rawBody) > prSyncMaxCommentBodyRunes*4 {
		rawBody = truncateRunes(rawBody, prSyncMaxCommentBodyRunes)
	}

	report, err := security.AuditText(ctx, auditLabel, rawBody)
	if err != nil {
		return SanitizedPRComment{}, err
	}

	findings := make([]PrCommentAuditFinding, 0, len(report.Findings))
	injectionLines := make(map[int]bool)
	hasPromptInjection := false
	for _, f := range report.Findings {
		findings = append(findings, PrCommentAuditFinding{
			RuleID:      f.RuleID,
			Severity:    f.Severity,
			Line:        f.Line,
			Description: f.Description,
		})
		if f.RuleID == security.RulePromptInjection {
			hasPromptInjection = true
			if f.Line > 0 {
				injectionLines[f.Line] = true
			}
		}
	}

	cleanBody, _ := security.StripIngressUnicode(rawBody)
	if hasPromptInjection {
		cleanBody = neutralizeInjectionBody(ctx, auditLabel, cleanBody, injectionLines)
	}

	redactedBody, secretFindings, err := security.Redact(ctx, cleanBody)
	if err != nil {
		return SanitizedPRComment{}, err
	}
	scrubbedBody, extraRedacted := scrubPRCommentSecrets(redactedBody)
	redacted := len(secretFindings) > 0 || extraRedacted
	tainted := len(findings) > 0

	author := sanitizePRMetaField(c.Author)
	if author == "" {
		author = "reviewer"
	}
	filePath := sanitizePRMetaField(c.FilePath)
	createdAt := sanitizePRMetaField(c.CreatedAt)

	return SanitizedPRComment{
		CommentID:     sanitizePRMetaField(c.CommentID),
		Author:        author,
		FilePath:      filePath,
		Line:          c.Line,
		Body:          scrubbedBody,
		CreatedAt:     createdAt,
		Tainted:       tainted,
		Redacted:      redacted,
		AuditFindings: findings,
		ReturnRemark:  formatPRReturnRemark(prNum, author, filePath, c.Line, scrubbedBody, tainted),
	}, nil
}

func neutralizeInjectionBody(ctx context.Context, label, body string, flaggedLines map[int]bool) string {
	out := prSyncHTMLCommentRe.ReplaceAllString(body, "[NEUTRALIZED:html-comment]")
	lines := strings.Split(out, "\n")
	for i := range lines {
		if flaggedLines[i+1] {
			lines[i] = prSyncNeutralizedTag
		}
	}
	candidate := strings.Join(lines, "\n")
	if checkRep, err := security.AuditText(ctx, label, candidate); err == nil {
		for _, f := range checkRep.Findings {
			if f.RuleID == security.RulePromptInjection {
				return "[NEUTRALIZED:prompt-injection-quarantined]"
			}
		}
	}
	return candidate
}

func scrubPRCommentSecrets(text string) (string, bool) {
	before := text
	out := prSyncHeaderTokRe.ReplaceAllStringFunc(text, func(match string) string {
		parts := prSyncHeaderTokRe.FindStringSubmatch(match)
		if len(parts) != 3 || strings.HasPrefix(strings.TrimSpace(parts[2]), "[REDACTED:") {
			return match
		}
		return parts[1] + "[REDACTED:header]"
	})
	out = prSyncBearerRe.ReplaceAllString(out, "${1}[REDACTED:bearer]")
	out = prSyncKnownTokRe.ReplaceAllString(out, "[REDACTED:token]")
	return out, out != before
}

func sanitizePRMetaField(raw string) string {
	clean, _ := security.StripIngressUnicode(raw)
	clean = strings.NewReplacer("\r", " ", "\n", " ", "\x00", "").Replace(clean)
	return strings.TrimSpace(clean)
}

func formatPRReturnRemark(prNum int, author, filePath string, line int, body string, tainted bool) string {
	loc := "general"
	if filePath != "" && line > 0 {
		loc = fmt.Sprintf("%s:%d", filePath, line)
	} else if filePath != "" {
		loc = filePath
	}
	prefix := fmt.Sprintf("[PR #%d @%s %s]", prNum, author, loc)
	if tainted {
		prefix = fmt.Sprintf("[IFC-QUARANTINED PR #%d @%s %s]", prNum, author, loc)
	}
	return prefix + " " + strings.TrimSpace(body)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx]
		}
		count++
	}
	return s
}

func decodeStrictJSONBody(body io.Reader, dst any) error {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func parsePRNumberQuery(primary, fallback string) (int, error) {
	raw := strings.TrimSpace(primary)
	if raw == "" {
		raw = strings.TrimSpace(fallback)
	}
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, errors.New("Query parameter pr_number must be a positive integer.")
	}
	return n, nil
}
