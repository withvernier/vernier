package eval

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	bunTestFile   = regexp.MustCompile(`\.(test|spec)\.(?:[jt]sx?|[cm]js)$`)
	junitTestFile = regexp.MustCompile(`(?:^|/)(?:test|tests|integrationTest)/|(?:Test|Tests|IT)\.(?:java|kt|scala)$|(?:^|/)test_[^/]+\.py$|_test\.py$`)
)

func (req RegressionRequest) fileTarget() (string, string, error) {
	file := strings.TrimPrefix(req.Package, "./")
	name := strings.TrimSpace(req.Test)
	if !fs.ValidPath(file) || strings.ContainsAny(file, "\\\n\r\x00") || name == "" || strings.ContainsAny(name, "\r\n\x00") || len(name)+len(file) > 1024 {
		return "", "", errors.New("eval: invalid regression file or test name")
	}
	switch req.Runner {
	case "bun":
		if req.Command == "" && bunTestFile.MatchString(file) {
			return file, name, nil
		}
	case "junit":
		class, method, ok := strings.Cut(name, "#")
		if strings.TrimSpace(req.Command) != "" && ok && class != "" && method != "" && junitTestFile.MatchString(file) {
			return file, name, nil
		}
	}
	return "", "", fmt.Errorf("eval: invalid runner, test file or selector for %q", req.Runner)
}

// Overlay exactly the selected test, leaving all other BASE sources untouched.
func (req RegressionRequest) prepareFile(head, base, _, file, name string) ([]string, string, regressionOverlay, error) {
	var overlay regressionOverlay
	for _, dir := range []string{head, base} {
		for part := file; part != "."; part = filepath.Dir(part) {
			info, err := os.Lstat(filepath.Join(dir, part))
			if errors.Is(err, fs.ErrNotExist) && dir == base {
				continue
			}
			if err != nil || info.Mode()&fs.ModeSymlink != 0 || part == file && !info.Mode().IsRegular() {
				return nil, "", overlay, fmt.Errorf("eval: invalid regression path %q", part)
			}
		}
	}
	data, err := os.ReadFile(filepath.Join(head, file))
	if err != nil {
		return nil, "", overlay, err
	}
	if req.Runner == "bun" && bytes.Contains(data, []byte(".failing(")) {
		return nil, "", overlay, errors.New("eval: expected failures cannot demonstrate a fix")
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	fingerprint := computeTestFingerprint(req.Runner+"\x00"+req.Command+"\x00"+file, name, []testFileDigest{{Path: file, SHA256: hash}})
	if !overlayFileMatches(base, file, hash) {
		dst := filepath.Join(base, file)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return nil, "", overlay, err
		}
		if err := os.WriteFile(dst, data, 0600); err != nil {
			return nil, "", overlay, err
		}
		overlay = regressionOverlay{applied: true, expected: map[string]string{file: hash}}
	}
	return []string{file}, fingerprint, overlay, nil
}

func (req RegressionRequest) runJUnit(ctx, parent context.Context, dir string, env []string, file, name, _ string) (RegressionRunResult, error) {
	tmp, err := os.MkdirTemp("", "vrn-junit-*")
	if err != nil {
		return RegressionRunResult{}, err
	}
	defer os.RemoveAll(tmp)
	xmlPath := filepath.Join(tmp, "result.xml")
	env = append(env, "VRN_TEST_FILE="+file, "VRN_TEST_NAME="+name, "VRN_JUNIT_XML="+xmlPath)
	execCommand := req.Command
	recordedCommand := req.Command
	if req.Runner == "bun" {
		pattern := "^" + regexp.QuoteMeta(name) + "$"
		env = append(env, "VRN_TEST_PATTERN="+pattern)
		execCommand = `bun test "./$VRN_TEST_FILE" -t "$VRN_TEST_PATTERN" --reporter=junit --reporter-outfile "$VRN_JUNIT_XML"`
		recordedCommand = "bun test " + shellSingleQuote("./"+file) + " -t " + shellSingleQuote(pattern) + " --reporter=junit"
	}
	check := runSingleCommand(ctx, dir, env, execCommand)
	if parent.Err() != nil {
		return RegressionRunResult{}, parent.Err()
	}
	r := RegressionRunResult{Outcome: OutcomeSetupFailed}
	if ctx.Err() != nil || check.FailureKind == FailureTimeout {
		r.Outcome = OutcomeTimeout
	} else if info, err := os.Lstat(xmlPath); err == nil && info.Mode().IsRegular() && info.Size() <= maxGoTestJSONBytes {
		if raw, err := os.ReadFile(xmlPath); err == nil {
			r = parseJUnitRegression(raw, req.Runner, file, name, check.ExitCode)
		}
	}
	r.Command, r.ExitCode, r.Output, r.DurationMS = recordedCommand, check.ExitCode, check.Output, check.DurationMS
	return r, nil
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
