package knowledge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"

	"vernier/internal/security"
)

const SignalV1Schema = "signal.v1"

type SignalV1Op string

const (
	SignalV1Observe  SignalV1Op = "observe"
	SignalV1Withdraw SignalV1Op = "withdraw"
)

type SignalV1Author struct {
	Label string `json:"label"`
	Kind  string `json:"kind,omitempty"`
}

// SignalV1 contains sender-controlled fields. Revision and Replaces are opaque
// identifiers. An empty Replaces expects an item with no history.
type SignalV1 struct {
	Schema   string         `json:"schema"`
	Op       SignalV1Op     `json:"op"`
	Item     string         `json:"item"`
	Revision string         `json:"revision"`
	Replaces string         `json:"replaces"`
	Thread   string         `json:"thread,omitempty"`
	Title    string         `json:"title,omitempty"`
	Text     string         `json:"text,omitempty"`
	Author   SignalV1Author `json:"author,omitzero"`
	Path     string         `json:"path,omitempty"`
}

type ConnectionState string

const (
	ConnectionEnabled ConnectionState = "enabled"
	ConnectionPaused  ConnectionState = "paused"
	ConnectionRevoked ConnectionState = "revoked"
)

type ConnectionMode string

const (
	ConnectionSnapshot ConnectionMode = "snapshot"
	ConnectionWatch    ConnectionMode = "watch"
)

// Connection is the authenticated, server-supplied binding for a delivery.
type Connection struct {
	Project                string
	ID                     string
	State                  ConnectionState
	Mode                   ConnectionMode
	DefaultConfidentiality string
	OriginHost             string
}

type DeliveredBy string

const (
	DeliveredByBoundConnection DeliveredBy = "bound_connection"
	DeliveredByAssistantRelay  DeliveredBy = "assistant_relay"
)

// ParseSignalV1 validates a single JSON envelope and normalizes its author kind.
func ParseSignalV1(body []byte, connection Connection) (SignalV1, error) {
	if !utf8.Valid(body) || !json.Valid(body) {
		return SignalV1{}, errors.New("signal v1: expected one UTF-8 JSON object")
	}
	if err := checkSignalV1Fields(body, false); err != nil {
		return SignalV1{}, err
	}
	var signal SignalV1
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&signal); err != nil {
		return SignalV1{}, fmt.Errorf("signal v1: %w", err)
	}
	if err := signal.validate(); err != nil {
		return SignalV1{}, err
	}
	if _, err := connection.ResolveSignalV1Path(signal.Path); err != nil {
		return SignalV1{}, err
	}
	if signal.Author.Label != "" && signal.Author.Kind == "" {
		signal.Author.Kind = "unknown"
	}
	return signal, nil
}

// Check the restrictions the standard struct decoder does not enforce.
func checkSignalV1Fields(body []byte, author bool) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	if token, _ := dec.Token(); token != json.Delim('{') {
		return errors.New("signal v1: expected an object")
	}
	seen := make(map[string]bool)
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		field := token.(string)
		if !signalV1FieldAllowed(field, author) {
			return fmt.Errorf("signal v1: unknown field %q", field)
		}
		if seen[field] {
			return fmt.Errorf("signal v1: duplicate field %q", field)
		}
		seen[field] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
		if bytes.Equal(value, []byte("null")) {
			return fmt.Errorf("signal v1: field %q cannot be null", field)
		}
		if field == "label" && bytes.Equal(value, []byte(`""`)) {
			return errors.New("signal v1: author label is required")
		}
		if field == "author" {
			if err := checkSignalV1Fields(value, true); err != nil {
				return err
			}
		}
	}
	if author && !seen["label"] {
		return errors.New("signal v1: author label is required")
	}
	if !author && !seen["replaces"] {
		return errors.New("signal v1: replaces is required")
	}
	return nil
}

func signalV1FieldAllowed(field string, author bool) bool {
	if author {
		return field == "label" || field == "kind"
	}
	switch field {
	case "schema", "op", "item", "revision", "replaces", "thread", "title", "text", "author", "path":
		return true
	}
	return false
}

