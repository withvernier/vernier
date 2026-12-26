package pluginapi

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// CapabilityUICards exposes declarative Quiet Precision UI cards (ADR-0064 Phase 5.4).
	CapabilityUICards Capability = "ui.cards"
	// CapabilityUICommands exposes declarative ⌘K palette commands (ADR-0064 Phase 5.4).
	CapabilityUICommands Capability = "ui.commands"

	// MethodUIRenderCard is the JSON-RPC method invoked to request a declarative card.
	MethodUIRenderCard = "ui/render_card"
	// MethodUICommandsList is the JSON-RPC method invoked to discover plugin ⌘K commands.
	MethodUICommandsList = "ui/commands_list"

	// MaxUICardBlocks caps the number of declarative blocks allowed in a single card.
	MaxUICardBlocks = 16
	// MaxUICommands caps the number of ⌘K commands a plugin may declare.
	MaxUICommands = 32

	// Closed set of allowed declarative UI block types (no HTML, JS, or iframe).
	UIBlockTypeKeyValue     = "key_value"
	UIBlockTypeBadge        = "badge"
	UIBlockTypeText         = "text"
	UIBlockTypeImageRef     = "image_ref"
	UIBlockTypeActionButton = "action_button"

	// Closed set of allowed host UI surfaces.
	UISurfaceEntity = "entity"
	UISurfaceDiff   = "diff"
	UISurfaceStream = "stream"

	// Closed set of semantic badge tones.
	UIBadgeToneNeutral = "neutral"
	UIBadgeToneInfo    = "info"
	UIBadgeToneSuccess = "success"
	UIBadgeToneWarn    = "warn"
	UIBadgeToneDanger  = "danger"

	// Safe raster image MIME types allowed for image_ref blocks (SVG is explicitly forbidden).
	UIImageMIMEPNG  = "image/png"
	UIImageMIMEWebP = "image/webp"

	// Text and identifier length bounds.
	MaxUICardTitleRunes    = 160
	MaxUICardSubtitleRunes = 320
	MaxUIBlockLabelRunes   = 128
	MaxUIBlockValueRunes   = 4096
	MaxUIBlockAltTextRunes = 256
	MaxUICommandLabelRunes = 128
	MaxUICommandDescRunes  = 320
	MaxUIIdentifierBytes   = 128
)

var (
	// ErrInvalidUICard indicates a PluginUICard schema or safety violation.
	ErrInvalidUICard = errors.New("pluginapi: invalid ui card")
	// ErrInvalidUICommand indicates a PluginCommand schema or safety violation.
	ErrInvalidUICommand = errors.New("pluginapi: invalid ui command")

	uiIdentifierRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
)

// UICardBlock represents one declarative Quiet Precision block inside a PluginUICard.
// Only key_value, badge, text, image_ref, and action_button are permitted.
type UICardBlock struct {
	Type            string   `json:"type"`
	Label           string   `json:"label,omitempty"`
	Value           string   `json:"value,omitempty"`
	Tone            string   `json:"tone,omitempty"`
	ActionID        string   `json:"action_id,omitempty"`
	AltText         string   `json:"alt_text,omitempty"`
	ConfirmRequired bool     `json:"confirm_required,omitempty"`
	File            *FileRef `json:"file,omitempty"`
}

// PluginUICard is the declarative card payload returned by ui/render_card.
type PluginUICard struct {
	PluginID string        `json:"plugin_id"`
	Surface  string        `json:"surface"`
	Title    string        `json:"title"`
	Subtitle string        `json:"subtitle,omitempty"`
	Blocks   []UICardBlock `json:"blocks"`
}

// PluginCommand is a declarative ⌘K command entry returned by ui/commands_list.
type PluginCommand struct {
	ID              string `json:"id"`
	PluginID        string `json:"plugin_id"`
	Label           string `json:"label"`
	Description     string `json:"description,omitempty"`
	ActionID        string `json:"action_id"`
	ConfirmRequired bool   `json:"confirm_required,omitempty"`
}

// ParsePluginUICard strictly decodes and validates a PluginUICard JSON payload.
func ParsePluginUICard(data []byte) (PluginUICard, error) {
	var card PluginUICard
	if err := decodeStrictJSON(data, &card); err != nil {
		return PluginUICard{}, fmt.Errorf("%w: %w", ErrInvalidUICard, err)
	}
	if err := ValidateUICard(card); err != nil {
		return PluginUICard{}, err
	}
	return card, nil
}

