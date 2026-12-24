package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"vernier/internal/desk/orchestration/reports"
)

func isRunnerReplay(args []string) bool {
	return len(args) > 0 && args[0] == "replay"
}

func runRunnerReplay(out io.Writer, args []string) error {
	const usage = "Usage: vrn metrics replay BUNDLE.json"
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errors.New(usage)
	}
	info, err := os.Stat(args[0])
	if err != nil {
		return fmt.Errorf("stat replay bundle: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("replay bundle must be a regular file")
	}
	bundle, err := os.Open(args[0])
	if err != nil {
		return fmt.Errorf("open replay bundle: %w", err)
	}
	defer bundle.Close()
	report, err := reports.ReplayRunnerCalibration(bundle)
	if err != nil {
		return fmt.Errorf("replay bundle: %w", err)
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