func (s SignalV1) validate() error {
	if s.Schema != SignalV1Schema || (s.Op != SignalV1Observe && s.Op != SignalV1Withdraw) {
		return errors.New("signal v1: unsupported schema or operation")
	}
	if strings.TrimSpace(s.Item) == "" || strings.TrimSpace(s.Revision) == "" || s.Revision == s.Replaces {
		return errors.New("signal v1: invalid item or revision")
	}
	for _, field := range []string{s.Item, s.Revision, s.Replaces, s.Thread} {
		if field != "" && (strings.TrimSpace(field) == "" || strings.ContainsFunc(field, unicode.IsControl)) {
			return errors.New("signal v1: invalid identifier")
		}
	}
	for _, field := range []struct {
		name, value string
		limit       int
	}{
		{"title", s.Title, 180},
		{"text", s.Text, 4000},
		{"author.label", s.Author.Label, 0},
	} {
		if s.Op == SignalV1Withdraw && field.value == "" {
			continue
		}
		if strings.TrimSpace(field.value) == "" || (field.limit > 0 && utf8.RuneCountInString(field.value) > field.limit) {
			return fmt.Errorf("signal v1: invalid %s length", field.name)
		}
	}
	switch s.Author.Kind {
	case "", "unknown", "human", "external_ai":
	default:
		return errors.New("signal v1: unsupported author kind")
	}
	if s.Author.Kind != "" && s.Author.Label == "" {
		return errors.New("signal v1: author label is required")
	}
	for _, value := range []string{s.Title, s.Text, s.Author.Label, s.Item, s.Revision, s.Replaces, s.Thread, s.Path} {
		if strings.ContainsRune(value, 0) || signalV1HasHTML(value) {
			return errors.New("signal v1: content must be plain text")
		}
	}
	return nil
}

func signalV1HasHTML(value string) bool {
	if !strings.ContainsRune(value, '<') {
		return false
	}
	tokens := html.NewTokenizer(strings.NewReader(value))
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return false
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken, html.CommentToken, html.DoctypeToken:
			return true
		}
	}
}

// ResolveSignalV1Path resolves an optional path against a server-configured
// HTTPS origin. It performs no network access.
func (c Connection) ResolveSignalV1Path(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	origin := c.OriginHost
	if !strings.Contains(origin, "://") {
		origin = "https://" + origin
	}
	base, err := url.Parse(origin)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil ||
		(base.EscapedPath() != "" && base.EscapedPath() != "/") || strings.ContainsAny(origin, "?#\\") ||
		strings.HasSuffix(base.Host, ":") {
		return "", errors.New("signal v1: connection origin must be an HTTPS host")
	}
	if port := base.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", errors.New("signal v1: invalid connection origin port")
		}
	}
	ref, err := url.Parse(path)
	if err != nil || ref.IsAbs() || ref.Host != "" || strings.HasPrefix(ref.Path, "//") ||
		strings.HasPrefix(path, "//") || strings.ContainsAny(path, "?#") ||
		strings.ContainsRune(ref.Path, '\\') || strings.ContainsFunc(ref.Path, unicode.IsControl) {
		return "", errors.New("signal v1: expected a relative origin path")
	}
	return base.ResolveReference(ref).String(), nil
}

type SignalV1Status string

const (
	SignalV1Accepted           SignalV1Status = "accepted"
	SignalV1Duplicate          SignalV1Status = "duplicate"
	SignalV1KeyConflict        SignalV1Status = "key_conflict"
	SignalV1RevisionConflict   SignalV1Status = "revision_conflict"
	SignalV1ThreadConflict     SignalV1Status = "thread_conflict"
	SignalV1InvalidRevision    SignalV1Status = "invalid_revision"
	SignalV1WithdrawalRecorded SignalV1Status = "withdrawal_recorded"
	SignalV1Withdrawn          SignalV1Status = "withdrawn"
	SignalV1Paused             SignalV1Status = "paused"
)

type SignalV1ItemKey struct {
	Project    string
	Connection string
	Item       string
}

const SignalV1StaleInput = ClaimStateStaleInput

// SignalV1Event identifies the old input for downstream invalidation.
type SignalV1Event struct {
	Kind            string
	Input           SignalV1ItemKey
	Revision        string
	NewRevision     string
	Op              SignalV1Op
	Confidentiality string
}

type SignalV1Receipt struct {
	Status SignalV1Status
	Head   string
	Event  *SignalV1Event
}

// SignalV1Revision preserves the normalized envelope and server-assigned
// provenance at acceptance time.
type SignalV1Revision struct {
	Envelope        SignalV1
	DeliveredBy     DeliveredBy
	Integrity       security.TrustLevel
	Confidentiality string
}

