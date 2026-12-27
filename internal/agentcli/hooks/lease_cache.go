package hooks

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/ops"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/gitcheck"
	"vernier/internal/hook"
	"vernier/internal/security"
)

const maxLocalPolicyLeaseCacheTTL = hook.DefaultPolicyLeaseTTL

var (
	policyLeaseCacheMu sync.RWMutex
	policyLeaseCache   = map[string]CachedPolicyLease{}
	policyLeaseNow     = time.Now
)

// CachedPolicyLease stores a verified server-signed PolicyLease bound to (origin, cwd).
type CachedPolicyLease struct {
	Origin     string           `json:"origin"`
	WorkDir    string           `json:"work_dir"`
	LocalRoot  string           `json:"local_root"`
	Branch     string           `json:"branch"`
	HeadSHA    string           `json:"head_sha"`
	Repo       string           `json:"repo"`
	TaskID     string           `json:"task_id"`
	Phase      string           `json:"phase"`
	Holder     string           `json:"holder,omitempty"`
	Lease      hook.PolicyLease `json:"lease"`
	Sig        string           `json:"sig"`
	LeaseKeyID string           `json:"lease_key_id,omitempty"`
	CachedAt   int64            `json:"cached_at"`
}

func resolveClientLeaseSecret(c deskclient.Client) []byte {
	if raw := strings.TrimSpace(os.Getenv("VRN_HOOK_LEASE_SECRET")); raw != "" {
		return []byte(raw)
	}
	if tok := strings.TrimSpace(c.Bearer); tok != "" {
		return hook.DeriveBearerLeaseSecret(tok)
	}
	return nil
}

func nearestGitWorktreeRoot(dir string) string {
	cur := workflow.NormalizeHookHintPath(dir)
	if cur == "" {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return workflow.NormalizeHookHintPath(dir)
		}
		cur = parent
	}
}

func policyLeaseCacheKey(origin, workDir string) string {
	normOrigin := strings.TrimRight(strings.TrimSpace(origin), "/")
	normDir := nearestGitWorktreeRoot(workDir)
	return normOrigin + "\x00" + normDir
}

func policyLeaseCacheFilePath(cacheKey string) string {
	baseDir := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if baseDir != "" {
		baseDir = filepath.Join(baseDir, "vrn-agent", "hook-leases")
	} else if envDir := strings.TrimSpace(os.Getenv("VRN_AGENT_STATE_DIR")); envDir != "" {
		baseDir = filepath.Join(envDir, "hook-leases")
	} else {
		home, err := UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return ""
		}
		baseDir = filepath.Join(home, ".local", "state", "vrn-agent", "hook-leases")
	}
	digest := ops.SHA256Hex([]byte(cacheKey))
	if len(digest) > 24 {
		digest = digest[:24]
	}
	return filepath.Join(baseDir, digest+".json")
}

