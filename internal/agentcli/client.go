package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type client struct {
	origin string
	actor  string
	bearer string
	http   *http.Client
	stream *http.Client
}

func local(port int) client {
	return localWithActor(port, "agent")
}

func localWithActor(port int, actor string) client {
	port = resolveLocalClientPort(port)
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	bearer := ""
	if actor == "operator" {
		bearer = loadOperatorBearerToken()
	}
	origin := fmt.Sprintf("http://127.0.0.1:%d", port)
	return client{
		origin: origin,
		actor:  actor,
		bearer: bearer,
		http: &http.Client{
			Timeout:       15 * time.Second,
			Transport:     newRepoGuardTransport(origin, &http.Transport{Proxy: nil}),
			CheckRedirect: noRedirect,
		},
		stream: &http.Client{
			Timeout:       0,
			Transport:     newRepoGuardTransport(origin, &http.Transport{Proxy: nil}),
			CheckRedirect: noRedirect,
		},
	}
}

func (c client) applyHeaders(req *http.Request) {
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", c.origin)
	if c.actor != "" {
		req.Header.Set("X-VRN-Actor", c.actor)
	}
	if c.bearer != "" && req.Header.Get("Authorization") == "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
}

var errTemporary = errors.New("временная ошибка Vernier")

var stale = errors.New("снимок устарел, заново прочитайте brief или show и сверьте изменения")

func (c client) exchange(ctx context.Context, data []byte, result any) error {
	method, path := "GET", "/api/state"
	if data != nil {
		method, path = "POST", "/api/action"
	}
	return c.request(ctx, method, path, data, result)
}

func (c client) request(ctx context.Context, method, path string, data []byte, result any) error {
	return c.requestForPart(ctx, method, path, data, result, "")
}

func (c client) requestForPart(ctx context.Context, method, path string, data []byte, result any, part string) error {
	res, err := c.doDesk(ctx, method, path, data, "")
	if err != nil {
		return unwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if part != "" && (res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusConflict || res.StatusCode == http.StatusUnprocessableEntity) {
		if reason := refusalReason(res); reason != "" {
			if !strings.HasPrefix(reason, part+":") && !strings.HasPrefix(reason, "Проверка "+part+" ") {
				reason = part + ": " + reason
			}
			if !strings.HasSuffix(reason, ".") {
				reason += ". Проверьте next"
			}
			return errors.New(reason)
		}
	}
	if res.StatusCode == 409 {
		return stale
	}
	if res.StatusCode >= 500 {
		return fmt.Errorf("%w: HTTP %d", errTemporary, res.StatusCode)
	}
	if res.StatusCode != 200 {
		return fmt.Errorf("%s %s: HTTP %d", method, path, res.StatusCode)
	}
	const limit = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return fmt.Errorf("%w: %w", errTemporary, err)
	}
	if len(raw) > limit || json.Unmarshal(raw, result) != nil {
		return errors.New("не удалось прочитать ответ Vernier")
	}
	return nil
}

func refusalReason(res *http.Response) string {
	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	media = strings.ToLower(strings.TrimSpace(media))
	switch media {
	case "application/problem+json":
		const limit = 4096
		raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || len(raw) > limit {
			return ""
		}
		var problem struct {
			Detail string `json:"detail"`
			Title  string `json:"title"`
		}
		if json.Unmarshal(raw, &problem) != nil {
			return ""
		}
		if text := sanitizeReasonText(problem.Detail); text != "" {
			return text
		}
		return sanitizeReasonText(problem.Title)
	case "text/plain":
		const limit = 1024
		raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || len(raw) > limit {
			return ""
		}
		return sanitizeReasonText(string(raw))
	default:
		return ""
	}
}

func sanitizeReasonText(raw string) string {
	text := strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, raw)
	return strings.Join(strings.Fields(text), " ")
}

