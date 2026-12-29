package knowledge

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	hindsightActiveTag = MemoryActiveTag
	hindsightStaleTag  = MemoryStaleTag
)

// ErrHindsightUnavailable identifies an external memory plugin failure.
// On Recall, PluginMemoryProvider degrades fail-open to local ordering.
// For Retain and Invalidate, the local operation has already committed.
var ErrHindsightUnavailable = errors.New("Hindsight unavailable")

// HindsightConfig configures an opt-in connection to the out-of-process
// vrn-plugin-hindsight worker over JSON-RPC 2.0 (capability "memory.index").
// Zero timeouts use 750 ms for recall and 5 s for writes.
type HindsightConfig struct {
	Caller        MemoryPluginCaller
	RecallTimeout time.Duration
	WriteTimeout  time.Duration
	OnDegraded    func(op string, err error)
}

// HindsightProvider adds an external Hindsight search index to a local
// SharedContextProvider through PluginMemoryProvider and the out-of-process
// memory.index RPC contract (ADR-0054 / ADR-0064).
// The local provider owns provenance, access control, lifecycle, and the pinned
// core. Hindsight receives public entries only and ranks locally visible records
// by canonical SHA-256 document ID.
type HindsightProvider struct {
	*PluginMemoryProvider
}

var _ SharedContextProvider = (*HindsightProvider)(nil)

// NewHindsightProvider constructs a HindsightProvider backed by local and an
// out-of-process memory.index plugin RPC caller.
func NewHindsightProvider(local SharedContextProvider, config HindsightConfig) (*HindsightProvider, error) {
	if config.Caller == nil {
		return nil, errors.New("Hindsight requires an out-of-process plugin RPC caller")
	}
	provider, err := NewPluginMemoryProvider(local, config.Caller, PluginMemoryConfig{
		RecallTimeout: config.RecallTimeout,
		WriteTimeout:  config.WriteTimeout,
		OnDegraded:    config.OnDegraded,
	})
	if err != nil {
		return nil, err
	}
	return &HindsightProvider{PluginMemoryProvider: provider}, nil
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
