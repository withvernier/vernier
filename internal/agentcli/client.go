package agentcli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

type client struct {
	origin   string
	actor    string
	bearer   string
	autoPort bool
	http     *http.Client
	stream   *http.Client
}

func local(port int) client {
	return localWithActor(port, "agent")
}

func localWithActor(port int, actor string) client {
	resolvedPort, pinned := lookupLivePortFn.ResolveLocalClientPort(port)
	return newLocalClient(resolvedPort, actor, pinned)
}

func newLocalClient(resolvedPort int, actor string, pinned bool) client {
	bearer := ""
	if actor == "operator" {
		bearer = loadOperatorBearerToken()
	}
	origin := fmt.Sprintf("http://127.0.0.1:%d", resolvedPort)
	httpClient, streamClient := deskclient.BuildDeskHTTPClients(origin)
	return client{
		origin:   origin,
		actor:    actor,
		bearer:   bearer,
		autoPort: !pinned,
		http:     httpClient,
		stream:   streamClient,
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

var errTemporary = deskclient.ErrTemporary
var stale = deskclient.ErrStale

func refusalReason(res *http.Response) string { return deskclient.RefusalReason(res) }

func (c *client) requestForPart(ctx context.Context, method, path string, data []byte, result any, part string) error {
	return deskclient.Request(c.doDesk).RequestForPart(ctx, method, path, data, result, part)
}

func (c *client) requestSearch(ctx context.Context, payload []byte) (searchResponse, error) {
	return deskclient.Request(c.doDesk).RequestSearch(ctx, payload)
}

func (c *client) requestWithProblem(ctx context.Context, method, path string, data []byte, out any) error {
	return deskclient.Request(c.doDesk).RequestWithProblem(ctx, method, path, data, out)
}

func (c *client) exchange(ctx context.Context, data []byte, result any) error {
	method, path := "GET", "/api/state"
	if data != nil {
		method, path = "POST", "/api/action"
	}
	return c.request(ctx, method, path, data, result)
}

func (c *client) request(ctx context.Context, method, path string, data []byte, result any) error {
	return c.requestForPart(ctx, method, path, data, result, "")
}

func (c *client) read(ctx context.Context) (state, error) {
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
			levels["critical"] = "A3"
		}
	}
	if levels != nil {
		if len(pending) > 0 {
			levels["review"] = "A2"
		}
		if t.State == "merge_due" {
			levels["merge"] = "A4"
			if project != "" {
				levels["verify_git"] = "A0"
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
			levels["critical"] = "A3"
		case len(l.Options) > 0 && l.Answer == "":
			levels["clarify"] = "A1"
		case l.Status == "pending":
			levels["proposal"] = "A1"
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