func (c client) requestSearch(ctx context.Context, payload []byte) (searchResponse, error) {
	res, err := c.doDesk(ctx, http.MethodPost, "/api/search", payload, "")
	if err != nil {
		return searchResponse{}, unwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return c.requestLegacyFind(ctx, payload)
	}
	const limit = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return searchResponse{}, fmt.Errorf("%w: %w", errTemporary, err)
	}
	if len(raw) > limit {
		return searchResponse{}, errors.New("не удалось прочитать ответ Vernier")
	}
	switch res.StatusCode {
	case http.StatusForbidden:
		var reason struct{ Status string }
		if json.Unmarshal(raw, &reason) == nil && reason.Status == "access_denied" {
			return searchResponse{Status: "access_denied", Reason: "Нет доступа к источнику.", Hits: []object{}}, nil
		}
		return fallbackSearchStatus(http.StatusForbidden), nil
	case http.StatusOK, http.StatusBadRequest, http.StatusNotImplemented, http.StatusServiceUnavailable:
		var out searchResponse
		if json.Unmarshal(raw, &out) == nil && out.Status != "" {
			if out.Hits == nil {
				out.Hits = []object{}
			}
			return out, nil
		}
		return fallbackSearchStatus(res.StatusCode), nil
	default:
		if res.StatusCode >= 500 {
			return searchResponse{}, fmt.Errorf("%w: HTTP %d", errTemporary, res.StatusCode)
		}
		return searchResponse{}, fmt.Errorf("POST /api/search: HTTP %d", res.StatusCode)
	}
}

func (c client) requestLegacyFind(ctx context.Context, payload []byte) (searchResponse, error) {
	res, err := c.doDesk(ctx, http.MethodPost, "/api/find", payload, "")
	if err != nil {
		return searchResponse{}, unwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusNotImplemented || res.StatusCode == http.StatusServiceUnavailable {
			return fallbackSearchStatus(res.StatusCode), nil
		}
		if res.StatusCode >= 500 {
			return searchResponse{}, fmt.Errorf("%w: HTTP %d", errTemporary, res.StatusCode)
		}
		return searchResponse{}, fmt.Errorf("POST /api/find: HTTP %d", res.StatusCode)
	}
	const limit = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return searchResponse{}, fmt.Errorf("%w: %w", errTemporary, err)
	}
	var hits []object
	if len(raw) > limit || json.Unmarshal(raw, &hits) != nil {
		return searchResponse{}, errors.New("не удалось прочитать ответ Vernier")
	}
	if hits == nil {
		hits = []object{}
	}
	status := "ok"
	reason := "Найдены совпадения через устаревший эндпоинт /api/find."
	if len(hits) == 0 {
		status = "no_matches"
		reason = "Совпадений не найдено."
	}
	return searchResponse{
		Available:  true,
		Status:     status,
		Mode:       "undisclosed",
		Reason:     reason,
		Limitation: "Сервер Desk не поддерживает диагностику /api/search; способ поиска не раскрыт.",
		Hits:       hits,
	}, nil
}

func fallbackSearchStatus(code int) searchResponse {
	switch code {
	case http.StatusForbidden:
		return searchResponse{Status: "access_unknown", Reason: "Доступ к источнику не подтверждён.", Hits: []object{}}
	case http.StatusBadRequest:
		return searchResponse{
			Available: false,
			Status:    "bad_query",
			Reason:    "Некорректный запрос поиска.",
			Hits:      []object{},
		}
	case http.StatusNotImplemented:
		return searchResponse{
			Available:  false,
			Status:     "unconfigured",
			Reason:     "Поиск не настроен: не подключён локальный репозиторий проекта.",
			Limitation: "Откройте локальный Git-репозиторий проекта в vrn-desk, чтобы искать по материалам.",
			Hits:       []object{},
		}
	default:
		return searchResponse{
			Available: false,
			Status:    "index_unavailable",
			Reason:    "Индекс поиска недоступен.",
			Hits:      []object{},
		}
	}
}

func (c client) read(ctx context.Context) (state, error) {
	var s state
	if e := c.exchange(ctx, nil, &s); e != nil {
		return state{}, e
	}
	if s.Data.Rev < 1 {
		return state{}, errors.New("нет версии снимка Vernier")
	}
	s.filterCriticalLinks()
	return s, nil
}

func (c client) link(kind string, id int64) string {
	return fmt.Sprintf("%s/#%s-%d", c.origin, kind, id)
}

