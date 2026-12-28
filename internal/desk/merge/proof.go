package merge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/mergediag"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type CheckError struct {
	Diagnostic mergediag.Diagnostic
}

func (e *CheckError) Error() string {
	if e == nil {
		return ""
	}
	return e.Diagnostic.Format()
}

func (e *CheckError) Unwrap() error {
	if e == nil {
		return nil
	}
	return deskkit.Problem(e.Error())
}

func wrapMergeContextError(ctx context.Context, err error) error {
	ctxErr := err
	if ctxErr == nil && ctx != nil {
		ctxErr = ctx.Err()
	}
	if ctxErr == nil {
		return nil
	}
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)):
		cause := ctxErr
		if !errors.Is(cause, context.DeadlineExceeded) {
			cause = context.DeadlineExceeded
		}
		return deskkit.StatusError(http.StatusGatewayTimeout, "Проверка слияния прервана по таймауту. Обновите письмо и сверьте Git.", cause)
	case errors.Is(ctxErr, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)):
		cause := ctxErr
		if !errors.Is(cause, context.Canceled) {
			cause = context.Canceled
		}
		return deskkit.StatusError(http.StatusRequestTimeout, "Проверка слияния прервана. Сверьте состояние Git.", cause)
	default:
		return nil
	}
}

func wrapMergeError(ctx context.Context, prefix string, err error) error {
	if err == nil {
		return nil
	}
	if ctxErr := wrapMergeContextError(ctx, err); ctxErr != nil {
		return ctxErr
	}
	var appErr *deskkit.Error
	if errors.As(err, &appErr) {
		detail := appErr.Error()
		if prefix != "" {
			detail = prefix + ": " + detail
		}
		return deskkit.StatusError(appErr.HTTPStatus(), detail, err)
	}
	var p deskkit.Problem
	if errors.As(err, &p) {
		detail := p.Error()
		if prefix != "" {
			detail = prefix + ": " + detail
		}
		return deskkit.Problem(detail)
	}
	detail := err.Error()
	if prefix != "" {
		detail = prefix + ": " + detail
	}
	return deskkit.BadRequest(detail, err)
}

func (s Suite) Deadline() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return eval.DefaultTimeout
}

const (
	integrationProofCacheTTL = 15 * time.Minute
	integrationProofCacheCap = 64
	repoPolicyRelPath        = ".vernier/policy.yaml"
)

// VerifiedScenarioProof carries harness-captured evaluation evidence bound
// to an exact Git tree SHA and cryptographic receipt for verified-tree reuse.
type VerifiedScenarioProof struct {
	Scenario       string
	Command        string
	Status         string
	CommitSHA      string
	TreeSHA        string
	PolicyBlob     string
	EvidenceSHA256 string
	Dirty          bool
	AcceptVerified bool
	Report         string
}

