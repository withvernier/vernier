package deskclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"vernier/internal/openspec"
)

const defaultTaskPrefix = "VRN"

var taskPrefixPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)

func normalizeTaskPrefix(raw string) string {
	norm := strings.ToUpper(strings.TrimSpace(raw))
	if taskPrefixPattern.MatchString(norm) {
		return norm
	}
	return defaultTaskPrefix
}

type State struct {
	DetailSupported bool   `json:"-"`
	BaseBranch      string `json:"base_branch,omitempty"`
	ActiveBranch    string `json:"active_branch,omitempty"`
	CheckoutBranch  string `json:"checkout_branch,omitempty"`
	CheckoutDirty   bool   `json:"checkout_dirty,omitempty"`
	TaskPrefix      string `json:"task_prefix,omitempty"`
	Merges          []Object
	Unblocks        map[string]DecisionUnblocks
	Project         string
	Repos           map[string]struct{ Path, Branch string }
	Data            struct {
		Rev     int64
		Tasks   []Task
		Letters []Letter
		Sources []Source
	}
}

func (s *State) UnmarshalJSON(data []byte) error {
	type stateAlias State
	aux := stateAlias(*s)
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*s = State(aux)
	s.NormalizeTaskPrefixes()
	return nil
}

func (s *State) NormalizeTaskPrefixes() {
	if s == nil {
		return
	}
	s.TaskPrefix = normalizeTaskPrefix(s.TaskPrefix)
	for i := range s.Data.Tasks {
		if strings.TrimSpace(s.Data.Tasks[i].TaskPrefix) == "" {
			s.Data.Tasks[i].TaskPrefix = s.TaskPrefix
		} else {
			s.Data.Tasks[i].TaskPrefix = normalizeTaskPrefix(s.Data.Tasks[i].TaskPrefix)
		}
	}
}

type Source struct {
	ID        int64  `json:"id"`
	SourceID  string `json:"source_id,omitempty"`
	ObjectKey string `json:"object_key,omitempty"`
	Title     string `json:"title"`
	Revision  string `json:"revision"`
	Digest    string `json:"digest"`
	Body      string `json:"body"`
	Links     []struct {
		From     string `json:"from_node"`
		To       string `json:"to_node"`
		Relation string `json:"relation"`
		Locator  string `json:"locator"`
	} `json:"links,omitempty"`
}

type LetterCriterion struct {
	Part           string `json:"part"`
	Plan           int64  `json:"plan"`
	PlanRequest    int64  `json:"plan_request"`
	Version        int64  `json:"version"`
	CurrentVersion int64  `json:"current_version"`
	CurrentPlan    int64  `json:"current_plan"`
	Status         string `json:"status"`
}

type Letter struct {
	Critical                     *CriticalLetter
	Criterion                    *LetterCriterion
	Title, Body, Sender          string
	ID, Parent                   int64
	Private                      *bool
	Obsolete                     bool
	Task, Status, Thread, Answer string
	Options                      []string
	RecommendedOption            string           `json:"recommended_option,omitempty"`
	RecommendReason              string           `json:"recommend_reason,omitempty"`
	AnsweredBy                   string           `json:"answered_by,omitempty"`
	Impacts                      []QuestionImpact `json:"impacts,omitempty"`
}

type Binding struct {
	ID                    int64    `json:"id"`
	Plan                  int64    `json:"plan"`
	Part                  string   `json:"part"`
	Root                  string   `json:"root"`
	Branch                string   `json:"branch"`
	Base                  string   `json:"base"`
	Holder                string   `json:"holder,omitempty"`
	HoldActive            bool     `json:"hold_active,omitempty"`
	HoldActorID           string   `json:"hold_actor_id,omitempty"`
	HoldReason            string   `json:"hold_reason,omitempty"`
	HoldEnteredAt         string   `json:"hold_entered_at,omitempty"`
	HoldCheckpointTree    string   `json:"hold_checkpoint_tree_sha,omitempty"`
	HoldLastReleasedAt    string   `json:"hold_last_released_at,omitempty"`
	HoldLastReleasedBy    string   `json:"hold_last_released_by,omitempty"`
	HoldLastReleasedTree  string   `json:"hold_last_released_tree_sha,omitempty"`
	HoldLastChangedFiles  []string `json:"hold_last_changed_files,omitempty"`
	HoldLastOrigin        string   `json:"hold_last_origin,omitempty"`
	HoldLastActorKind     string   `json:"hold_last_actor_kind,omitempty"`
	HoldLastA0Invalidated bool     `json:"hold_last_a0_invalidated,omitempty"`
}

