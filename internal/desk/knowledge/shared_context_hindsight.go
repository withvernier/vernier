package knowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/internal/rag"
)

const (
	hindsightActiveTag = "vrn-active"
	hindsightStaleTag  = "vrn-stale-input"
	hindsightBodyLimit = 2 << 20
)

// ErrHindsightUnavailable identifies an external failure. A caller can retry
// Recall on the local provider. For writes, the local operation has committed.
var ErrHindsightUnavailable = errors.New("Hindsight unavailable")

// HindsightConfig configures an opt-in connection to the Hindsight HTTP API.
// Zero timeouts use 750 ms for recall and 5 s for writes.
type HindsightConfig struct {
	BaseURL       string
	APIKey        string
	Client        *http.Client
	RecallTimeout time.Duration
	WriteTimeout  time.Duration
}

// HindsightProvider adds an external search index to a local SharedContextProvider.
// The local provider owns provenance, access control, lifecycle and the pinned
// core. Hindsight receives public entries and can rank locally visible records
// by document ID. Its generated text and labels never enter shared context.
type HindsightProvider struct {
	local  SharedContextProvider
	config HindsightConfig
	client http.Client
}

var _ SharedContextProvider = (*HindsightProvider)(nil)

func NewHindsightProvider(local SharedContextProvider, config HindsightConfig) (*HindsightProvider, error) {
	base, err := url.Parse(config.BaseURL)
	if err != nil || base.Hostname() == "" || (base.Scheme != "https" && base.Scheme != "http") ||
		base.User != nil || base.ForceQuery || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("Hindsight requires an absolute HTTP(S) base URL without credentials, query, or fragment")
	}
	if local == nil || config.RecallTimeout < 0 || config.WriteTimeout < 0 {
		return nil, errors.New("Hindsight requires a local provider and non-negative timeouts")
	}
	if config.RecallTimeout == 0 {
		config.RecallTimeout = 750 * time.Millisecond
	}
	if config.WriteTimeout == 0 {
		config.WriteTimeout = 5 * time.Second
	}
	config.BaseURL = strings.TrimRight(base.String(), "/")
	var client http.Client
	if config.Client != nil {
		client = *config.Client
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &HindsightProvider{local: local, config: config, client: client}, nil
}

func (p *HindsightProvider) Recall(ctx context.Context, q SharedContextQuery) (SharedContextRecall, error) {
	if err := q.Validate(ctx); err != nil {
		return SharedContextRecall{}, err
	}
	if err := ctx.Err(); err != nil {
		return SharedContextRecall{}, err
	}
	// Use a bounded window of recent candidates for external ranking. Apply the
	// caller's limit after rechecking IFC and ranking within each result slice.
	window := q
	if q.Limit > 0 {
		window.Limit = max(q.Limit, 64)
	}
	local, err := p.local.Recall(ctx, window)
	if err != nil {
		return SharedContextRecall{}, err
	}
	var result SharedContextRecall
	for _, brief := range local.PinnedBriefs {
		if q.CanReadBrief(ctx, brief) {
			result.PinnedBriefs = append(result.PinnedBriefs, brief)
		}
	}
	if q.Limit == 0 {
		return result, nil
	}

	var entries, quarantined []SharedContextEntry
	for _, group := range [][]SharedContextEntry{local.Entries, local.UntrustedObservations} {
		for _, entry := range group {
			if !q.CanReadEntry(ctx, entry) {
				continue
			}
			if entry.Kind == SharedContextUntrustedObservation {
				quarantined = append(quarantined, entry)
			} else {
				entries = append(entries, entry)
			}
		}
	}
	rankCtx, cancel := context.WithTimeout(ctx, p.config.RecallTimeout)
	defer cancel()
	if err := p.rank(rankCtx, entries); err != nil {
		return SharedContextRecall{}, err
	}
	if err := p.rank(rankCtx, quarantined); err != nil {
		return SharedContextRecall{}, err
	}
	result.Entries = entries[:min(len(entries), q.Limit)]
	result.UntrustedObservations = quarantined[:min(len(quarantined), q.Limit-len(result.Entries))]
	return result, nil
}

func (p *HindsightProvider) rank(ctx context.Context, entries []SharedContextEntry) error {
	byBank := make(map[string]map[string]int)
	var banks []string
	for i, entry := range entries {
		if entry.Provenance.Confidentiality != rag.ConfidentialityPublic {
			continue
		}
		bank := hindsightBank(entry.ProjectID, entry.Scope, entry.Kind == SharedContextUntrustedObservation)
		if byBank[bank] == nil {
			byBank[bank] = make(map[string]int)
			banks = append(banks, bank)
		}
		id := hindsightDocumentID(entry)
		if _, present := byBank[bank][id]; !present {
			byBank[bank][id] = i
		}
	}
	// Rank only public candidates in a given bank and leave the positions of
	// private records and the relative scope order under local control.
	for _, bank := range banks {
		if err := p.rankBank(ctx, bank, byBank[bank], entries); err != nil {
			return err
		}
	}
	return nil
}