// Validate checks structural and security invariants of a PluginUICard.
func (c PluginUICard) Validate() error {
	return ValidateUICard(c)
}

// ValidateUICard strictly validates a declarative PluginUICard.
func ValidateUICard(c PluginUICard) error {
	if !pluginIDRe.MatchString(c.PluginID) {
		return fmt.Errorf("%w: invalid plugin_id %q", ErrInvalidUICard, c.PluginID)
	}
	if !isValidUISurface(c.Surface) {
		return fmt.Errorf("%w: unsupported surface %q", ErrInvalidUICard, c.Surface)
	}
	if err := validateUISingleLineText("title", c.Title, MaxUICardTitleRunes, true); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidUICard, err)
	}
	if err := validateUISingleLineText("subtitle", c.Subtitle, MaxUICardSubtitleRunes, false); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidUICard, err)
	}
	if len(c.Blocks) > MaxUICardBlocks {
		return fmt.Errorf("%w: blocks count %d exceeds max %d", ErrInvalidUICard, len(c.Blocks), MaxUICardBlocks)
	}
	for i, block := range c.Blocks {
		if err := validateUICardBlock(block); err != nil {
			return fmt.Errorf("%w: blocks[%d]: %w", ErrInvalidUICard, i, err)
		}
	}
	return nil
}

// ValidatePluginCommands strictly validates a list of declarative ⌘K PluginCommands.
func ValidatePluginCommands(cmds []PluginCommand) error {
	if len(cmds) > MaxUICommands {
		return fmt.Errorf("%w: commands count %d exceeds max %d", ErrInvalidUICommand, len(cmds), MaxUICommands)
	}
	seen := make(map[string]struct{}, len(cmds))
	for i, cmd := range cmds {
		if err := validatePluginCommand(cmd); err != nil {
			return fmt.Errorf("%w: commands[%d]: %w", ErrInvalidUICommand, i, err)
		}
		key := cmd.PluginID + "\x00" + cmd.ID
		if _, exists := seen[key]; exists {
			return fmt.Errorf("%w: duplicate command id %q for plugin %q", ErrInvalidUICommand, cmd.ID, cmd.PluginID)
		}
		seen[key] = struct{}{}
	}
	return nil
}

func validatePluginCommand(cmd PluginCommand) error {
	if !isValidUIIdentifier(cmd.ID) {
		return fmt.Errorf("invalid command id %q", cmd.ID)
	}
	if !pluginIDRe.MatchString(cmd.PluginID) {
		return fmt.Errorf("invalid plugin_id %q", cmd.PluginID)
	}
	if err := validateUISingleLineText("label", cmd.Label, MaxUICommandLabelRunes, true); err != nil {
		return err
	}
	if err := validateUISingleLineText("description", cmd.Description, MaxUICommandDescRunes, false); err != nil {
		return err
	}
	if !isValidUIIdentifier(cmd.ActionID) {
		return fmt.Errorf("invalid action_id %q", cmd.ActionID)
	}
	return nil
}

func validateUICardBlock(b UICardBlock) error {
	switch b.Type {
	case UIBlockTypeKeyValue:
		return validateKeyValueBlock(b)
	case UIBlockTypeBadge:
		return validateBadgeBlock(b)
	case UIBlockTypeText:
		return validateTextBlock(b)
	case UIBlockTypeImageRef:
		return validateImageRefBlock(b)
	case UIBlockTypeActionButton:
		return validateActionButtonBlock(b)
	default:
		return fmt.Errorf("unsupported block type %q", b.Type)
	}
}

func validateKeyValueBlock(b UICardBlock) error {
	if err := validateUISingleLineText("label", b.Label, MaxUIBlockLabelRunes, true); err != nil {
		return err
	}
	if err := validateUISingleLineText("value", b.Value, MaxUIBlockValueRunes, true); err != nil {
		return err
	}
	if b.Tone != "" || b.ActionID != "" || b.AltText != "" || b.ConfirmRequired || b.File != nil {
		return errors.New("key_value block contains disallowed fields")
	}
	return nil
}

func validateBadgeBlock(b UICardBlock) error {
	if strings.TrimSpace(b.Label) == "" && strings.TrimSpace(b.Value) == "" {
		return errors.New("badge block requires non-empty label or value")
	}
	if err := validateUISingleLineText("label", b.Label, MaxUIBlockLabelRunes, false); err != nil {
		return err
	}
	if err := validateUISingleLineText("value", b.Value, MaxUIBlockLabelRunes, false); err != nil {
		return err
	}
	if b.Tone != "" && !isValidUIBadgeTone(b.Tone) {
		return fmt.Errorf("unsupported badge tone %q", b.Tone)
	}
	if b.ActionID != "" || b.AltText != "" || b.ConfirmRequired || b.File != nil {
		return errors.New("badge block contains disallowed fields")
	}
	return nil
}