type Handoff struct {
	ID        int64  `json:"id"`
	Run       int64  `json:"run"`
	Part      string `json:"part"`
	Plan      int64  `json:"plan"`
	From      string `json:"from"`
	To        string `json:"to"`
	Status    string `json:"status"`
	Summary   Object `json:"summary,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

type Task struct {
	Priority                                              string                          `json:"priority,omitempty"`
	TaskPrefix                                            string                          `json:"task_prefix,omitempty"`
	MergeCheckWarnings                                    []openspec.PlanPreflightWarning `json:"merge_check_warnings,omitempty"`
	Runs                                                  []Binding
	Handoffs                                              []Handoff
	InputChecks                                           []InputCheck `json:"input_checks,omitempty"`
	ID, Title, Kind, Repo, Branch, Parent, State, Verdict string
	ClosedStatus                                          string `json:"closed_status,omitempty"`
	ClosedReason                                          string `json:"closed_reason,omitempty"`
	SupersededBy                                          string `json:"superseded_by,omitempty"`
	ClosedAt                                              string `json:"closed_at,omitempty"`
	Number, Plan, Request                                 int64
	UpdatedRev                                            int64 `json:"updated_rev"`
	Parts                                                 []Part
	History                                               []Review
}

type DiffComment struct {
	ID         int64  `json:"id"`
	FilePath   string `json:"file_path"`
	LineNumber int    `json:"line_number"`
	LineKey    string `json:"line_key,omitempty"`
	CommitSHA  string `json:"commit_sha,omitempty"`
	Body       string `json:"body"`
	Author     string `json:"author,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
}

type Part struct {
	Critical       *CriticalRef      `json:"critical,omitempty"`
	Key            string            `json:"key"`
	Paths          []string          `json:"paths,omitempty"`
	Depends        []string          `json:"depends,omitempty"`
	RequiredChecks []string          `json:"required_checks,omitempty"`
	Version        int64             `json:"version"`
	Text           string            `json:"text,omitempty"`
	Source         int64             `json:"source,omitempty"`
	State          string            `json:"state"`
	Request        int64             `json:"request,omitempty"`
	Body           string            `json:"body,omitempty"`
	Reason         string            `json:"reason,omitempty"`
	Commits        map[string]string `json:"commits,omitempty"`
	Due            []string          `json:"due,omitempty"`
	ChecksDue      []string          `json:"checks_due,omitempty"`
	Inputs         []InputVersion    `json:"inputs,omitempty"`
	InputCheck     *InputCheck       `json:"input_check,omitempty"`
	DiffComments   []DiffComment     `json:"diff_comments,omitempty"`
	FactSheet      json.RawMessage   `json:"fact_sheet,omitempty"`
}

type Review struct {
	OpenSpec     *openspec.Bundle            `json:"openspec,omitempty"`
	Evidence     []openspec.ScenarioEvidence `json:"evidence,omitempty"`
	DiffComments []DiffComment               `json:"diff_comments,omitempty"`
	FactSheet    json.RawMessage             `json:"fact_sheet,omitempty"`
	Body         string                      `json:"body,omitempty"`
	Commits      map[string]string           `json:"commits,omitempty"`
	At           string                      `json:"at,omitempty"`
	When         string                      `json:"when,omitempty"`

	Checkout *struct {
		Run    int64  `json:"run"`
		Branch string `json:"branch"`
		Base   string `json:"base"`
		Holder string `json:"holder,omitempty"`
	} `json:"checkout,omitempty"`
	Spec  string `json:"spec,omitempty"`
	Files []struct {
		Name   string `json:"name"`
		Digest string `json:"digest"`
	} `json:"files,omitempty"`
	ID       int64  `json:"id"`
	Plan     int64  `json:"plan"`
	Key      string `json:"key,omitempty"`
	Ref      string `json:"ref"`
	Decision string `json:"decision,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Proof    string `json:"proof,omitempty"`
}

type CriticalLetter struct {
	PageSHA256 string `json:"page_sha256,omitempty"`
	Actor      string `json:"actor,omitempty"`
	DecidedAt  string `json:"decided_at,omitempty"`
	Part       string `json:"part"`
	Plan       int64  `json:"plan"`
	Before     string `json:"before"`
	Change     string `json:"change"`
	Allowed    bool   `json:"allowed"`
	Verdict    string `json:"verdict,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type CriticalRef struct {
	Letter int64  `json:"letter,omitempty"`
	Status string `json:"status"`
}

