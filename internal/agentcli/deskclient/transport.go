package deskclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PortRetryBackoffsFunc returns the retry backoff durations used when auto-port rebinds.
var PortRetryBackoffsFunc = func() []time.Duration {
	return []time.Duration{
		150 * time.Millisecond,
		350 * time.Millisecond,
	}
}

// DefaultLookupPort resolves live Desk ports when a Client does not specify LookupPort.
var DefaultLookupPort PortLookup = LookupLiveRepoPort

// OperatorBearerTokenLoader loads the optional operator bearer token for actor=="operator".
var OperatorBearerTokenLoader func() string

// Client is the HTTP transport client for communicating with a local or remote vrn-desk server.
type Client struct {
	Origin     string
	BaseURL    string
	ProjectID  string
	Actor      string
	Bearer     string
	CACert     string
	Remote     bool
	AutoPort   bool
	ConfigErr  error
	HTTP       *http.Client
	Stream     *http.Client
	LookupPort PortLookup
	OnRebind   func(origin string, httpClient, streamClient *http.Client)
}

// ErrorClient returns a Client whose HTTP and SSE calls surface err instead of falling back to loopback.
func ErrorClient(err error, actor string) Client {
	return Client{
		Actor:     actor,
		Remote:    true,
		ConfigErr: err,
		HTTP:      &http.Client{},
		Stream:    &http.Client{},
	}
}

func Local(port int) Client {
	return LocalWithActor(port, "agent")
}

func LocalWithActor(port int, actor string) Client {
	if active, ok := currentActiveTarget(); ok {
		opts := TargetOptions{
			Server:         active.Server,
			ServerExplicit: active.ServerExplicit,
			Project:        active.Project,
			Token:          active.Token,
			CACert:         active.CACert,
			Profile:        active.Profile,
			Port:           port,
			PortExplicit:   active.PortExplicit,
			Actor:          actor,
		}
		c, err := ResolveClient(opts)
		if err != nil {
			return ErrorClient(err, actor)
		}
		if c.Remote {
			return c
		}
		if active.PortExplicit && (active.Port == 0 || active.Port == port) {
			return c
		}
	} else if (port == DefaultPort || IsEnvVRNPort(port)) && !hasExplicitPortFlag(os.Args[1:]) {
		c, err := ResolveClient(TargetOptions{Port: port, Actor: actor})
		if err != nil {
			return ErrorClient(err, actor)
		}
		if c.Remote {
			return c
		}
		if active.PortExplicit && (active.Port == 0 || active.Port == port) {
			return c
		}
	}
	lookup := DefaultLookupPort
	if lookup == nil {
		lookup = LookupLiveRepoPort
	}
	resolvedPort, pinned := lookup.ResolveLocalClientPort(port)
	return NewLocalClient(resolvedPort, actor, pinned)
}

func NewLocalClient(resolvedPort int, actor string, pinned bool) Client {
	bearer := ""
	if actor == "operator" && OperatorBearerTokenLoader != nil {
		bearer = OperatorBearerTokenLoader()
	}
	origin := LocalBaseURL(resolvedPort)
	httpClient, streamClient := BuildDeskHTTPClients(origin)
	return Client{
		Origin:     origin,
		BaseURL:    origin,
		Actor:      actor,
		Bearer:     bearer,
		Remote:     false,
		AutoPort:   !pinned,
		HTTP:       httpClient,
		Stream:     streamClient,
		LookupPort: DefaultLookupPort,
	}
}

// EffectiveBaseURL returns the base URL without trailing slash (including /p/<project> if set).
func (c Client) EffectiveBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	origin := strings.TrimRight(strings.TrimSpace(c.Origin), "/")
	if base != "" {
		if !c.Remote && origin != "" && OriginFromURL(base) != OriginFromURL(origin) {
			return origin
		}
		return base
	}
	return origin
}

// EffectiveOrigin returns the canonical scheme://host[:port] origin without path.
func (c Client) EffectiveOrigin() string {
	if trimmed := strings.TrimSpace(c.Origin); trimmed != "" {
		return OriginFromURL(trimmed)
	}
	return OriginFromURL(c.BaseURL)
}

