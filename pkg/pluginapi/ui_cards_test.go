package pluginapi

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func createTestImageFileRef(t *testing.T, name, mime string) *FileRef {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("fake-image-bytes"), 0o600); err != nil {
		t.Fatalf("write temp image: %v", err)
	}
	ref, err := NewFileRef(p, mime)
	if err != nil {
		t.Fatalf("NewFileRef(%s): %v", name, err)
	}
	return &ref
}

func TestValidateUICardAllFiveBlocks(t *testing.T) {
	pngRef := createTestImageFileRef(t, "chart.png", UIImageMIMEPNG)
	webpRef := createTestImageFileRef(t, "preview.webp", UIImageMIMEWebP)

	for _, surface := range []string{UISurfaceEntity, UISurfaceDiff, UISurfaceStream} {
		card := PluginUICard{
			PluginID: "vernier.metrics",
			Surface:  surface,
			Title:    "Performance Snapshot",
			Subtitle: "Measured against main",
			Blocks: []UICardBlock{
				{Type: UIBlockTypeKeyValue, Label: "P95 Latency", Value: "18.4 ms"},
				{Type: UIBlockTypeBadge, Label: "Status", Value: "Passing", Tone: UIBadgeToneSuccess},
				{Type: UIBlockTypeBadge, Value: "Drift Check", Tone: UIBadgeToneWarn},
				{Type: UIBlockTypeText, Label: "Summary", Value: "Line 1\nLine 2 without control chars."},
				{Type: UIBlockTypeImageRef, Label: "Latency distribution", AltText: "Latency PNG", File: pngRef},
				{Type: UIBlockTypeImageRef, AltText: "Preview WebP", File: webpRef},
				{Type: UIBlockTypeActionButton, Label: "Re-run benchmark", ActionID: "bench.rerun", ConfirmRequired: true},
			},
		}
		if err := ValidateUICard(card); err != nil {
			t.Fatalf("surface %q: expected valid card, got error: %v", surface, err)
		}
	}
}

func TestValidateUICardRejectsTooManyBlocks(t *testing.T) {
	blocks := make([]UICardBlock, MaxUICardBlocks+1)
	for i := range blocks {
		blocks[i] = UICardBlock{
			Type:  UIBlockTypeKeyValue,
			Label: "Metric",
			Value: "1",
		}
	}
	card := PluginUICard{
		PluginID: "vernier.metrics",
		Surface:  UISurfaceEntity,
		Title:    "Too many blocks",
		Blocks:   blocks,
	}
	err := ValidateUICard(card)
	if !errors.Is(err, ErrInvalidUICard) {
		t.Fatalf("expected ErrInvalidUICard for %d blocks, got %v", len(blocks), err)
	}
}

func TestValidateUICardRejectsUnknownAndDangerousBlocks(t *testing.T) {
	for _, badType := range []string{"", "html", "iframe", "script", "markdown", "raw_html"} {
		card := PluginUICard{
			PluginID: "vernier.metrics",
			Surface:  UISurfaceDiff,
			Title:    "Untrusted block",
			Blocks: []UICardBlock{
				{Type: badType, Value: "<script>alert(1)</script>"},
			},
		}
		if err := ValidateUICard(card); !errors.Is(err, ErrInvalidUICard) {
			t.Fatalf("block type %q: expected ErrInvalidUICard, got %v", badType, err)
		}
	}
}

func TestValidateUICardRejectsSVGAndInvalidImageRef(t *testing.T) {
	svgRef := createTestImageFileRef(t, "vector.svg", "image/svg+xml")
	jpgRef := createTestImageFileRef(t, "photo.jpg", "image/jpeg")
	mismatchRef := createTestImageFileRef(t, "tricky.svg", UIImageMIMEPNG)

	cases := []struct {
		name string
		file *FileRef
	}{
		{name: "nil file", file: nil},
		{name: "svg mime", file: svgRef},
		{name: "jpeg mime", file: jpgRef},
		{name: "svg extension with png mime", file: mismatchRef},
		{
			name: "invalid relative path",
			file: &FileRef{
				Path:      "relative/img.png",
				SHA256:    strings.Repeat("a", 64),
				SizeBytes: 10,
				MIMEType:  UIImageMIMEPNG,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := PluginUICard{
				PluginID: "vernier.plots",
				Surface:  UISurfaceStream,
				Title:    "Chart",
				Blocks: []UICardBlock{
					{Type: UIBlockTypeImageRef, AltText: "Chart", File: tc.file},
				},
			}
			if err := ValidateUICard(card); !errors.Is(err, ErrInvalidUICard) {
				t.Fatalf("case %q: expected ErrInvalidUICard, got %v", tc.name, err)
			}
		})
	}
}