type QuestionImpact struct {
	Task   string `json:"task"`
	Option string `json:"option,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type UnblockedTask struct {
	Task   string `json:"task"`
	TaskID string `json:"task_id,omitempty"`
	Title  string `json:"title"`
	Reason string `json:"reason,omitempty"`
}

type OptionUnblocks struct {
	Option string          `json:"option"`
	Count  int             `json:"count"`
	Tasks  []UnblockedTask `json:"tasks"`
}

type DecisionUnblocks struct {
	Count           int              `json:"count"`
	DependsOnOption bool             `json:"depends_on_option,omitempty"`
	Tasks           []UnblockedTask  `json:"tasks"`
	ByOption        []OptionUnblocks `json:"by_option,omitempty"`
}

type InputRef struct {
	Task string `json:"task"`
	Part string `json:"part"`
}

type InputVersion struct {
	TaskID       string `json:"task_id"`
	Task         string `json:"task"`
	Title        string `json:"title"`
	Part         string `json:"part"`
	RequestID    int64  `json:"request_id,omitempty"`
	Version      int    `json:"version,omitempty"`
	CriterionRev int    `json:"criterion_rev,omitempty"`
	ArtifactRef  string `json:"artifact_ref,omitempty"`
}

type InputCheck struct {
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
	Inputs     []InputVersion `json:"inputs,omitempty"`
}

type Row struct {
	Text           string     `json:"text"`
	Source         int64      `json:"source"`
	Paths          []string   `json:"paths,omitempty"`
	Depends        []string   `json:"depends,omitempty"`
	Inputs         []InputRef `json:"inputs,omitempty"`
	RequiredChecks []string   `json:"required_checks,omitempty"`
}

type JournalQueryParams struct {
	Pinned bool
	Kind   string
	Query  string
	Date   string
	From   string
	To     string
	Limit  int
}

// Participation levels describe individual actions. They grant no authority over a task.
type Participation map[string]string

func (t Task) Key() string {
	return fmt.Sprintf("%s-%d", normalizeTaskPrefix(t.TaskPrefix), t.Number)
}

func (t Task) Closed() bool {
	return t.State == "cancelled" || t.State == "superseded"
}

func (s State) Lookup(key string) (Task, error) {
	want := strings.ToUpper(strings.TrimSpace(key))
	statePrefix := normalizeTaskPrefix(s.TaskPrefix)
	for _, t := range s.Data.Tasks {
		if strings.TrimSpace(t.TaskPrefix) == "" {
			t.TaskPrefix = statePrefix
		}
		if t.Key() == want {
			return t, nil
		}
	}
	return Task{}, errors.New("задача не найдена")
}

func (t Task) Current(r Review) bool {
	if r.Key == "" {
		return r.ID == t.Request && r.Plan == t.Plan
	}
	for _, p := range t.Parts {
		if p.Key == r.Key {
			if p.Request != r.ID || t.Verdict != "approve" {
				return false
			}
			// An unchanged criterion can retain a result from a previous plan.
			return r.Plan == t.Plan || (r.Plan < t.Plan && p.State == "accepted" && r.Decision == "approve")
		}
	}
	return false
}

// Only the server's current part projection can release a blocked run.
func (p Part) CriticalStep() string {
	if p.Critical == nil {
		return ""
	}
	switch p.Critical.Status {
	case "approved":
		return ""
	case "pending":
		return "wait_critical"
	case "returned", "renew":
		return "request_critical"
	case "unauthorized":
		return "check_authority"
	default:
		return "inspect"
	}
}

func (p Part) Unfinished() bool {
	switch p.State {
	case "missing", "stale", "resubmit", "returned":
		return true
	}
	return false
}

// A task can remain blocked even when its letter is not visible to the agent.
func (s *State) FilterCriticalLinks() {
	s.NormalizeTaskPrefixes()
	visible := make(map[int64]string)
	for _, l := range s.Data.Letters {
		if l.Critical != nil && l.Private != nil && !*l.Private {
			visible[l.ID] = l.Task
		}
	}
	for _, t := range s.Data.Tasks {
		for _, p := range t.Parts {
			if p.Critical != nil && visible[p.Critical.Letter] != t.ID {
				p.Critical.Letter = 0
			}
		}
	}
}

func (s State) VisibleLetters() map[int64]bool {
	ids := make(map[int64]bool)
	for _, l := range s.Data.Letters {
		if l.Private != nil && !*l.Private {
			ids[l.ID] = true
		}
	}
	return ids
}

func LetterStatus(l Letter) string {
	switch {
	case l.Obsolete:
		return "obsolete"
	case l.Critical != nil:
		if !l.Critical.Allowed {
			return "unauthorized"
		}
		if l.Critical.Verdict != "" {
			return l.Critical.Verdict
		}
		return "pending"
	case len(l.Options) > 0:
		if l.Answer != "" {
			return "answered"
		}
		return "pending"
	default:
		return l.Status
	}
}