func isLowerHexLen(raw string, want int) bool {
	if len(raw) != want {
		return false
	}
	for i := range raw {
		if c := raw[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isValidGitOID(raw string) bool { return isLowerHexLen(raw, 40) || isLowerHexLen(raw, 64) }
func isHexSHA256(raw string) bool   { return isLowerHexLen(raw, 64) }

func isDiffCheckCommand(cmd, scenario string) bool {
	if strings.EqualFold(strings.TrimSpace(scenario), "git diff --check") {
		return true
	}
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return false
	}
	if strings.Contains(strings.ToLower(trimmed), "git diff --check") {
		return true
	}
	fields := strings.Fields(trimmed)
	if len(fields) < 2 || fields[0] != "git" {
		return false
	}
	var hasDiff, hasCheck bool
	for _, f := range fields[1:] {
		hasDiff = hasDiff || f == "diff"
		hasCheck = hasCheck || f == "--check"
	}
	return hasDiff && hasCheck
}

func isAlwaysRunCommand(scenario, cmd string, alwaysRun []string) bool {
	if len(alwaysRun) == 0 {
		return false
	}
	sc, trimmedCmd := strings.TrimSpace(scenario), strings.TrimSpace(cmd)
	if sc == "" {
		return true
	}
	for _, name := range alwaysRun {
		if n := strings.TrimSpace(name); n != "" && (n == sc || (trimmedCmd != "" && n == trimmedCmd)) {
			return true
		}
	}
	return false
}

func matchesVerifiedProof(treeSHA, cmd, scenario, policyBlob string, checkPolicy bool, ev VerifiedScenarioProof) bool {
	treeSHA, cmd = strings.TrimSpace(treeSHA), strings.TrimSpace(cmd)
	if !isValidGitOID(treeSHA) || cmd == "" || isDiffCheckCommand(cmd, scenario) {
		return false
	}
	if strings.TrimSpace(ev.Status) != openspec.EvidencePassed || ev.Dirty {
		return false
	}
	evTree, digest := strings.TrimSpace(ev.TreeSHA), strings.TrimSpace(ev.EvidenceSHA256)
	if !isValidGitOID(evTree) || evTree != treeSHA || !isHexSHA256(digest) {
		return false
	}
	if checkPolicy {
		if evPolicy := strings.TrimSpace(ev.PolicyBlob); evPolicy != "" && evPolicy != policyBlob {
			return false
		}
	}
	if report := strings.TrimSpace(ev.Report); report != "" {
		if reportDigest, err := eval.ValidateIsolatedScenarioReport(report, ev.CommitSHA, evTree); err != nil || reportDigest != digest {
			return false
		}
	}
	if evCmd := strings.TrimSpace(ev.Command); evCmd != "" {
		return evCmd == cmd
	}
	evScenario := strings.TrimSpace(ev.Scenario)
	return ev.AcceptVerified && evScenario != "" && evScenario == cmd
}

// CanReuseVerifiedEvidence reports whether cmd on treeSHA is already proven
// by a clean, harness-bound VerifiedScenarioProof matching treeSHA and cmd.
// It fails closed on empty/invalid hashes, dirty runs, git diff --check, or
// mismatched tree, command, or receipt fields.
func CanReuseVerifiedEvidence(treeSHA string, cmd string, evidence []VerifiedScenarioProof) bool {
	for _, ev := range evidence {
		if matchesVerifiedProof(treeSHA, cmd, "", "", false, ev) {
			return true
		}
	}
	return false
}

type integrationProofKey struct {
	policyBlob    string
	migrationBlob string
	repo          gitcheck.Repository
	tree          string
	checks        string
}

type cachedIntegrationProof struct {
	proof gitcheck.IntegrationProof
	until time.Time
}

type proofFlight struct {
	done              chan struct{}
	cancel            context.CancelFunc
	proof             gitcheck.IntegrationProof
	err               error
	cancelableWaiters int
	pinned            bool
}

// Keep recent verified evaluations (bounded, keyed strictly by repo+tree+suite)
// and deduplicate concurrent identical evaluations with ref-counted cancellation.
var integrationProofCache struct {
	mu      sync.Mutex
	entries map[integrationProofKey]cachedIntegrationProof
	flights map[string]*proofFlight
}

func lookupIntegrationProofLocked(key integrationProofKey, now time.Time) (gitcheck.IntegrationProof, bool) {
	if entry, ok := integrationProofCache.entries[key]; ok && now.Before(entry.until) {
		return entry.proof, true
	}
	return gitcheck.IntegrationProof{}, false
}

func lookupIntegrationProof(key integrationProofKey) (gitcheck.IntegrationProof, bool) {
	integrationProofCache.mu.Lock()
	defer integrationProofCache.mu.Unlock()
	return lookupIntegrationProofLocked(key, time.Now())
}

func storeIntegrationProof(key integrationProofKey, proof gitcheck.IntegrationProof) {
	now := time.Now()
	integrationProofCache.mu.Lock()
	defer integrationProofCache.mu.Unlock()
	if integrationProofCache.entries == nil {
		integrationProofCache.entries = make(map[integrationProofKey]cachedIntegrationProof)
	}
	for k, v := range integrationProofCache.entries {
		if !now.Before(v.until) {
			delete(integrationProofCache.entries, k)
		}
	}
	if len(integrationProofCache.entries) >= integrationProofCacheCap {
		var oldestKey integrationProofKey
		var oldestTime time.Time
		for k, v := range integrationProofCache.entries {
			if oldestTime.IsZero() || v.until.Before(oldestTime) {
				oldestKey, oldestTime = k, v.until
			}
		}
		delete(integrationProofCache.entries, oldestKey)
	}
	integrationProofCache.entries[key] = cachedIntegrationProof{
		proof: proof,
		until: now.Add(integrationProofCacheTTL),
	}
}

func (s Suite) Run(repo gitcheck.Repository) gitcheck.IntegrationCheck {
	return s.runMode(repo, false)
}

func (s Suite) RunCancelable(repo gitcheck.Repository) gitcheck.IntegrationCheck {
	return s.runMode(repo, true)
}

func resolvePolicyBlob(ctx context.Context, repo gitcheck.Repository, policyCommit string) (string, error) {
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return "", err
	}
	if strings.TrimSpace(repo.Path) == "" || strings.TrimSpace(policyCommit) == "" {
		return "", nil
	}
	raw, err := RunReadOnlyGit(ctx, repo.Path, "ls-tree", policyCommit, "--", repoPolicyRelPath)
	if err != nil {
		return "", wrapMergeError(ctx, fmt.Sprintf("Не удалось прочитать %s в целевой ветке", repoPolicyRelPath), err)
	}
	entry := strings.TrimSpace(raw)
	if entry == "" {
		return "", nil
	}
	meta, _, _ := strings.Cut(entry, "\t")
	fields := strings.Fields(meta)
	if len(fields) == 3 && (fields[0] == "100644" || fields[0] == "100755") && fields[1] == "blob" {
		return fields[2], nil
	}
	return meta, nil
}

func (s Suite) runMode(repo gitcheck.Repository, cancelable bool) gitcheck.IntegrationCheck {
	return func(ctx context.Context, commit string) (gitcheck.IntegrationProof, error) {
		var empty gitcheck.IntegrationProof
		if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
			return empty, err
		}
		tree, err := repo.CommitTreeSHA(ctx, commit)
		if err != nil {
			return empty, wrapMergeError(ctx, "Не удалось определить tree_sha проверяемого коммита", err)
		}
		policyCommit, err := repo.Head(ctx, repo.Branch)
		if err != nil {
			return empty, wrapMergeError(ctx, "Не удалось определить HEAD целевой ветки", err)
		}
		policyBlob, err := resolvePolicyBlob(ctx, repo, policyCommit)
		if err != nil {
			return empty, err
		}
		migrations := s.migrations
		if migrations == nil {
			config, err := readMigrationConfig(ctx, repo, policyCommit)
			if err != nil {
				return empty, err
			}
			migrations = &config
		}
		if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
			return empty, err
		}
		key := integrationProofKey{policyBlob: policyBlob, migrationBlob: migrations.blob, repo: repo, tree: tree, checks: s.ID}
		if cached, ok := lookupIntegrationProof(key); ok {
			return cached, nil
		}
		flightKey := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s", repo.Key, repo.Path, repo.Branch, tree, s.ID+"@"+policyBlob)
		if migrations.blob != "" {
			flightKey += "\x00" + migrations.blob
		}
		flight, cached, hit := s.acquireProofFlight(ctx, flightKey, key, repo, commit, tree, policyCommit, *migrations, cancelable)
		if hit {
			return cached, nil
		}
		select {
		case <-ctx.Done():
			if cancelable {
				releaseCancelableFlight(flightKey, flight)
			}
			return empty, wrapMergeContextError(ctx, ctx.Err())
		case <-flight.done:
			if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
				return empty, err
			}
			if flight.err != nil {
				return empty, flight.err
			}
			return flight.proof, nil
		}
	}
}

