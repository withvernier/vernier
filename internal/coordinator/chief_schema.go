package coordinator

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
)

const chiefTurnOutputSchemaURI = "https://json-schema.org/draft/2020-12/schema"

var (
	chiefTurnSchemaOnce     sync.Once
	chiefTurnSchemaResolved *jsonschema.Resolved
	chiefTurnSchemaInitErr  error
)

// ChiefTurnOutputSchema returns the JSON Schema (Draft 2020-12) describing
// the vrn-actions ChiefTurnOutput payload.
func ChiefTurnOutputSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Schema:               chiefTurnOutputSchemaURI,
		Title:                "ChiefTurnOutput",
		Type:                 "object",
		AdditionalProperties: disallowAdditionalProps(),
		Required:             []string{"turn_summary", "action_cards"},
		Properties: map[string]*jsonschema.Schema{
			"turn_summary": nonEmptyStringSchema(0),
			"silent":       {Type: "boolean"},
			"action_cards": {
				Types:    []string{"array", "null"},
				MaxItems: jsonschema.Ptr(MaxChiefCardsPerTurn),
				Items:    chiefActionCardSchema(),
			},
			"journal_note": chiefJournalNoteSchema(),
		},
	}
}

func chiefActionCardSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:                 "object",
		AdditionalProperties: disallowAdditionalProps(),
		If: &jsonschema.Schema{Properties: map[string]*jsonschema.Schema{
			"kind": {Const: jsonschema.Ptr[any](CardKindHarnessImprovement)},
		}},
		Then: &jsonschema.Schema{Properties: map[string]*jsonschema.Schema{
			"proposed_action": harnessPayloadSchema(),
		}},
		AllOf: []*jsonschema.Schema{
			{
				If: &jsonschema.Schema{Properties: map[string]*jsonschema.Schema{
					"kind": {Const: jsonschema.Ptr[any](CardKindGateDecision)},
				}},
				Then: &jsonschema.Schema{Properties: map[string]*jsonschema.Schema{
					"proposed_action": gateDecisionPayloadSchema(),
				}},
			},
		},
		Required: []string{"kind", "priority", "risk_level", "dedupe_key", "title"},
		Properties: map[string]*jsonschema.Schema{
			"kind": {Type: "string", Enum: chiefKindEnum(false)},
			"priority": {
				Type:    "integer",
				Minimum: jsonschema.Ptr(float64(PriorityP0)),
				Maximum: jsonschema.Ptr(float64(PriorityP3)),
			},
			"risk_level": {
				Type: "string",
				Enum: []any{RiskLow, RiskMedium, RiskHigh},
			},
			"dedupe_key":   nonEmptyStringSchema(0),
			"state_digest": {Type: "string"},
			"task_key":     {Type: "string"},
			"part_key":     {Type: "string"},
			"title":        nonEmptyStringSchema(MaxChiefCardTitleBytes),
			"summary":      {Type: "string"},
			"rationale": {
				OneOf: []*jsonschema.Schema{
					{Type: "null"},
					{Type: "string"},
					{Type: "array", Items: &jsonschema.Schema{Type: "string"}},
				},
			},
			"proposed_action": {Type: "object"},
			"foil":            {Type: "string"},
			"expires_in_seconds": {
				Type:    "integer",
				Minimum: jsonschema.Ptr(0.0),
			},
		},
	}
}

func chiefJournalNoteSchema() *jsonschema.Schema {
	maxNoteLen := jsonschema.Ptr(MaxChiefJournalNoteRunes)
	return &jsonschema.Schema{
		OneOf: []*jsonschema.Schema{
			{Type: "null"},
			{Type: "string", MaxLength: maxNoteLen},
			{
				Type:                 "object",
				AdditionalProperties: disallowAdditionalProps(),
				Properties: map[string]*jsonschema.Schema{
					"title":         {Type: "string"},
					"body_markdown": {Type: "string", MaxLength: maxNoteLen},
					"body":          {Type: "string", MaxLength: maxNoteLen},
					"text":          {Type: "string", MaxLength: maxNoteLen},
					"refs": {
						Types: []string{"array", "null"},
						Items: &jsonschema.Schema{Type: "string"},
					},
					"pinned": {Type: "boolean"},
				},
			},
		},
	}
}

