package deskcmd

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/security"
)

type MetricsCmd struct {
	Window string `default:"7d" help:"Окно статистики Desk (например, 24h, 7d, 30d или all)."`
}

// Only decode the fields used for aggregation. In particular, do not forward
// letter text, reasons, evidence, friction targets or command lines.
type metricsSnapshot struct {
	Project string
	Data    struct {
		Rev   int64
		Tasks []struct {
			ID, Repo string
			History  []struct {
				ID, Plan                int64
				Key, At, Decision, When string
			}
		}
		Letters []struct {
			Task       string
			Private    bool
			AnsweredAt string `json:"answered_at"`
			AnsweredBy string `json:"answered_by"`
		}
	}
}

type MetricsPhase struct {
	Samples int64 `json:"samples"`
	Avg     int64 `json:"avg_ms"`
	P50     int64 `json:"p50_ms"`
	P95     int64 `json:"p95_ms"`
}

type MetricsProfile struct {
	Profile    string   `json:"runner_profile"`
	Runs       int64    `json:"runs"`
	Completed  int64    `json:"completed"`
	Failed     int64    `json:"failed"`
	In         *int64   `json:"tokens_in"`
	Out        *int64   `json:"tokens_out"`
	Cached     *int64   `json:"cached_tokens"`
	Cost       *float64 `json:"cost_usd"`
	CostStatus string   `json:"cost_status"`
}

type optimizationSummary struct {
	Window               string    `json:"window"`
	From                 time.Time `json:"from"`
	To                   time.Time `json:"to"`
	TelemetryCoverage    string    `json:"telemetry_coverage"`
	TelemetryCoveragePct float64   `json:"telemetry_coverage_pct"`
	FirstPass            *struct {
		Decided  int64   `json:"total_parts_decided"`
		Approved int64   `json:"first_pass_approved"`
		Returned int64   `json:"returned_first_pass"`
		Yield    float64 `json:"first_pass_yield_pct"`
	} `json:"first_pass_yield"`
	Cycle struct {
		Queue, Agent, Eval, Human *MetricsPhase
	} `json:"cycle_time"`
	Profiles []MetricsProfile `json:"runner_economics"`
}

var MetricsProfileName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func (c *MetricsCmd) Run(r *Context) error {
	window := strings.ToLower(strings.TrimSpace(c.Window))
	if window != "all" {
		if len(window) < 2 || len(window) > 5 {
			return errors.New("укажите окно в часах, днях или all")
		}
		n, err := strconv.Atoi(window[:len(window)-1])
		limit := map[byte]int{'h': 8760, 'd': 365}[window[len(window)-1]]
		if err != nil || n < 1 || n > limit || strconv.Itoa(n) != window[:len(window)-1] {
			return errors.New("недопустимое окно статистики Desk")
		}
	}
	var opt optimizationSummary
	if err := r.Client.Request(r.Ctx, http.MethodGet, "/api/metrics/optimization?window="+window, nil, &opt); err != nil {
		return err
	}
	if opt.Window != window || opt.From.IsZero() || !opt.To.After(opt.From) {
		return errors.New("Desk не подтвердил границы окна статистики")
	}
	var snap metricsSnapshot
	if err := r.Client.Request(r.Ctx, http.MethodGet, deskclient.SummaryStateOptions(-1, false).QueryPath(), nil, &snap); err != nil {
		return err
	}
	if snap.Data.Rev < 1 || snap.Project == "" || snap.Data.Tasks == nil {
		return errors.New("нет проекта или версии снимка Vernier")
	}
	for i, p := range opt.Profiles {
		// Desk also emits zero for dispatch-only profiles with no telemetry.
		switch {
		case p.Cost == nil:
			opt.Profiles[i].CostStatus = "unknown"
		case *p.Cost == 0:
			opt.Profiles[i].CostStatus = "zero_or_unreported"
		default:
			opt.Profiles[i].CostStatus = "reported"
		}
		if !MetricsProfileName.MatchString(p.Profile) {
			opt.Profiles[i].Profile = "[redacted]"
			continue
		}
		if found, _, err := security.HasSecrets(r.Ctx, p.Profile); err != nil || found {
			opt.Profiles[i].Profile = "[redacted]"
		}
	}
	return r.WriteJSON(opt.summary(snap), nil)
}

