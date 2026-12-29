package coordination

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/reviewpolicy"
)

const (
	chiefDiskLowThresholdMB   int64 = 2048
	chiefRAGRetrieveTimeout         = 500 * time.Millisecond
	chiefRAGSnippetLimit            = 4
	chiefFailedDispatchScan         = 24
	chiefMaxFailedDispatches        = 6
	chiefMaxTaskAttention           = 8
	chiefMaxAttentionTaskScan       = 12
)

func (e *ChiefEngine) buildMainTurnPacketInput(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, sessionID int64,
	batch coordinator.CoalescedBatch, sessionHandoff, instruction string,
) (coordinator.ChiefPacketInput, []coordinator.RAGContextSnippet) {
	safety := e.enrichChiefSafetyState(snap.Safety)
	pktIn := coordinator.ChiefPacketInput{
		Batch:            batch,
		Schedule:         snap.Schedule,
		FailedDispatches: e.loadFailedDispatchesForPacket(ctx, q),
		OpenCards:        snap.OpenCards,
		PendingDecisions: snap.PendingDecisions,
		TaskAttention:    e.loadPublicTaskAttentionForPacket(ctx, q),
		Journal:          e.loadJournalContextForPacket(ctx, q),
		Friction:         coord.FrictionContext(ctx, q, observability.ShortSkillSHA),
		IntentDrift:      e.chiefPlanIntentDrift(ctx, snap.PendingDecisions),
		PinnedBrief:      e.loadPinnedBriefForPacket(ctx),
		Languages:        e.loadLanguagePolicyForPacket(),
		RecentFastChat:   e.loadRecentFastChatOnlyTurns(ctx, q, sessionID),
		Safety:           safety,
		SessionHandoff:   sessionHandoff,
		Instruction:      instruction,
		EphemeralIntake:  false,
	}
	ragSnippets := e.loadChiefRAGSnippets(ctx, snap, instruction)
	return pktIn, ragSnippets
}

func (e *ChiefEngine) enrichChiefSafetyState(base coordinator.ChiefSafetyState) coordinator.ChiefSafetyState {
	out := base
	if e != nil && e.app != nil {
		var sup *DeskCoordinatorSupervisor
		if s, ok := e.app.CoordinatorEngine().ResolveSupervisor().(*DeskCoordinatorSupervisor); ok && s != nil {
			sup = s
			if s.breaker != nil {
				out.BreakerState = strings.ToLower(strings.TrimSpace(s.breaker.State().String()))
				if s.breaker.IsOpen() {
					out.PausedByBreaker = true
				}
			}
		}
		if freeMB, ok := diskFreeMB(e.ProjectWorkDir()); ok {
			out.DiskFreeMB = freeMB
			thresholdMB := chiefDiskLowThresholdMB
			if cfg := effectiveDiskCleanupConfig(); cfg.ThresholdMB > 0 {
				thresholdMB = int64(cfg.ThresholdMB)
			}
			out.DiskLow = freeMB < thresholdMB
			if out.DiskLow && sup != nil {
				sup.TriggerAutoDiskCleanupAsync()
			}
		}
	}
	return out
}