func (c client) letterCriterionView(l letter) object {
	if l.Criterion == nil {
		if l.Task == "" {
			return nil
		}
		return object{"status": "unknown"}
	}
	out := object{
		"part":            l.Criterion.Part,
		"plan":            l.Criterion.Plan,
		"version":         l.Criterion.Version,
		"current_version": l.Criterion.CurrentVersion,
		"status":          l.Criterion.Status,
	}
	if l.Criterion.CurrentPlan > 0 {
		out["current_plan"] = l.Criterion.CurrentPlan
	}
	if l.Criterion.PlanRequest > 0 {
		out["plan_url"] = c.link("review", l.Criterion.PlanRequest)
	}
	return out
}

func (c client) describe(t task, levels participation, project string) object {
	row := object{"task": t.key(), "title": t.Title, "state": t.State, "kind": t.Kind, "plan": t.Plan, "verdict": t.Verdict, "request": t.Request}
	if t.UpdatedRev > 0 {
		row["updated_rev"] = t.UpdatedRev
	}
	pending := []string{}
	for _, r := range t.History {
		if r.Decision == "" && t.current(r) {
			pending = append(pending, c.link("review", r.ID))
		}
	}
	if t.State == "merge_due" {
		row["merge_url"] = c.link("git", t.Number)
	}
	row["pending"] = pending
	if blocks := c.criticalBlocks(t); len(blocks) > 0 {
		row["critical"] = blocks
		if levels != nil {
			levels["critical"] = "L3"
		}
	}
	if levels != nil {
		if len(pending) > 0 {
			levels["review"] = "L2"
		}
		if t.State == "merge_due" {
			levels["merge"] = "L4"
			if project != "" {
				levels["verify_git"] = "L0"
			}
		}
	}
	if len(t.Runs) > 0 {
		row["runs"] = t.Runs
	}
	if len(t.Handoffs) > 0 {
		row["handoffs"] = t.Handoffs
	}
	if rechecks := c.pendingRechecks(t); len(rechecks) > 0 {
		row["rechecks"] = rechecks
	}
	if t.ClosedStatus != "" {
		row["closed_status"] = t.ClosedStatus
	}
	if t.ClosedReason != "" {
		row["closed_reason"] = t.ClosedReason
	}
	if t.SupersededBy != "" {
		row["superseded_by"] = t.SupersededBy
	}
	if t.ClosedAt != "" {
		row["closed_at"] = t.ClosedAt
	}
	return row
}

func (c client) brief(s state) object {
	return c.briefFor(s, "")
}

func (c client) briefFor(s state, holder string) object {
	levels := participation{}
	tasks := []object{}
	type merge struct {
		Repo   string   `json:"repo"`
		Target string   `json:"target"`
		SHA    string   `json:"sha"`
		URL    string   `json:"url"`
		Tasks  []string `json:"tasks"`
	}
	merges := []*merge{}
	groups := map[[3]string]*merge{}
	for _, t := range s.Data.Tasks {
		if t.Kind == "group" || t.State == "evidence_complete" || t.closed() {
			continue
		}
		row := c.describe(t, levels, s.Project)
		if t.State == "merge_due" {
			delete(row, "merge_url")
		}
		// Demo and older servers only supply per-part SHAs.
		if s.Merges == nil && t.State == "merge_due" {
			for _, p := range t.Parts {
				sha := p.Commits[t.Repo]
				if sha == "" || p.State != "accepted" || !slices.Contains(p.Due, t.Repo) {
					continue
				}
				key := [3]string{t.Repo, t.Branch, sha}
				g := groups[key]
				if g == nil {
					g = &merge{Repo: t.Repo, Target: t.Branch, SHA: sha, URL: c.origin + "/#git-" + sha}
					groups[key] = g
					merges = append(merges, g)
				}
				if !slices.Contains(g.Tasks, t.key()) {
					g.Tasks = append(g.Tasks, t.key())
				}
			}
		}
		tasks = append(tasks, row)
	}
	mail := []string{}
	for _, l := range s.Data.Letters {
		if l.Private == nil || *l.Private || l.Obsolete {
			continue
		}
		switch {
		case l.Critical != nil:
			if l.Critical.Verdict != "" || !l.Critical.Allowed {
				continue
			}
			levels["critical"] = "L3"
		case len(l.Options) > 0 && l.Answer == "":
			levels["clarify"] = "L1"
		case l.Status == "pending":
			levels["proposal"] = "L2"
		default:
			continue
		}
		mail = append(mail, c.link("msg", l.ID))
	}
	result := object{"rev": s.Data.Rev, "project": s.Project, "tasks": tasks, "mail": mail, "decisions": c.briefDecisions(s), "merges": merges, "participation": levels, "schedule": buildSchedule(s, holder)}
	if s.Merges != nil {
		links := make([]object, 0, len(s.Merges))
		for _, plan := range s.Merges {
			g := maps.Clone(plan)
			g["url"] = c.origin + "/#git-" + fmt.Sprint(g["sha"])
			links = append(links, g)
		}
		result["merges"] = links
	}
	attachBranchContext(result, s)
	if warnings := collectBriefDoctorWarnings(); len(warnings) > 0 {
		result["doctor_warnings"] = warnings
	}
	return result
}