func readDiskPolicyLease(cacheKey string) (CachedPolicyLease, bool) {
	path := policyLeaseCacheFilePath(cacheKey)
	if path == "" {
		return CachedPolicyLease{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return CachedPolicyLease{}, false
	}
	var entry CachedPolicyLease
	if json.Unmarshal(raw, &entry) != nil {
		return CachedPolicyLease{}, false
	}
	return entry, true
}

func writeDiskPolicyLease(cacheKey string, entry CachedPolicyLease) {
	path := policyLeaseCacheFilePath(cacheKey)
	if path == "" {
		return
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".lease-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

func deletePolicyLeaseKey(cacheKey string) {
	policyLeaseCacheMu.Lock()
	delete(policyLeaseCache, cacheKey)
	policyLeaseCacheMu.Unlock()
	if path := policyLeaseCacheFilePath(cacheKey); path != "" {
		_ = os.Remove(path)
	}
}

func loadPolicyLeaseEntry(key string) (CachedPolicyLease, bool) {
	policyLeaseCacheMu.RLock()
	entry, ok := policyLeaseCache[key]
	policyLeaseCacheMu.RUnlock()
	if ok {
		return entry, true
	}
	return readDiskPolicyLease(key)
}

func deletePolicyLeaseForEntry(origin, primaryKey string, entry CachedPolicyLease) {
	deletePolicyLeaseKey(primaryKey)
	if entry.WorkDir != "" {
		if k := policyLeaseCacheKey(origin, entry.WorkDir); k != primaryKey {
			deletePolicyLeaseKey(k)
		}
	}
	if entry.LocalRoot != "" {
		if k := policyLeaseCacheKey(origin, entry.LocalRoot); k != primaryKey {
			deletePolicyLeaseKey(k)
		}
	}
}

// InvalidatePolicyLeaseCache removes any cached lease for (origin, workDir) and its bound localRoot.
func InvalidatePolicyLeaseCache(origin, workDir string) {
	if strings.TrimSpace(origin) == "" || strings.TrimSpace(workDir) == "" {
		return
	}
	key := policyLeaseCacheKey(origin, workDir)
	if entry, ok := loadPolicyLeaseEntry(key); ok {
		deletePolicyLeaseForEntry(origin, key, entry)
		return
	}
	deletePolicyLeaseKey(key)
}

// InvalidatePolicyLeaseOnRev evicts a cached lease (both workDir and localRoot keys) when the server reports a different rev.
func InvalidatePolicyLeaseOnRev(origin, workDir string, rev int64) {
	if rev < 1 || strings.TrimSpace(origin) == "" || strings.TrimSpace(workDir) == "" {
		return
	}
	key := policyLeaseCacheKey(origin, workDir)
	entry, ok := loadPolicyLeaseEntry(key)
	if !ok || entry.Lease.Rev == rev {
		return
	}
	deletePolicyLeaseForEntry(origin, key, entry)
	if entry.LocalRoot == "" {
		return
	}
	normOrigin := strings.TrimRight(strings.TrimSpace(origin), "/")
	normRoot := workflow.NormalizeHookHintPath(entry.LocalRoot)
	policyLeaseCacheMu.RLock()
	var staleKeys []string
	for k, e := range policyLeaseCache {
		if strings.TrimRight(strings.TrimSpace(e.Origin), "/") == normOrigin &&
			workflow.NormalizeHookHintPath(e.LocalRoot) == normRoot &&
			e.Lease.Rev != rev {
			staleKeys = append(staleKeys, k)
		}
	}
	policyLeaseCacheMu.RUnlock()
	for _, k := range staleKeys {
		deletePolicyLeaseKey(k)
	}
}

// CachedPolicyLeaseFingerprint returns the last cached structural lease_fingerprint for (origin, workDir)
// so lightweight renewal requests can compare fingerprints without reading a full desk snapshot.
func CachedPolicyLeaseFingerprint(c deskclient.Client, workDir string) string {
	if strings.TrimSpace(c.EffectiveBaseURL()) == "" || strings.TrimSpace(workDir) == "" {
		return ""
	}
	key := policyLeaseCacheKey(c.EffectiveBaseURL(), workDir)
	entry, ok := loadPolicyLeaseEntry(key)
	if !ok {
		return ""
	}
	return strings.TrimSpace(entry.Lease.LeaseFingerprint)
}

// InvalidatePolicyLeaseOnFingerprint evicts cached leases when the structural lease_fingerprint
// changes, while preserving cached entries across unrelated desk_meta.rev noise (ADR-0062 §2.2).
func InvalidatePolicyLeaseOnFingerprint(origin, workDir string, runID int64, fingerprint string) bool {
	if strings.TrimSpace(origin) == "" || strings.TrimSpace(workDir) == "" {
		return false
	}
	key := policyLeaseCacheKey(origin, workDir)
	entry, ok := loadPolicyLeaseEntry(key)
	if !ok {
		return false
	}
	cachedFP := strings.TrimSpace(entry.Lease.LeaseFingerprint)
	nextFP := strings.TrimSpace(fingerprint)
	if cachedFP != "" && nextFP != "" && strings.EqualFold(cachedFP, nextFP) && (runID <= 0 || entry.Lease.RunID == runID) {
		return false
	}
	evictCachedPolicyLeaseMatches(origin, key, entry, runID, nextFP)
	return true
}

// ApplyPolicyLeaseInvalidationEvent handles an addressed SSE policy_lease_invalidated event
// by evicting any cached lease affected by the structural transition (including hold_active).
func ApplyPolicyLeaseInvalidationEvent(origin, workDir string, runID int64, leaseFingerprint, reason string) bool {
	if strings.TrimSpace(origin) == "" {
		return false
	}
	normOrigin := strings.TrimRight(strings.TrimSpace(origin), "/")
	nextFP := strings.TrimSpace(leaseFingerprint)
	forceEvict := nextFP == "" || reason == "hold_active" || reason == "run_inactive" || reason == "taint_blocked"
	evicted := false
	if strings.TrimSpace(workDir) != "" {
		key := policyLeaseCacheKey(origin, workDir)
		if entry, ok := loadPolicyLeaseEntry(key); ok && (runID <= 0 || entry.Lease.RunID == runID) {
			if forceEvict || !strings.EqualFold(strings.TrimSpace(entry.Lease.LeaseFingerprint), nextFP) {
				deletePolicyLeaseForEntry(origin, key, entry)
				evicted = true
			}
		}
	}
	if runID > 0 {
		policyLeaseCacheMu.RLock()
		var matching []string
		for k, e := range policyLeaseCache {
			if strings.TrimRight(strings.TrimSpace(e.Origin), "/") != normOrigin || e.Lease.RunID != runID {
				continue
			}
			if forceEvict || !strings.EqualFold(strings.TrimSpace(e.Lease.LeaseFingerprint), nextFP) {
				matching = append(matching, k)
			}
		}
		policyLeaseCacheMu.RUnlock()
		for _, k := range matching {
			deletePolicyLeaseKey(k)
			evicted = true
		}
	}
	return evicted
}

func evictCachedPolicyLeaseMatches(origin, key string, entry CachedPolicyLease, runID int64, nextFP string) {
	deletePolicyLeaseForEntry(origin, key, entry)
	if entry.LocalRoot == "" {
		return
	}
	normOrigin := strings.TrimRight(strings.TrimSpace(origin), "/")
	normRoot := workflow.NormalizeHookHintPath(entry.LocalRoot)
	policyLeaseCacheMu.RLock()
	var staleKeys []string
	for k, e := range policyLeaseCache {
		if strings.TrimRight(strings.TrimSpace(e.Origin), "/") != normOrigin || workflow.NormalizeHookHintPath(e.LocalRoot) != normRoot {
			continue
		}
		if runID > 0 && e.Lease.RunID != runID {
			continue
		}
		if nextFP == "" || !strings.EqualFold(strings.TrimSpace(e.Lease.LeaseFingerprint), nextFP) {
			staleKeys = append(staleKeys, k)
		}
	}
	policyLeaseCacheMu.RUnlock()
	for _, k := range staleKeys {
		deletePolicyLeaseKey(k)
	}
}

// LookupCachedPolicyLease returns a cryptographically verified, non-expired, non-tainted
// PolicyLease cached for (c.EffectiveBaseURL(), workDir) in local or remote mode.
func LookupCachedPolicyLease(c deskclient.Client, workDir, taskFlag, partFlag string, runFlag int64) (*CachedPolicyLease, bool) {
	if strings.TrimSpace(c.EffectiveBaseURL()) == "" || strings.TrimSpace(workDir) == "" {
		return nil, false
	}
	secret := resolveClientLeaseSecret(c)
	if len(secret) == 0 {
		return nil, false
	}
	key := policyLeaseCacheKey(c.EffectiveBaseURL(), workDir)
	policyLeaseCacheMu.RLock()
	entry, ok := policyLeaseCache[key]
	policyLeaseCacheMu.RUnlock()
	if !ok {
		entry, ok = readDiskPolicyLease(key)
		if !ok {
			return nil, false
		}
		policyLeaseCacheMu.Lock()
		policyLeaseCache[key] = entry
		policyLeaseCacheMu.Unlock()
	}

	now := policyLeaseNow()
	if now.Unix()-entry.CachedAt > int64(maxLocalPolicyLeaseCacheTTL/time.Second) {
		deletePolicyLeaseForEntry(c.EffectiveBaseURL(), key, entry)
		return nil, false
	}
	if err := hook.VerifyPolicyLease(entry.Lease, entry.Sig, secret, now); err != nil {
		deletePolicyLeaseForEntry(c.EffectiveBaseURL(), key, entry)
		return nil, false
	}
	signedPhase := strings.TrimSpace(entry.Lease.Phase)
	if signedPhase == "" || (strings.TrimSpace(entry.Phase) != "" && strings.TrimSpace(entry.Phase) != signedPhase) {
		deletePolicyLeaseForEntry(c.EffectiveBaseURL(), key, entry)
		return nil, false
	}
	if runFlag > 0 && entry.Lease.RunID != runFlag {
		return nil, false
	}
	if taskFlag != "" && entry.Lease.TaskKey != taskFlag && entry.TaskID != taskFlag {
		return nil, false
	}
	if partFlag != "" && entry.Lease.PartKey != partFlag {
		return nil, false
	}
	if strings.TrimSpace(entry.LocalRoot) == "" {
		return nil, false
	}
	cp := entry
	cp.Phase = signedPhase
	return &cp, true
}

// StoreCachedPolicyLease verifies and caches a server-signed PolicyLease for (c.EffectiveBaseURL(), workDir).
func StoreCachedPolicyLease(ctx context.Context, c deskclient.Client, workDir string, bound *RunBinding, phase string, lease *hook.PolicyLease, sig, keyID string) {
	if strings.TrimSpace(c.EffectiveBaseURL()) == "" || bound == nil {
		return
	}
	baseURL := c.EffectiveBaseURL()
	if lease == nil || strings.TrimSpace(sig) == "" || lease.TaintBlocked || lease.HoldActive || bound.HoldActive {
		InvalidatePolicyLeaseCache(baseURL, workDir)
		if bound.Root != "" && bound.Root != workDir {
			InvalidatePolicyLeaseCache(baseURL, bound.Root)
		}
		return
	}
	secret := resolveClientLeaseSecret(c)
	if len(secret) == 0 {
		return
	}
	now := policyLeaseNow()
	if err := hook.VerifyPolicyLease(*lease, sig, secret, now); err != nil {
		InvalidatePolicyLeaseCache(baseURL, workDir)
		if bound.Root != "" && bound.Root != workDir {
			InvalidatePolicyLeaseCache(baseURL, bound.Root)
		}
		return
	}
	signedPhase := strings.TrimSpace(lease.Phase)
	if signedPhase == "" || (strings.TrimSpace(phase) != "" && signedPhase != strings.TrimSpace(phase)) {
		InvalidatePolicyLeaseCache(baseURL, workDir)
		if bound.Root != "" && bound.Root != workDir {
			InvalidatePolicyLeaseCache(baseURL, bound.Root)
		}
		return
	}
	localRoot := bound.Root
	if localRoot == "" {
		localRoot = workflow.ResolveLocalRepoRootContext(ctx, "", workDir, true)
	}
	entry := CachedPolicyLease{
		Origin:     baseURL,
		WorkDir:    workflow.NormalizeHookHintPath(workDir),
		LocalRoot:  localRoot,
		Branch:     bound.Branch,
		HeadSHA:    bound.HeadSHA,
		Repo:       bound.Repo,
		TaskID:     bound.TaskID,
		Phase:      signedPhase,
		Holder:     bound.Holder,
		Lease:      *lease,
		Sig:        sig,
		LeaseKeyID: keyID,
		CachedAt:   now.Unix(),
	}
	storeEntry := func(dir string) {
		if strings.TrimSpace(dir) == "" {
			return
		}
		key := policyLeaseCacheKey(baseURL, dir)
		policyLeaseCacheMu.Lock()
		policyLeaseCache[key] = entry
		policyLeaseCacheMu.Unlock()
		writeDiskPolicyLease(key, entry)
	}
	storeEntry(workDir)
	if localRoot != "" && policyLeaseCacheKey(baseURL, localRoot) != policyLeaseCacheKey(baseURL, workDir) {
		storeEntry(localRoot)
	}
}

// StoreLocalPolicyLease signs and caches a short-lived local PolicyLease from a verified local binding.
func StoreLocalPolicyLease(ctx context.Context, c deskclient.Client, workDir string, bound *RunBinding, s deskclient.State, taint security.TaintState) {
	if c.ConfigErr != nil || c.IsRemote() || bound == nil || strings.TrimSpace(c.EffectiveBaseURL()) == "" {
		return
	}
	baseURL := c.EffectiveBaseURL()
	if bound.HoldActive || taint.IsActiveTaint() {
		InvalidatePolicyLeaseCache(baseURL, workDir)
		if bound.Root != "" && bound.Root != workDir {
			InvalidatePolicyLeaseCache(baseURL, bound.Root)
		}
		return
	}
	secret := resolveClientLeaseSecret(c)
	if len(secret) == 0 {
		return
	}
	phase, allowedPaths := ResolveRunPhaseAndPaths(s, bound)
	now := policyLeaseNow().UTC()
	lease := hook.PolicyLease{
		RunID:            bound.RunID,
		TaskID:           strings.TrimSpace(bound.TaskID),
		TaskKey:          bound.TaskKey,
		PartKey:          bound.Part,
		PlanVersion:      bound.Plan,
		Phase:            string(phase),
		CriticalStatus:   strings.TrimSpace(bound.CriticalStatus),
		HoldActive:       bound.HoldActive,
		LeaseFingerprint: strings.TrimSpace(bound.LeaseFingerprint),
		AllowedPaths:     append([]string(nil), allowedPaths...),
		Rev:              bound.Rev,
		TaintBlocked:     false,
		IssuedAt:         now.Unix(),
		ExpiresAt:        now.Add(maxLocalPolicyLeaseCacheTTL).Unix(),
	}
	if lease.LeaseFingerprint == "" {
		if fp, err := lease.ComputeFingerprint(); err == nil {
			lease.LeaseFingerprint = fp
		}
	}
	sig, err := hook.SignPolicyLease(lease, secret)
	if err != nil {
		return
	}
	StoreCachedPolicyLease(ctx, c, workDir, bound, string(phase), &lease, sig, hook.PolicyLeaseKeyID(secret))
}

func cachedLeaseToBindingAndState(entry *CachedPolicyLease, holderFlag string) (*RunBinding, deskclient.State) {
	bound := &RunBinding{
		Rev:              entry.Lease.Rev,
		TaskID:           cmp.Or(entry.TaskID, entry.Lease.TaskID, entry.Lease.TaskKey),
		TaskKey:          entry.Lease.TaskKey,
		Plan:             entry.Lease.PlanVersion,
		Part:             entry.Lease.PartKey,
		RunID:            entry.Lease.RunID,
		CriticalStatus:   entry.Lease.CriticalStatus,
		HoldActive:       entry.Lease.HoldActive,
		LeaseFingerprint: entry.Lease.LeaseFingerprint,
		Repo:             entry.Repo,
		Root:             entry.LocalRoot,
		Branch:           entry.Branch,
		HeadSHA:          entry.HeadSHA,
		Holder:           cmp.Or(holderFlag, entry.Holder),
	}
	verdict := "approve"
	partState := ""
	switch hook.Phase(strings.TrimSpace(entry.Lease.Phase)) {
	case hook.PhaseSpec:
		verdict = ""
	case hook.PhaseReview:
		partState = "review"
	case hook.PhaseImplement:
	default:
	}
	var s deskclient.State
	s.Project = entry.Repo
	s.Data.Rev = entry.Lease.Rev
	s.Data.Tasks = []deskclient.Task{{
		ID:      bound.TaskID,
		Verdict: verdict,
		Plan:    int64(entry.Lease.PlanVersion),
		Parts: []deskclient.Part{{
			Key:   entry.Lease.PartKey,
			State: partState,
			Paths: append([]string(nil), entry.Lease.AllowedPaths...),
		}},
	}}
	return bound, s
}

func remotePreToolCheckWithLease(workDir string, entry *CachedPolicyLease, ev hook.HookEvent) hook.LifecycleResult {
	hasCmd := strings.TrimSpace(ev.Command) != ""
	hasPaths := len(ev.FilePaths) > 0
	phase := hook.Phase(strings.TrimSpace(entry.Lease.Phase))
	if phase == hook.PhaseImplement && security.IsCriticalGateBlocked(entry.Lease.CriticalStatus) {
		phase = hook.PhaseReview
	}
	if hasCmd {
		polDir, boundRoot := resolveBoundShellDirs(workDir, entry.LocalRoot)
		dec := hook.EvaluatePreToolPolicy(hook.PolicyInput{
			Phase:        phase,
			Command:      ev.Command,
			WorkDir:      polDir,
			BoundRoot:    boundRoot,
			AllowedPaths: entry.Lease.AllowedPaths,
			HoldActive:   entry.Lease.HoldActive,
		})
		if !dec.Allowed {
			return hook.LifecycleResult{Allowed: false, Reason: dec.Reason}
		}
	}
	if !hasPaths || workflow.IsReadOnlyToolName(ev.ToolName) {
		return hook.LifecycleResult{Allowed: true}
	}
	if entry.Lease.HoldActive {
		return hook.LifecycleResult{Allowed: false, Reason: "активен hold запуска (hold_active=true): запись файлов запрещена fail-closed"}
	}
	relPaths := workflow.NormalizeRelativeWritePaths(workDir, entry.LocalRoot, ev.FilePaths)
	if err := gitcheck.CheckWritePaths(entry.LocalRoot, entry.Lease.AllowedPaths, relPaths); err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  enrichHookWriteDenialReason(entry.Lease.PartKey+": "+err.Error(), entry.LocalRoot, workDir, relPaths),
		}
	}
	return hook.LifecycleResult{Allowed: true}
}