func (s Suite) acquireProofFlight(
	ctx context.Context,
	flightKey string,
	key integrationProofKey,
	repo gitcheck.Repository,
	commit, tree, policyCommit string,
	migrations migrationConfig,
	cancelable bool,
) (*proofFlight, gitcheck.IntegrationProof, bool) {
	integrationProofCache.mu.Lock()
	defer integrationProofCache.mu.Unlock()
	if cached, ok := lookupIntegrationProofLocked(key, time.Now()); ok {
		return nil, cached, true
	}
	flight := integrationProofCache.flights[flightKey]
	if flight == nil {
		if integrationProofCache.flights == nil {
			integrationProofCache.flights = make(map[string]*proofFlight)
		}
		evalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.Deadline())
		flight = &proofFlight{
			done:   make(chan struct{}),
			cancel: cancel,
		}
		integrationProofCache.flights[flightKey] = flight
		go func() {
			defer cancel()
			proof, evalErr := s.evaluateTree(evalCtx, repo, commit, tree, policyCommit, migrations, key, cancelable)
			integrationProofCache.mu.Lock()
			flight.proof = proof
			flight.err = evalErr
			if integrationProofCache.flights[flightKey] == flight {
				delete(integrationProofCache.flights, flightKey)
			}
			close(flight.done)
			integrationProofCache.mu.Unlock()
		}()
	}
	if cancelable {
		flight.cancelableWaiters++
	} else {
		flight.pinned = true
	}
	return flight, gitcheck.IntegrationProof{}, false
}