func (c client) show(s state, t task) object {
	out := c.describe(t, nil, s.Project)
	out["rev"], out["project"], out["parts"], out["history"] = s.Data.Rev, s.Project, t.Parts, t.History
	if checks := c.inputCheckHistory(t); len(checks) > 0 {
		out["input_checks"] = checks
	}
	if t.Repo != "" {
		out["repo"], out["branch"], out["path"] = t.Repo, t.Branch, s.Repos[t.Repo].Path
	}
	children := []string{}
	for _, other := range s.Data.Tasks {
		if other.Parent == t.ID {
			children = append(children, other.key())
		}
		if t.Parent == other.ID {
			out["parent"] = other.key()
		}
	}
	out["children"] = children
	materials := []source{}
	for _, d := range s.Data.Sources {
		for _, p := range t.Parts {
			if d.ID == p.Source {
				materials = append(materials, d)
				break
			}
		}
	}
	out["sources"] = materials
	mail := []object{}
	visible := s.visibleLetters()
	for _, l := range s.Data.Letters {
		if l.Private != nil && !*l.Private && l.Task == t.ID {
			row := object{"id": l.ID, "thread": l.Thread, "url": c.link("msg", l.ID), "status": letterStatus(l)}
			if visible[l.Parent] {
				row["parent"] = l.Parent
			}
			if crit := c.letterCriterionView(l); crit != nil {
				row["criterion"] = crit
			}
			if l.Critical != nil {
				row["critical"], row["obsolete"], row["body"] = l.Critical, l.Obsolete, l.Body
			}
			mail = append(mail, row)
		}
	}
	out["mail"] = mail
	attachBranchContext(out, s)
	return out
}

type journalQueryParams struct {
	Pinned bool
	Kind   string
	Query  string
	Date   string
	From   string
	To     string
	Limit  int
}

func (c client) fetchJournal(ctx context.Context, basePath string, p journalQueryParams, out any) error {
	q := url.Values{}
	if p.Pinned {
		q.Set("pinned", "true")
	}
	if s := strings.TrimSpace(p.Kind); s != "" {
		q.Set("kind", s)
	}
	if s := strings.TrimSpace(p.Query); s != "" {
		q.Set("q", s)
	}
	if s := strings.TrimSpace(p.Date); s != "" {
		q.Set("date", s)
	}
	if s := strings.TrimSpace(p.From); s != "" {
		q.Set("from", s)
	}
	if s := strings.TrimSpace(p.To); s != "" {
		q.Set("to", s)
	}
	if p.Limit > 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	path := basePath
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	return c.request(ctx, http.MethodGet, path, nil, out)
}

func (c client) requestWithProblem(ctx context.Context, method, path string, data []byte, out any) error {
	res, err := c.doDesk(ctx, method, path, data, "")
	if err != nil {
		return unwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusConflict || res.StatusCode == http.StatusUnprocessableEntity || res.StatusCode == http.StatusBadGateway {
		if reason := refusalReason(res); reason != "" {
			return errors.New(reason)
		}
		return fmt.Errorf("%s %s: HTTP %d", method, path, res.StatusCode)
	}
	if res.StatusCode >= 500 {
		return fmt.Errorf("%w: HTTP %d", errTemporary, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return fmt.Errorf("%s %s: HTTP %d", method, path, res.StatusCode)
	}
	const limit = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return fmt.Errorf("%w: %w", errTemporary, err)
	}
	if len(raw) > limit || json.Unmarshal(raw, out) != nil {
		return errors.New("не удалось прочитать ответ Vernier")
	}
	return nil
}