func (p *HindsightProvider) rankBank(ctx context.Context, bank string, positions map[string]int, entries []SharedContextEntry) error {
	if len(positions) < 2 {
		return nil
	}
	request := struct {
		Query     string   `json:"query"`
		Budget    string   `json:"budget"`
		MaxTokens int      `json:"max_tokens"`
		Tags      []string `json:"tags"`
		TagsMatch string   `json:"tags_match"`
	}{
		Query:     "project decisions, work in progress, and lessons from prior runs",
		Budget:    "low",
		MaxTokens: 1024,
		Tags:      []string{hindsightActiveTag},
		TagsMatch: "all_strict",
	}
	var reply struct {
		Results []struct {
			DocumentID string `json:"document_id"`
		} `json:"results"`
	}
	status, err := p.request(ctx, http.MethodPost, bank+"/memories/recall", request, &reply)
	if status == http.StatusNotFound {
		return nil // No public episode has been indexed in this bank yet.
	}
	if err != nil {
		return err
	}
	if reply.Results == nil {
		return fmt.Errorf("%w: recall response lacks results", ErrHindsightUnavailable)
	}
	var ranked []SharedContextEntry
	seen := make(map[int]bool)
	for _, match := range reply.Results {
		if pos, ok := positions[match.DocumentID]; ok && !seen[pos] {
			ranked = append(ranked, entries[pos])
			seen[pos] = true
		}
	}
	orderedPositions := make([]int, 0, len(positions))
	for _, pos := range positions {
		orderedPositions = append(orderedPositions, pos)
	}
	slices.Sort(orderedPositions)
	for _, pos := range orderedPositions {
		if !seen[pos] {
			ranked = append(ranked, entries[pos])
		}
	}
	for i, pos := range orderedPositions {
		entries[pos] = ranked[i]
	}
	return nil
}

func (p *HindsightProvider) Retain(ctx context.Context, w SharedContextWrite) error {
	if err := w.Validate(ctx); err != nil {
		return err
	}
	if err := p.local.Retain(ctx, w); err != nil {
		return err
	}
	if w.Entry == nil || w.Entry.Provenance.Confidentiality != rag.ConfidentialityPublic || w.Entry.ValidTo != nil {
		return nil
	}
	entry := *w.Entry
	entry.ActorID = sharedContextActor(ctx)
	bank := hindsightBank(entry.ProjectID, entry.Scope, entry.Kind == SharedContextUntrustedObservation)
	tags := []string{hindsightActiveTag, hindsightSourceTag(entry.Anchor.SourceURI, entry.Anchor.Revision)}
	for _, input := range entry.DerivedFrom {
		tag := hindsightSourceTag(input.SourceURI, input.Revision)
		if !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	type retainItem struct {
		Content           string   `json:"content"`
		DocumentID        string   `json:"document_id"`
		Tags              []string `json:"tags"`
		ObservationScopes string   `json:"observation_scopes"`
	}
	request := struct {
		Items []retainItem `json:"items"`
		Async bool         `json:"async"`
	}{
		Items: []retainItem{{
			Content: entry.Body, DocumentID: hindsightDocumentID(entry),
			Tags: tags, ObservationScopes: "combined",
		}},
		Async: true,
	}
	var reply struct {
		Success bool `json:"success"`
		Count   int  `json:"items_count"`
	}
	ctx, cancel := context.WithTimeout(ctx, p.config.WriteTimeout)
	defer cancel()
	if _, err := p.request(ctx, http.MethodPost, bank+"/memories", request, &reply); err != nil {
		return err
	}
	if !reply.Success || reply.Count != 1 {
		return fmt.Errorf("%w: retain did not acknowledge the entry", ErrHindsightUnavailable)
	}
	return nil
}

func (p *HindsightProvider) Invalidate(ctx context.Context, event SharedContextInvalidation) error {
	if strings.TrimSpace(event.ProjectID) == "" || strings.TrimSpace(event.SourceURI) == "" || strings.TrimSpace(event.Revision) == "" {
		return errors.New("shared context invalidation requires a project, source URI, and source revision")
	}
	// Commit the transitive cascade locally first. Even a failed or delayed
	// remote update cannot revive an entry through Recall.
	if err := p.local.Invalidate(ctx, event); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, p.config.WriteTimeout)
	defer cancel()
	tag := hindsightSourceTag(event.SourceURI, event.Revision)
	var failures []error
	for _, scope := range []SharedContextScope{SharedContextGlobal, SharedContextPlan, SharedContextWorker, SharedContextChief} {
		for _, quarantine := range []bool{false, true} {
			if err := p.invalidateBank(ctx, hindsightBank(event.ProjectID, scope, quarantine), tag); err != nil {
				failures = append(failures, err)
				if ctx.Err() != nil {
					return errors.Join(failures...)
				}
			}
		}
	}
	return errors.Join(failures...)
}