func validateTextBlock(b UICardBlock) error {
	if err := validateUISingleLineText("label", b.Label, MaxUIBlockLabelRunes, false); err != nil {
		return err
	}
	if err := validateUIMultiLineText("value", b.Value, MaxUIBlockValueRunes, true); err != nil {
		return err
	}
	if b.Tone != "" || b.ActionID != "" || b.AltText != "" || b.ConfirmRequired || b.File != nil {
		return errors.New("text block contains disallowed fields")
	}
	return nil
}

func validateImageRefBlock(b UICardBlock) error {
	if b.File == nil {
		return errors.New("image_ref block requires file ref")
	}
	if err := b.File.Validate(); err != nil {
		return fmt.Errorf("invalid image_ref file: %w", err)
	}
	mime := strings.ToLower(strings.TrimSpace(b.File.MIMEType))
	if mime != UIImageMIMEPNG && mime != UIImageMIMEWebP {
		return fmt.Errorf("image_ref mime_type %q is not allowed (only %s and %s)", b.File.MIMEType, UIImageMIMEPNG, UIImageMIMEWebP)
	}
	if b.File.Extension != "" && b.File.Extension != ".png" && b.File.Extension != ".webp" {
		return fmt.Errorf("image_ref extension %q is not allowed", b.File.Extension)
	}
	if err := validateUISingleLineText("label", b.Label, MaxUIBlockLabelRunes, false); err != nil {
		return err
	}
	if err := validateUISingleLineText("alt_text", b.AltText, MaxUIBlockAltTextRunes, false); err != nil {
		return err
	}
	if b.Value != "" || b.Tone != "" || b.ActionID != "" || b.ConfirmRequired {
		return errors.New("image_ref block contains disallowed fields")
	}
	return nil
}

func validateActionButtonBlock(b UICardBlock) error {
	if err := validateUISingleLineText("label", b.Label, MaxUIBlockLabelRunes, true); err != nil {
		return err
	}
	if !isValidUIIdentifier(b.ActionID) {
		return fmt.Errorf("action_button requires valid action_id, got %q", b.ActionID)
	}
	if b.Tone != "" && !isValidUIBadgeTone(b.Tone) {
		return fmt.Errorf("unsupported action_button tone %q", b.Tone)
	}
	if b.Value != "" || b.AltText != "" || b.File != nil {
		return errors.New("action_button block contains disallowed fields")
	}
	return nil
}

func isValidUISurface(s string) bool {
	switch s {
	case UISurfaceEntity, UISurfaceDiff, UISurfaceStream:
		return true
	default:
		return false
	}
}

func isValidUIBadgeTone(t string) bool {
	switch t {
	case UIBadgeToneNeutral, UIBadgeToneInfo, UIBadgeToneSuccess, UIBadgeToneWarn, UIBadgeToneDanger:
		return true
	default:
		return false
	}
}

func isValidUIIdentifier(id string) bool {
	return len(id) > 0 && len(id) <= MaxUIIdentifierBytes && uiIdentifierRe.MatchString(id)
}

func validateUISingleLineText(field, value string, maxRunes int, required bool) error {
	if value == "" {
		if required {
			return fmt.Errorf("%s is required", field)
		}
		return nil
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s must be valid UTF-8", field)
	}
	if required && strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s must not be blank", field)
	}
	if utf8.RuneCountInString(value) > maxRunes {
		return fmt.Errorf("%s exceeds max length %d", field, maxRunes)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s contains forbidden control character U+%04X", field, r)
		}
	}
	return nil
}

func validateUIMultiLineText(field, value string, maxRunes int, required bool) error {
	if value == "" {
		if required {
			return fmt.Errorf("%s is required", field)
		}
		return nil
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s must be valid UTF-8", field)
	}
	if required && strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s must not be blank", field)
	}
	if utf8.RuneCountInString(value) > maxRunes {
		return fmt.Errorf("%s exceeds max length %d", field, maxRunes)
	}
	for _, r := range value {
		if r == '\n' {
			continue
		}
		if unicode.IsControl(r) {
			return fmt.Errorf("%s contains forbidden control character U+%04X", field, r)
		}
	}
	return nil
}