func (opt optimizationSummary) summary(snap metricsSnapshot) object {
	history, answers := opt.countHistory(snap)
	coverage := strings.ToLower(strings.TrimSpace(opt.TelemetryCoverage))
	switch coverage {
	case "complete", "partial", "none", "no_runs":
	default:
		coverage = "unknown"
	}
	// Desk's "human" phase is elapsed request-to-decision time, including
	// automation. Its SQL query does not identify who made the decision.
	return object{
		"window": opt.Window, "from": opt.From, "to": opt.To,
		"units":               object{"duration": "ms", "cost": "USD", "tokens": "tokens", "yield": "percent"},
		"project_history":     history,
		"human_interventions": answers,
		"optimization": object{
			"scope": "desk", "first_pass_yield": opt.FirstPass,
			"cycle_time":             object{"queue": opt.Cycle.Queue, "agent": opt.Cycle.Agent, "eval": opt.Cycle.Eval, "review_wait": opt.Cycle.Human},
			"runner_economics":       opt.Profiles,
			"cost_scope":             "reported_by_profile_only",
			"telemetry_coverage":     coverage,
			"telemetry_coverage_pct": opt.TelemetryCoveragePct,
			"task_cost_usd":          nil,
		},
	}
}

// First requests can precede the selected window. Desk returns newest first
// and request IDs establish order independently of decision timestamps.
func (opt optimizationSummary) countHistory(snap metricsSnapshot) (object, object) {
	type partID struct {
		plan int64
		key  string
	}
	tasks := make(map[string]bool)
	var submissions, repeats, approvals, returns, unknownSubmissions, unknownDecisions int
	var approvedParts, submittedParts int
	for _, task := range snap.Data.Tasks {
		if task.Repo != snap.Project || task.ID == "" {
			continue
		}
		tasks[task.ID] = true
		first := make(map[partID]int64)
		approved := make(map[partID]bool)
		submitted := make(map[partID]bool)
		for _, h := range task.History {
			id := partID{h.Plan, h.Key}
			if prev, ok := first[id]; !ok || h.ID < prev {
				first[id] = h.ID
			}
		}
		for _, h := range task.History {
			if h.Key == "" { // plan review
				continue
			}
			id := partID{h.Plan, h.Key}
			if in, known := opt.inWindow(h.At); !known {
				unknownSubmissions++
			} else if in {
				submissions++
				submitted[id] = true
				if h.ID != first[id] {
					repeats++
				}
			}
			if h.Decision != "approve" && h.Decision != "return" {
				continue
			}
			if in, known := opt.inWindow(h.When); !known {
				unknownDecisions++
			} else if in && h.Decision == "approve" {
				approved[id] = true
				approvals++
			} else if in {
				returns++
			}
		}
		approvedParts += len(approved)
		submittedParts += len(submitted)
	}
	history := object{
		"scope": "visible_project_tasks", "rev": snap.Data.Rev, "tasks_scanned": len(tasks),
		"resubmission_key": "task/plan/part", "submissions": submissions, "resubmissions": repeats,
		"approvals": approvals, "returns": returns,
		"distinct_approved_parts": approvedParts, "distinct_submitted_parts": submittedParts,
		"undated_submissions_excluded": unknownSubmissions, "undated_decisions_excluded": unknownDecisions,
	}
	return history, opt.questionAnswers(snap, tasks)
}

func (opt optimizationSummary) questionAnswers(snap metricsSnapshot, tasks map[string]bool) object {
	var operator, automatic, unknown, undated int
	for _, l := range snap.Data.Letters {
		if l.Private || !tasks[l.Task] || (l.AnsweredAt == "" && l.AnsweredBy == "") {
			continue
		}
		if in, known := opt.inWindow(l.AnsweredAt); !known {
			undated++
		} else if in {
			switch l.AnsweredBy {
			case "operator":
				operator++
			case "coordinator:chief":
				automatic++
			default:
				unknown++
			}
		}
	}
	return object{
		"scope": "visible_project_question_answers", "confirmed_operator_answers": operator,
		"coordinator_answers": automatic, "unattributed_answers": unknown, "undated_answers_excluded": undated,
		"review_attribution": "unavailable", "human_review_decisions": nil, "total": nil,
	}
}

func (opt optimizationSummary) inWindow(timestamp string) (in, known bool) {
	t, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return false, false
	}
	return !t.Before(opt.From) && !t.After(opt.To), true
}