func (p *HindsightProvider) invalidateBank(ctx context.Context, bank, sourceTag string) error {
	const pageSize = 100
	filters := url.Values{
		"tags":       {hindsightActiveTag, sourceTag},
		"tags_match": {"all_strict"},
		"limit":      {strconv.Itoa(pageSize)},
	}
	// Removing the active tag shrinks the filtered set, so always read its
	// first page. Leave the source tag and stored document intact for audit.
	for {
		var page struct {
			Items []struct {
				ID   string   `json:"id"`
				Tags []string `json:"tags"`
			} `json:"items"`
		}
		status, err := p.request(ctx, http.MethodGet, bank+"/documents?"+filters.Encode(), nil, &page)
		if status == http.StatusNotFound {
			return nil // This bank does not exist.
		}
		if err != nil {
			return err
		}
		if page.Items == nil || len(page.Items) > pageSize {
			return fmt.Errorf("%w: invalid document page", ErrHindsightUnavailable)
		}
		for _, item := range page.Items {
			id, err := hex.DecodeString(item.ID)
			if err != nil || len(id) != sha256.Size || !slices.Contains(item.Tags, sourceTag) || !slices.Contains(item.Tags, hindsightActiveTag) {
				return fmt.Errorf("%w: invalid document for invalidation", ErrHindsightUnavailable)
			}
			patch := struct {
				AddTags    []string `json:"add_tags"`
				RemoveTags []string `json:"remove_tags"`
			}{[]string{hindsightStaleTag}, []string{hindsightActiveTag}}
			var reply struct {
				Success bool `json:"success"`
			}
			status, err := p.request(ctx, http.MethodPatch, bank+"/documents/"+item.ID, patch, &reply)
			if status == http.StatusNotFound {
				continue
			}
			if err != nil {
				return err
			}
			if !reply.Success {
				return fmt.Errorf("%w: document update was not acknowledged", ErrHindsightUnavailable)
			}
		}
		if len(page.Items) < pageSize {
			return nil
		}
	}
}

func hindsightBank(project string, scope SharedContextScope, quarantine bool) string {
	bank := "/v1/default/banks/vrn-" + hindsightHash(project) + "-" + string(scope)
	if quarantine {
		bank += "-untrusted-observations"
	}
	return bank
}

func hindsightSourceTag(uri, revision string) string {
	return "vrn-source-" + hindsightHash([2]string{uri, revision})
}

func hindsightDocumentID(entry SharedContextEntry) string {
	// Ignore the lifecycle fields assigned by the local provider. Include exact
	// content and provenance so the ID cannot alias a different local record.
	entry.Status = ""
	entry.RecordedAt, entry.ValidFrom = time.Time{}, time.Time{}
	entry.ValidTo, entry.SupersededAt, entry.InvalidatedAt = nil, nil, nil
	return hindsightHash(entry)
}

func hindsightHash(value any) string {
	// Call sites use JSON-marshable strings or records with zeroed timestamps.
	data, _ := json.Marshal(value)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (p *HindsightProvider) request(ctx context.Context, method, path string, input, output any) (int, error) {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return 0, fmt.Errorf("%w: encode request", ErrHindsightUnavailable)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.config.BaseURL+path, body)
	if err != nil {
		return 0, fmt.Errorf("%w: build request", ErrHindsightUnavailable)
	}
	req.Header.Set("Accept", "application/json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.config.APIKey)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, errors.Join(ErrHindsightUnavailable, ctx.Err())
		}
		return 0, fmt.Errorf("%w: HTTP request failed", ErrHindsightUnavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("%w: HTTP %d", ErrHindsightUnavailable, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, hindsightBodyLimit+1))
	if err != nil && ctx.Err() != nil {
		return resp.StatusCode, errors.Join(ErrHindsightUnavailable, ctx.Err())
	}
	if err != nil || len(data) > hindsightBodyLimit || json.Unmarshal(data, output) != nil {
		return resp.StatusCode, fmt.Errorf("%w: invalid HTTP response", ErrHindsightUnavailable)
	}
	return resp.StatusCode, nil
}