// SignalV1Ledger is an in-memory receipt state machine. Its zero value is ready
// for use. A caller supplies the authorized binding for each delivery.
type SignalV1Ledger struct {
	mu    sync.Mutex
	items map[SignalV1ItemKey]*signalV1Item
}

type signalV1Item struct {
	head      string
	thread    string
	revisions map[string]SignalV1Revision
}

// Revision returns a copy of a stored revision, including superseded revisions
// and withdrawal tombstones, within the caller's authorized item scope.
func (l *SignalV1Ledger) Revision(key SignalV1ItemKey, revision string) (SignalV1Revision, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	item := l.items[key]
	if item == nil {
		return SignalV1Revision{}, false
	}
	entry, ok := item.revisions[revision]
	return entry, ok
}

// Receive applies an envelope atomically. Invalid envelopes receive a protocol
// status. Invalid server configuration is returned as an error.
func (l *SignalV1Ledger) Receive(connection Connection, deliveredBy DeliveredBy, body []byte) (SignalV1Receipt, error) {
	switch connection.State {
	case ConnectionPaused, ConnectionRevoked:
		return SignalV1Receipt{Status: SignalV1Paused}, nil
	case ConnectionEnabled:
	default:
		return SignalV1Receipt{}, errors.New("signal v1: invalid connection state")
	}
	if strings.TrimSpace(connection.Project) == "" || strings.TrimSpace(connection.ID) == "" {
		return SignalV1Receipt{}, errors.New("signal v1: connection binding is required")
	}
	if connection.Mode != ConnectionSnapshot && connection.Mode != ConnectionWatch {
		return SignalV1Receipt{}, errors.New("signal v1: invalid connection mode")
	}
	if deliveredBy != DeliveredByBoundConnection && deliveredBy != DeliveredByAssistantRelay {
		return SignalV1Receipt{}, errors.New("signal v1: invalid delivery source")
	}
	if connection.DefaultConfidentiality == "" {
		connection.DefaultConfidentiality = "private"
	}
	if connection.DefaultConfidentiality != "private" && connection.DefaultConfidentiality != "public" {
		return SignalV1Receipt{}, errors.New("signal v1: invalid connection confidentiality")
	}
	signal, err := ParseSignalV1(body, connection)
	if err != nil {
		return SignalV1Receipt{Status: SignalV1InvalidRevision}, nil
	}
	key := SignalV1ItemKey{Project: connection.Project, Connection: connection.ID, Item: signal.Item}
	return l.receive(key, SignalV1Revision{
		Envelope: signal, DeliveredBy: deliveredBy, Integrity: security.TrustUntrustedExternal,
		Confidentiality: connection.DefaultConfidentiality,
	}), nil
}

func (l *SignalV1Ledger) receive(key SignalV1ItemKey, revision SignalV1Revision) SignalV1Receipt {
	l.mu.Lock()
	defer l.mu.Unlock()

	signal := revision.Envelope
	item := l.items[key]
	if item == nil {
		item = &signalV1Item{thread: signal.Thread, revisions: make(map[string]SignalV1Revision)}
	}
	old := item.revisions[item.head]
	prior, exists := item.revisions[signal.Revision]
	receipt := SignalV1Receipt{Head: item.head}
	switch {
	case exists && prior.Envelope == signal:
		receipt.Status = SignalV1Duplicate
	case exists:
		receipt.Status = SignalV1KeyConflict
	case old.Envelope.Op == SignalV1Withdraw:
		receipt.Status = SignalV1Withdrawn
	case signal.Replaces != item.head:
		receipt.Status = SignalV1RevisionConflict
	case signal.Thread != "" && signal.Thread != item.thread:
		receipt.Status = SignalV1ThreadConflict
	}
	if receipt.Status != "" {
		return receipt
	}

	receipt.Status = SignalV1Accepted
	if signal.Op == SignalV1Withdraw {
		receipt.Status = SignalV1WithdrawalRecorded
	}
	if item.head != "" {
		confidentiality := revision.Confidentiality
		if old.Confidentiality == "private" {
			confidentiality = "private"
		}
		receipt.Event = &SignalV1Event{
			Kind: SignalV1StaleInput, Input: key, Revision: item.head, NewRevision: signal.Revision,
			Op: signal.Op, Confidentiality: confidentiality,
		}
	}
	receipt.Head = signal.Revision
	item.head = signal.Revision
	item.revisions[signal.Revision] = revision
	if l.items == nil {
		l.items = make(map[SignalV1ItemKey]*signalV1Item)
	}
	l.items[key] = item
	return receipt
}