func TestValidateUICardRejectsInvalidFieldsAndControlChars(t *testing.T) {
	cases := []struct {
		name string
		card PluginUICard
	}{
		{
			name: "invalid surface",
			card: PluginUICard{PluginID: "vernier.ui", Surface: "modal", Title: "Title"},
		},
		{
			name: "nul in title",
			card: PluginUICard{PluginID: "vernier.ui", Surface: UISurfaceEntity, Title: "Bad\x00Title"},
		},
		{
			name: "control char in subtitle",
			card: PluginUICard{PluginID: "vernier.ui", Surface: UISurfaceEntity, Title: "Ok", Subtitle: "ESC\x1b[31m"},
		},
		{
			name: "oversized title",
			card: PluginUICard{PluginID: "vernier.ui", Surface: UISurfaceEntity, Title: strings.Repeat("a", MaxUICardTitleRunes+1)},
		},
		{
			name: "action_button missing action_id",
			card: PluginUICard{
				PluginID: "vernier.ui",
				Surface:  UISurfaceEntity,
				Title:    "Action",
				Blocks:   []UICardBlock{{Type: UIBlockTypeActionButton, Label: "Run"}},
			},
		},
		{
			name: "action_button missing label",
			card: PluginUICard{
				PluginID: "vernier.ui",
				Surface:  UISurfaceEntity,
				Title:    "Action",
				Blocks:   []UICardBlock{{Type: UIBlockTypeActionButton, ActionID: "run.now"}},
			},
		},
		{
			name: "invalid badge tone",
			card: PluginUICard{
				PluginID: "vernier.ui",
				Surface:  UISurfaceEntity,
				Title:    "Badge",
				Blocks:   []UICardBlock{{Type: UIBlockTypeBadge, Value: "Hi", Tone: "rainbow"}},
			},
		},
		{
			name: "nul in text value",
			card: PluginUICard{
				PluginID: "vernier.ui",
				Surface:  UISurfaceEntity,
				Title:    "Text",
				Blocks:   []UICardBlock{{Type: UIBlockTypeText, Value: "hello\x00world"}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateUICard(tc.card); !errors.Is(err, ErrInvalidUICard) {
				t.Fatalf("case %q: expected ErrInvalidUICard, got %v", tc.name, err)
			}
		})
	}
}

func TestParsePluginUICardStrictJSON(t *testing.T) {
	raw := []byte(`{"plugin_id":"vernier.ui","surface":"entity","title":"Card","unknown_field":true}`)
	if _, err := ParsePluginUICard(raw); !errors.Is(err, ErrInvalidUICard) {
		t.Fatalf("expected ErrInvalidUICard for unknown JSON field, got %v", err)
	}
}

func TestValidatePluginCommands(t *testing.T) {
	valid := []PluginCommand{
		{
			ID:              "sync.jira",
			PluginID:        "vernier.jira",
			Label:           "Sync Jira issue",
			Description:     "Fetch latest status from Jira",
			ActionID:        "jira.sync",
			ConfirmRequired: false,
		},
		{
			ID:              "publish.comment",
			PluginID:        "vernier.jira",
			Label:           "Publish Jira comment",
			ActionID:        "jira.publish",
			ConfirmRequired: true,
		},
	}
	if err := ValidatePluginCommands(valid); err != nil {
		t.Fatalf("expected valid commands, got %v", err)
	}

	// Duplicate command ID for same plugin must fail.
	dup := append(append([]PluginCommand(nil), valid...), valid[0])
	if err := ValidatePluginCommands(dup); !errors.Is(err, ErrInvalidUICommand) {
		t.Fatalf("expected ErrInvalidUICommand on duplicate command id, got %v", err)
	}

	// Exceeding MaxUICommands must fail.
	tooMany := make([]PluginCommand, MaxUICommands+1)
	for i := range tooMany {
		tooMany[i] = PluginCommand{
			ID:       "cmd-" + string(rune('a'+i%26)) + "-" + strings.Repeat("x", i%4),
			PluginID: "vernier.jira",
			Label:    "Command",
			ActionID: "action.run",
		}
	}
	if err := ValidatePluginCommands(tooMany); !errors.Is(err, ErrInvalidUICommand) {
		t.Fatalf("expected ErrInvalidUICommand when exceeding %d commands, got %v", MaxUICommands, err)
	}

	// Control characters or missing action_id must fail.
	bad := []PluginCommand{
		{ID: "cmd.1", PluginID: "vernier.jira", Label: "Bad\x00Label", ActionID: "jira.sync"},
	}
	if err := ValidatePluginCommands(bad); !errors.Is(err, ErrInvalidUICommand) {
		t.Fatalf("expected ErrInvalidUICommand on NUL label, got %v", err)
	}
}
