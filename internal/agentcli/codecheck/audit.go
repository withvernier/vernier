package codecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"vernier/internal/agentcli/deskclient"

	"vernier/internal/security"
)

func AuditCommand(ctx context.Context, args []string, out io.Writer) error {
	f := deskclient.Flags("audit")
	dir := f.String("dir", ".", "")
	warnOnly := f.Bool("warn-only", false, "")
	if err := f.Parse(args); err != nil {
		return errors.New("использование: vrn-agent audit [-dir DIR] [-warn-only] [path...]")
	}

	targetDir := strings.TrimSpace(*dir)
	if targetDir == "" {
		targetDir = "."
	}

	report, err := security.AuditPath(ctx, targetDir, f.Args()...)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return err
	}
	if report.HighCount > 0 && !*warnOnly {
		return fmt.Errorf("аудит безопасности обнаружил критичные находки: high=%d medium=%d", report.HighCount, report.MediumCount)
	}
	return nil
}
