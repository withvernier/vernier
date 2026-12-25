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
	integrationProofCacheTTL = 5 * time.Minute
	integrationProofCacheCap = 16
	repoPolicyRelPath        = ".vernier/policy.yaml"
)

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
			proof, evalErr := s.evaluateTree(evalCtx, repo, commit, tree, policyCommit, migrations, key)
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

func (s Suite) evaluateTree(ctx context.Context, repo gitcheck.Repository, commit, tree, policyCommit string, migrations migrationConfig, key integrationProofKey) (gitcheck.IntegrationProof, error) {
	var empty gitcheck.IntegrationProof
	if err := migrations.checkVersions(ctx, repo, tree); err != nil {
		return empty, err
	}
	report, err := eval.Evaluate(ctx, eval.Request{PolicyCommit: policyCommit, RepoDir: repo.Path, Ref: commit, Commands: s.Commands, Timeout: s.Deadline()})
	suite := mergediag.Suite{Commands: s.Commands, Scenarios: s.Scenarios}
	if diag := suite.Diagnose(commit, tree, report, err, ctx.Err()); diag != nil {
		return empty, &CheckError{Diagnostic: *diag}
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