func (c Client) lookupFn() PortLookup {
	if c.LookupPort != nil {
		return c.LookupPort
	}
	if DefaultLookupPort != nil {
		return DefaultLookupPort
	}
	return LookupLiveRepoPort
}

func (c Client) ApplyHeaders(req *http.Request) {
	req.Header.Set("X-VRN-Desk", "1")
	if origin := c.EffectiveOrigin(); origin != "" {
		req.Header.Set("Origin", origin)
	}
	if c.Actor != "" {
		req.Header.Set("X-VRN-Actor", c.Actor)
	}
	if c.Bearer != "" && req.Header.Get("Authorization") == "" {
		req.Header.Set("Authorization", "Bearer "+c.Bearer)
	}
}

// Close releases idle connections held by both HTTP and streaming transports.
func (c *Client) Close() {
	if c == nil {
		return
	}
	if c.HTTP != nil {
		c.HTTP.CloseIdleConnections()
	}
	if c.Stream != nil {
		c.Stream.CloseIdleConnections()
	}
}

func (c Client) buildEphemeralHTTPClient(timeout time.Duration) (*http.Client, error) {
	tr, err := BuildHTTPTransport(c.CACert)
	if err != nil {
		return nil, err
	}
	tr.DisableKeepAlives = true
	tr.ForceAttemptHTTP2 = false
	origin := c.EffectiveOrigin()
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &http.Client{
		Timeout:       timeout,
		Transport:     newRepoGuardTransportWithOptions(origin, c.IsRemote(), c.ProjectID, tr),
		CheckRedirect: noRedirect,
	}, nil
}

func (c *Client) RebindPort(port int) {
	if c == nil || c.IsRemote() || !ValidPort(port) {
		return
	}
	origin := LocalBaseURL(port)
	if c.Origin == origin && c.BaseURL == origin {
		return
	}
	c.Close()
	c.Origin = origin
	c.BaseURL = origin
	c.HTTP, c.Stream = BuildDeskHTTPClients(origin)
	if c.OnRebind != nil {
		c.OnRebind(c.Origin, c.HTTP, c.Stream)
	}
}