func releaseCancelableFlight(flightKey string, flight *proofFlight) {
	integrationProofCache.mu.Lock()
	if flight.cancelableWaiters > 0 {
		flight.cancelableWaiters--
	}
	shouldCancel := !flight.pinned && flight.cancelableWaiters == 0
	if shouldCancel && integrationProofCache.flights[flightKey] == flight {
		delete(integrationProofCache.flights, flightKey)
	}
	integrationProofCache.mu.Unlock()
	if shouldCancel {
		flight.cancel()
	}
}

func (s Suite) canUseVerifiedTreeFastPath(ctx context.Context, repo gitcheck.Repository, commit, tree, policyBlob string) (bool, error) {
	if len(s.VerifiedEvidence) == 0 {
		return false, nil
	}
	submittedTree := strings.TrimSpace(s.SubmittedTreeSHA)
	if !isValidGitOID(tree) || !isValidGitOID(submittedTree) || tree != submittedTree {
		return false, nil
	}
	commitPolicyBlob, err := resolvePolicyBlob(ctx, repo, commit)
	if err != nil {
		return false, err
	}
	return commitPolicyBlob == policyBlob, nil
}

func (s Suite) canReuseCommand(tree, cmd, scenario, policyBlob string) bool {
	if isDiffCheckCommand(cmd, scenario) || isAlwaysRunCommand(scenario, cmd, s.AlwaysRunScenarios) {
		return false
	}
	for _, ev := range s.VerifiedEvidence {
		if matchesVerifiedProof(tree, cmd, scenario, policyBlob, true, ev) {
			return true
		}
	}
	return false
}

func (s Suite) commandsToEvaluate(ctx context.Context, repo gitcheck.Repository, commit, tree, targetHead, policyBlob string) ([]string, []string, error) {
	eligible, err := s.canUseVerifiedTreeFastPath(ctx, repo, commit, tree, policyBlob)
	if err != nil {
		return s.Commands, s.Scenarios, err
	}
	if !eligible {
		return s.commandsToEvaluateThreeWayFastPath(ctx, repo, commit, tree, targetHead, policyBlob)
	}
	var commands, scenarios []string
	for i, cmd := range s.Commands {
		scenario := ""
		if i < len(s.Scenarios) {
			scenario = s.Scenarios[i]
		}
		if s.canReuseCommand(tree, cmd, scenario, policyBlob) {
			continue
		}
		commands = append(commands, cmd)
		if len(s.Scenarios) > 0 {
			scenarios = append(scenarios, scenario)
		}
	}
	return s.narrowCommandsByImpact(ctx, repo, commit, targetHead, policyBlob, false, nil, commands, scenarios, nil)
}