func disallowAdditionalProps() *jsonschema.Schema {
	return &jsonschema.Schema{Not: &jsonschema.Schema{}}
}

func nonEmptyStringSchema(maxLen int) *jsonschema.Schema {
	s := &jsonschema.Schema{
		Type:      "string",
		MinLength: jsonschema.Ptr(1),
		Pattern:   `\S`,
	}
	if maxLen > 0 {
		s.MaxLength = jsonschema.Ptr(maxLen)
	}
	return s
}

func compiledChiefTurnOutputSchema() (*jsonschema.Resolved, error) {
	chiefTurnSchemaOnce.Do(func() {
		chiefTurnSchemaResolved, chiefTurnSchemaInitErr = ChiefTurnOutputSchema().Resolve(nil)
	})
	return chiefTurnSchemaResolved, chiefTurnSchemaInitErr
}

// ValidateChiefTurnOutputJSON validates a raw vrn-actions JSON payload against
// the compiled ChiefTurnOutput JSON Schema.
func ValidateChiefTurnOutputJSON(payload []byte) error {
	_, err := ValidateAndNormalizeChiefTurnOutputJSON(payload)
	return err
}

// ValidateAndNormalizeChiefTurnOutputJSON validates a raw vrn-actions JSON payload
// against ChiefTurnOutputSchema and normalizes string card rationale values into
// single-element string slices (or empty slices when blank).
func ValidateAndNormalizeChiefTurnOutputJSON(payload []byte) ([]byte, error) {
	resolved, err := compiledChiefTurnOutputSchema()
	if err != nil {
		return nil, fmt.Errorf("chief vrn-actions schema init: %w", err)
	}
	var doc any
	if err := decodeActionsJSON(payload, &doc, false); err != nil {
		return nil, err
	}
	if err := resolved.Validate(doc); err != nil {
		// Report missing fields before the validator's first error, which may be an unrelated extra property.
		for i, raw := range chiefActionCards(doc) {
			card, ok := raw.(map[string]any)
			if !ok {
				break
			}
			for _, key := range resolved.Schema().Properties["action_cards"].Items.Required {
				if _, present := card[key]; !present {
					return nil, fmt.Errorf("invalid vrn-actions schema: action_cards[%d].%s is required", i, key)
				}
			}
		}
		return nil, fmt.Errorf("invalid vrn-actions schema: %w", err)
	}
	if !hasStringActionCardRationale(doc) {
		return payload, nil
	}
	var normDoc any
	if err := decodeActionsJSON(payload, &normDoc, true); err != nil {
		return nil, err
	}
	normalizeChiefActionCardRationales(normDoc)
	normalized, err := json.Marshal(normDoc)
	if err != nil {
		return nil, fmt.Errorf("normalize vrn-actions JSON: %w", err)
	}
	return normalized, nil
}

func decodeActionsJSON(payload []byte, dst any, useNumber bool) error {
	if err := decodeOutputJSON(payload, dst, useNumber); err != nil {
		if err == errTrailingOutput {
			return errors.New("invalid vrn-actions JSON: trailing data")
		}
		return fmt.Errorf("invalid vrn-actions JSON: %w", err)
	}
	return nil
}

func chiefActionCards(doc any) []any {
	root, _ := doc.(map[string]any)
	cards, _ := root["action_cards"].([]any)
	return cards
}

func hasStringActionCardRationale(doc any) bool {
	for _, item := range chiefActionCards(doc) {
		card, _ := item.(map[string]any)
		if _, ok := card["rationale"].(string); ok {
			return true
		}
	}
	return false
}

func normalizeChiefActionCardRationales(doc any) {
	for _, item := range chiefActionCards(doc) {
		card, _ := item.(map[string]any)
		s, ok := card["rationale"].(string)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			card["rationale"] = []string{}
		} else {
			card["rationale"] = []string{trimmed}
		}
	}
}