func (c *Client) TryReResolvePort() bool {
	if c == nil || c.IsRemote() || !c.AutoPort {
		return false
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	nextPort, ok := c.lookupFn().ReResolveLiveClientPort(cwd, c.Origin)
	if !ok {
		return false
	}
	c.RebindPort(nextPort)
	return true
}

func (c *Client) DoDesk(ctx context.Context, method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	if c.ConfigErr != nil {
		return nil, c.ConfigErr
	}
	if c.IsRemote() {
		return c.doDeskRemote(ctx, method, rawPath, data, bearer)
	}
	res, err := c.DoDeskOnce(ctx, method, rawPath, data, bearer)
	if err == nil || !c.AutoPort || !IsConnectionRefused(err) {
		return res, err
	}
	for _, backoff := range PortRetryBackoffsFunc() {
		if !c.TryReResolvePort() {
			if sleepErr := SleepWithContext(ctx, backoff); sleepErr != nil {
				return nil, sleepErr
			}
			c.TryReResolvePort()
		}
		res, err = c.DoDeskOnce(ctx, method, rawPath, data, bearer)
		if err == nil || !IsConnectionRefused(err) {
			return res, err
		}
	}
	return nil, err
}

func (c *Client) DoDeskOnce(ctx context.Context, method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	if c.ConfigErr != nil {
		return nil, c.ConfigErr
	}
	hc := c.HTTP
	if hc == nil {
		timeout := 15 * time.Second
		if c.IsRemote() {
			timeout = 30 * time.Second
		}
		var err error
		hc, err = c.buildEphemeralHTTPClient(timeout)
		if err != nil {
			return nil, err
		}
	}
	return Do(ctx, c.EffectiveBaseURL(), hc, c.ApplyHeaders, method, rawPath, data, bearer)
}

func (c *Client) RequestForPart(ctx context.Context, method, path string, data []byte, result any, part string) error {
	return Request(c.DoDesk).requestForPart(ctx, method, path, data, result, part, c.IsRemote())
}

func (c *Client) RequestSearch(ctx context.Context, payload []byte) (SearchResponse, error) {
	return Request(c.DoDesk).requestSearch(ctx, payload, c.IsRemote())
}

func (c *Client) RequestWithProblem(ctx context.Context, method, path string, data []byte, out any) error {
	return Request(c.DoDesk).requestWithProblem(ctx, method, path, data, out, c.IsRemote())
}

func (c *Client) Exchange(ctx context.Context, data []byte, result any) error {
	method, path := "GET", "/api/state"
	if data != nil {
		method, path = "POST", "/api/action"
	}
	return c.Request(ctx, method, path, data, result)
}

func (c *Client) Request(ctx context.Context, method, path string, data []byte, result any) error {
	return c.RequestForPart(ctx, method, path, data, result, "")
}

func (c *Client) Read(ctx context.Context) (State, error) {
	var s State
	if e := c.Exchange(ctx, nil, &s); e != nil {
		return State{}, e
	}
	if s.Data.Rev < 1 {
		return State{}, errors.New("нет версии снимка Vernier")
	}
	s.FilterCriticalLinks()
	return s, nil
}

func (c Client) Link(kind string, id int64) string {
	return fmt.Sprintf("%s/#%s-%d", c.EffectiveBaseURL(), kind, id)
}

func (c Client) LetterCriterionView(l Letter) Object {
	if l.Criterion == nil {
		if l.Task == "" {
			return nil
		}
		return Object{"status": "unknown"}
	}
	out := Object{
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
		out["plan_url"] = c.Link("review", l.Criterion.PlanRequest)
	}
	return out
}

func (c Client) CriticalBlocks(t Task) []Object {
	var blocks []Object
	for _, p := range t.Parts {
		step := p.CriticalStep()
		if step == "" {
			continue
		}
		block := Object{"part": p.Key, "status": p.Critical.Status, "next": step}
		if id := p.Critical.Letter; id > 0 {
			block["letter"], block["url"] = id, c.Link("msg", id)
		}
		blocks = append(blocks, block)
	}
	return blocks
}

func (c Client) FetchJournal(ctx context.Context, basePath string, p JournalQueryParams, out any) error {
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
	return c.Request(ctx, http.MethodGet, path, nil, out)
}

func (c Client) ReviewSummary(t Task, r Review) Object {
	status := r.Decision
	if !t.Current(r) {
		status = "obsolete"
	} else if status == "" {
		status = "pending"
	}
	out := Object{"kind": "review", "task": t.Key(), "request": r.ID, "plan": r.Plan, "status": status, "url": c.Link("review", r.ID)}
	if r.Key != "" {
		out["part"] = r.Key
	}
	if r.Decision != "" {
		out["decision"] = r.Decision
	}
	if r.Proof != "" {
		out["proof"] = r.Proof
	}
	return out
}

func (c Client) Review(s State, id int64) (Object, error) {
	for _, t := range s.Data.Tasks {
		for _, r := range t.History {
			if r.ID != id {
				continue
			}
			out := c.ReviewSummary(t, r)
			out["rev"], out["project"], out["current"] = s.Data.Rev, s.Project, t.Current(r)
			out["body"], out["reason"], out["ref"] = r.Body, r.Reason, r.Ref
			out["at"], out["when"], out["commits"], out["checkout"] = r.At, r.When, r.Commits, r.Checkout
			var planRows []Row
			for _, plan := range t.History {
				if plan.Key != "" || plan.Plan != r.Plan || r.Key == "" && plan.ID != id {
					continue
				}
				out["plan_request"], out["spec"], out["files"] = plan.ID, plan.Spec, plan.Files
				if plan.OpenSpec != nil {
					out["openspec"] = plan.OpenSpec
				}
				if json.Unmarshal([]byte(plan.Body), &planRows) == nil {
					out["criteria"] = planRows
				}
				break
			}
			AttachReviewEvidence(out, r, planRows)
			return out, nil
		}
	}
	return nil, errors.New("нет такого запроса решения")
}

func (c Client) Thread(s State, id int64) (Object, error) {
	var key string
	for _, l := range s.Data.Letters {
		if l.ID == id && l.Private != nil && !*l.Private {
			key = l.Thread
			break
		}
	}
	if key == "" {
		return nil, errors.New("письмо недоступно")
	}
	visible := map[int64]bool{}
	for _, l := range s.Data.Letters {
		if l.Thread == key && l.Private != nil && !*l.Private {
			visible[l.ID] = true
		}
	}
	list := []Object{}
	for _, l := range s.Data.Letters {
		if !visible[l.ID] {
			continue
		}
		row := Object{"id": l.ID, "status": LetterStatus(l), "title": l.Title, "body": l.Body, "sender": l.Sender, "url": c.Link("msg", l.ID)}
		if visible[l.Parent] {
			row["parent"] = l.Parent
		}
		if crit := c.LetterCriterionView(l); crit != nil {
			row["criterion"] = crit
		}
		if l.Critical != nil {
			row["critical"], row["obsolete"] = l.Critical, l.Obsolete
		}
		if len(l.Options) > 0 {
			row["options"], row["answer"], row["obsolete"] = l.Options, l.Answer, l.Obsolete
		}
		list = append(list, row)
	}
	sort.Slice(list, func(i, j int) bool { return list[i]["id"].(int64) < list[j]["id"].(int64) })
	return Object{"rev": s.Data.Rev, "project": s.Project, "messages": list}, nil
}

func (c Client) Search(ctx context.Context, query string) (Object, error) {
	resp, err := c.SearchDiagnostics(ctx, query)
	if err != nil {
		return nil, err
	}
	return FormatSearchObject(resp, len(resp.Hits), false), nil
}

func (c Client) SearchDiagnostics(ctx context.Context, query string) (SearchResponse, error) {
	if strings.TrimSpace(query) == "" || len(query) > 1000 || strings.ContainsRune(query, 0) {
		return SearchResponse{
			Available: false,
			Status:    "bad_query",
			Reason:    "Некорректный запрос поиска: нужна непустая фраза до 1000 байт.",
			Hits:      []Object{},
		}, nil
	}
	payload, _ := json.Marshal(Object{"query": strings.TrimSpace(query)})
	return c.RequestSearch(ctx, payload)
}

func FormatSearchObject(resp SearchResponse, maxHits int, includeOmitted bool) Object {
	out := Object{
		"available": resp.Available,
		"status":    resp.Status,
	}
	if resp.Scope != "" {
		out["scope"] = resp.Scope
	}
	if resp.RequestedScope != "" {
		out["requested_scope"] = resp.RequestedScope
	}
	if resp.Backend != "" {
		out["backend"] = resp.Backend
	}
	if resp.Mode != "" {
		out["mode"] = resp.Mode
	}
	if resp.Reason != "" {
		out["reason"] = resp.Reason
	}
	if resp.Limitation != "" {
		out["limitation"] = resp.Limitation
	}
	if resp.FilteredOut > 0 {
		out["filtered_out"] = resp.FilteredOut
	}
	if resp.Truncated > 0 {
		out["truncated"] = resp.Truncated
	}
	limit := min(len(resp.Hits), maxHits)
	rows := make([]Object, 0, limit)
	for _, h := range resp.Hits[:limit] {
		row := Object{}
		for _, k := range []string{"URI", "Title", "Abstract", "Version", "Score", "Digest", "Verification"} {
			if value, ok := h[k]; ok {
				if str, ok := value.(string); ok {
					value = Excerpt(str, 300)
				}
				row[k] = value
			}
		}
		rows = append(rows, row)
	}
	out["hits"] = rows
	if includeOmitted {
		out["omitted"] = len(resp.Hits) - len(rows)
	}
	if resp.GitRef != nil {
		gitRef := *resp.GitRef
		if len(gitRef.Refs) > limit && includeOmitted {
			gitRef.Refs = gitRef.Refs[:limit]
		}
		out["git_ref"] = gitRef
	}
	return out
}