func (s Suite) evaluateTree(ctx context.Context, repo gitcheck.Repository, commit, tree, policyCommit string, migrations migrationConfig, key integrationProofKey, cancelable bool) (gitcheck.IntegrationProof, error) {
	var empty gitcheck.IntegrationProof
	if err := migrations.checkVersions(ctx, repo, tree); err != nil {
		return empty, err
	}
	commands, scenarios, err := s.commandsToEvaluate(ctx, repo, commit, tree, policyCommit, key.policyBlob)
	if err != nil {
		return empty, err
	}
	directChecks, evalCmds, evalScenarios := splitDirectDiffChecks(commands, scenarios, commit)
	for _, dc := range directChecks {
		if err := runDirectDiffCheck(ctx, repo, commit, tree, dc, s.Deadline()); err != nil {
			return empty, err
		}
	}
	if len(evalCmds) > 0 || len(s.Commands) == 0 {
		_ = cancelable
		report, evalErr := eval.Evaluate(ctx, eval.Request{
			PolicyCommit:      policyCommit,
			RepoDir:           repo.Path,
			Ref:               commit,
			Commands:          evalCmds,
			Timeout:           s.Deadline(),
			FailFast:          true,
			DefaultGoMaxProcs: DefaultMergeGoMaxProcs,
		})
		diagSuite := mergediag.Suite{Commands: evalCmds, Scenarios: evalScenarios, Timeout: s.Deadline()}
		if diag := diagSuite.Diagnose(commit, tree, report, evalErr, ctx.Err()); diag != nil {
			return empty, &CheckError{Diagnostic: *diag}
		}
	}
	proof := gitcheck.IntegrationProof{Tree: tree, Checks: s.ID, Passed: true}
	storeIntegrationProof(key, proof)
	return proof, nil
}

func (s Suite) Confirms(proof gitcheck.IntegrationProof, tree string) bool {
	return proof.Passed && tree != "" && proof.Tree == tree && s.ID != "" && proof.Checks == s.ID
}

// Always resolve the actual tip, even when reusing an earlier proof.
func (s Suite) FastForwardProof(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, proof gitcheck.IntegrationProof) (gitcheck.IntegrationProof, error) {
	return s.fastForwardProof(ctx, repo, p, proof, false)
}

// FastForwardProofCancelable verifies a fast-forward tip while respecting caller cancellation.
func (s Suite) FastForwardProofCancelable(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration) (gitcheck.IntegrationProof, error) {
	return s.fastForwardProof(ctx, repo, p, gitcheck.IntegrationProof{}, true)
}

func (s Suite) fastForwardProof(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration, proof gitcheck.IntegrationProof, cancelable bool) (gitcheck.IntegrationProof, error) {
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return gitcheck.IntegrationProof{}, err
	}
	tip := strings.TrimSpace(p.SyncHead)
	if tip == "" {
		tip = strings.TrimSpace(p.SHA)
	}
	tree, err := repo.CommitTreeSHA(ctx, tip)
	if err != nil {
		if ctxErr := wrapMergeContextError(ctx, err); ctxErr != nil {
			return gitcheck.IntegrationProof{}, ctxErr
		}
		return gitcheck.IntegrationProof{}, deskkit.Problem("Не удалось определить tree_sha итогового коммита.")
	}
	if tree == "" {
		return gitcheck.IntegrationProof{}, deskkit.Problem("Не удалось определить tree_sha итогового коммита.")
	}
	unbound := s.migrations == nil
	if unbound {
		target := p.TargetHead
		if target == "" {
			target, err = repo.Head(ctx, repo.Branch)
			if err != nil {
				return gitcheck.IntegrationProof{}, wrapMergeError(ctx, "Не удалось определить HEAD целевой ветки", err)
			}
		}
		config, err := readMigrationConfig(ctx, repo, target)
		if err != nil {
			return gitcheck.IntegrationProof{}, err
		}
		s.migrations = &config
	}
	if !s.Confirms(proof, tree) {
		proof, err = s.runMode(repo, cancelable)(ctx, tip)
		if err != nil {
			return gitcheck.IntegrationProof{}, err
		}
		if !s.Confirms(proof, tree) {
			return gitcheck.IntegrationProof{}, deskkit.Problem("Нет подтверждения обязательных проверок итогового дерева.")
		}
	} else if unbound {
		// Hand-built suites do not bind migration configuration into their ID.
		if err := s.migrations.checkVersions(ctx, repo, tree); err != nil {
			return gitcheck.IntegrationProof{}, err
		}
	}
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return gitcheck.IntegrationProof{}, err
	}
	return proof, nil
}