func diskFreeBytes(dir string) (int64, bool) {
	path := strings.TrimSpace(dir)
	if path == "" {
		return 0, false
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Bsize <= 0 {
		return 0, false
	}
	freeBytes := uint64(st.Bavail) * uint64(st.Bsize)
	if freeBytes > math.MaxInt64 {
		return math.MaxInt64, true
	}
	return int64(freeBytes), true
}

func diskFreeMB(dir string) (int64, bool) {
	freeBytes, ok := diskFreeBytes(dir)
	if !ok {
		return 0, false
	}
	return freeBytes / (1024 * 1024), true
}

func (e *ChiefEngine) loadFailedDispatchesForPacket(ctx context.Context, q *dbgen.Queries) []coordinator.ChiefFailedDispatch {
	if q == nil {
		return nil
	}
	rows, err := q.CoordinatorListDispatches(ctx, chiefFailedDispatchScan)
	if err != nil {
		pgops.LogNonFatalErr("chief.packet.list_dispatches", err, context.Canceled)
		return nil
	}
	out := make([]coordinator.ChiefFailedDispatch, 0, chiefMaxFailedDispatches)
	for _, r := range rows {
		st := strings.ToLower(strings.TrimSpace(r.Status))
		if !isFailedDispatchStatus(st, r.ErrorMessage) {
			continue
		}
		var exitCode int
		if r.ExitCode != nil {
			exitCode = int(*r.ExitCode)
		}
		out = append(out, coordinator.ChiefFailedDispatch{
			ID:           r.ID,
			TaskKey:      r.TaskKey,
			PartKey:      r.PartKey,
			Status:       st,
			ErrorMessage: r.ErrorMessage,
			ExitCode:     exitCode,
		})
		if len(out) >= chiefMaxFailedDispatches {
			break
		}
	}
	return out
}

func isFailedDispatchStatus(status, errMsg string) bool {
	switch status {
	case "failed", "stalled", "timed_out", "interrupted", "cancelled", "crashed":
		return true
	case "completed", "running", "queued", "pending", "pending_confirm", "skipped":
		return false
	default:
		return strings.TrimSpace(errMsg) != ""
	}
}

func (e *ChiefEngine) loadPublicTaskAttentionForPacket(ctx context.Context, q *dbgen.Queries) []coordinator.ChiefTaskAttention {
	if e == nil || e.app == nil || q == nil {
		return nil
	}
	rawState, err := e.app.ReadOpenState(ctx)
	if err != nil || len(rawState) == 0 {
		return nil
	}
	var snap struct {
		Tasks []struct {
			ID           string `json:"id"`
			Number       int    `json:"number"`
			ClosedStatus string `json:"closed_status"`
		} `json:"tasks"`
	}
	if json.Unmarshal(rawState, &snap) != nil {
		return nil
	}
	project, pErr := q.GetProjectIdentity(ctx, e.ProjectKey())
	if pErr != nil {
		pgops.LogNonFatalErr("chief_packet.get_project_identity", pErr, pgx.ErrNoRows, context.Canceled)
		return nil
	}
	projectID := strings.TrimSpace(project.ProjectID)
	if projectID == "" {
		return nil
	}
	prefix := effectiveTaskPrefix(e.app)
	out := make([]coordinator.ChiefTaskAttention, 0, chiefMaxTaskAttention)
	scanned := 0
	for _, t := range snap.Tasks {
		if t.ClosedStatus != "" || strings.TrimSpace(t.ID) == "" {
			continue
		}
		scanned++
		if scanned > chiefMaxAttentionTaskScan {
			break
		}
		rows, lErr := q.ListPublicTaskAttention(ctx, dbgen.ListPublicTaskAttentionParams{
			ProjectID: projectID,
			TaskID:    t.ID,
		})
		if lErr != nil {
			pgops.LogNonFatalErrf(lErr, "chief_packet.list_public_task_attention(task=%s)", t.ID)
			continue
		}
		taskKey := ""
		if t.Number > 0 {
			taskKey = fmt.Sprintf("%s-%d", prefix, t.Number)
		}
		for _, r := range rows {
			if r.CompletedAt != nil || strings.EqualFold(r.Status, "resolved") || strings.EqualFold(r.Status, "completed") {
				continue
			}
			var runID int64
			if r.AssignedRunID != nil {
				runID = *r.AssignedRunID
			}
			out = append(out, coordinator.ChiefTaskAttention{
				ID:             r.ID,
				TaskKey:        taskKey,
				SourceLetterID: r.SourceLetterID,
				Status:         r.Status,
				AssignedRunID:  runID,
				OutcomeKind:    r.OutcomeKind,
			})
			if len(out) >= chiefMaxTaskAttention {
				return out
			}
		}
	}
	return out
}

func (e *ChiefEngine) loadPinnedBriefForPacket(ctx context.Context) string {
	if e == nil || e.app == nil || e.app.DB == nil {
		return ""
	}
	query := knowledge.SharedContextQuery{ProjectID: e.ProjectKey(), Scope: knowledge.SharedContextWorker}
	agentCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: deskkit.RoleAgent})
	if query.Validate(agentCtx) != nil {
		return ""
	}
	readCtx, cancel := context.WithTimeout(agentCtx, workerPinnedBriefTimeout)
	defer cancel()
	briefs, err := knowledge.NewLocalPG17Provider(e.app.DB).RecallPinnedBriefSnapshot(readCtx, query)
	if err != nil || len(briefs) == 0 {
		return ""
	}
	built, err := BuildCoordinatorPinnedBrief(agentCtx, query, briefs, "")
	if err != nil {
		return ""
	}
	return built.Text
}

func (e *ChiefEngine) loadLanguagePolicyForPacket() *coordinator.ChiefLanguagePolicy {
	if e == nil {
		return nil
	}
	dir := strings.TrimSpace(e.ProjectWorkDir())
	if dir == "" {
		return nil
	}
	lang := reviewpolicy.LoadRepoPolicy(dir).Languages
	if lang.Document == "" && lang.Communication == "" && (lang.Enforce == "" || lang.Enforce == reviewpolicy.LanguageEnforceOff) {
		return nil
	}
	return &coordinator.ChiefLanguagePolicy{
		Document:      lang.Document,
		Communication: lang.Communication,
		Enforce:       lang.Enforce,
	}
}

func (e *ChiefEngine) loadChiefRAGSnippets(
	ctx context.Context, snap ChiefStateSnapshot, instruction string,
) []coordinator.RAGContextSnippet {
	if e == nil || e.app == nil {
		return nil
	}
	sup, ok := e.app.CoordinatorEngine().ResolveSupervisor().(*DeskCoordinatorSupervisor)
	if !ok || sup == nil {
		return nil
	}
	retriever := sup.ragRetriever()
	if retriever == nil {
		return nil
	}
	query := buildChiefRAGQuery(snap, instruction)
	if query == "" {
		return nil
	}
	ragCtx, cancel := context.WithTimeout(ctx, chiefRAGRetrieveTimeout)
	defer cancel()
	snippets, err := retriever.Retrieve(ragCtx, query, chiefRAGSnippetLimit)
	if err != nil {
		pgops.LogNonFatalErr("chief.packet.rag_retrieve", err, context.Canceled, context.DeadlineExceeded)
		return nil
	}
	return snippets
}

func buildChiefRAGQuery(snap ChiefStateSnapshot, instruction string) string {
	var parts []string
	if s := strings.TrimSpace(instruction); s != "" {
		parts = append(parts, s)
	}
	for i := 0; i < len(snap.Schedule.Compatible) && len(parts) < 3; i++ {
		p := snap.Schedule.Compatible[i]
		if t := strings.TrimSpace(p.Title); t != "" {
			parts = append(parts, p.TaskKey+" "+t)
		}
	}
	for i := 0; i < len(snap.PendingDecisions) && len(parts) < 3; i++ {
		d := snap.PendingDecisions[i]
		if t := strings.TrimSpace(d.Title); t != "" {
			parts = append(parts, d.TaskKey+" "+t)
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}
