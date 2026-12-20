package codecheck

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"vernier/internal/security"
)

type AuditOptions struct {
	Dir      string
	WarnOnly bool
	Paths    []string
}

func RunAudit(ctx context.Context, opts AuditOptions, out io.Writer) error {
	targetDir := strings.TrimSpace(opts.Dir)
	if targetDir == "" {
		targetDir = "."
	}

	report, err := security.AuditPath(ctx, targetDir, opts.Paths...)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return err
	}
	if report.HighCount > 0 && !opts.WarnOnly {
		return fmt.Errorf("аудит безопасности обнаружил критичные находки: high=%d medium=%d", report.HighCount, report.MediumCount)
	}
	return nil
}
