package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

var liveRuntimePortsFn = deskclient.LiveRuntimePorts

func loadOperatorTokenCandidates(port int, dataDir string) []string {
	return loadOperatorTokenCandidatesForDirs(port, []string{dataDir}, nil)
}

func loadOperatorTokenCandidatesForDirs(port int, dataDirs []string, lookup func(string) (string, bool)) []string {
	var paths []string
	addDir := func(dir string) {
		if trimmed := strings.TrimSpace(dir); trimmed != "" {
			paths = append(paths, filepath.Join(trimmed, "operator.token"))
		}
	}
	for _, dir := range dataDirs {
		addDir(dir)
	}
	if deskclient.ValidPort(port) {
		for _, rec := range liveRuntimePortsFn() {
			if rec.Port == port {
				addDir(rec.DataDir)
			}
		}
	}
	addDir(resolveCLIRuntimeConfig(lookup).DataDir)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		workTok := filepath.Join(home, ".vernier", "operator.token")
		demoTok := filepath.Join(home, ".vernier-demo", "operator.token")
		if port == defaultDemoPort {
			paths = append(paths, demoTok, workTok)
		} else {
			paths = append(paths, workTok, demoTok)
		}
	}
	seenPath := map[string]bool{}
	seenTok := map[string]bool{}
	var tokens []string
	for _, path := range paths {
		clean := filepath.Clean(path)
		if seenPath[clean] {
			continue
		}
		seenPath[clean] = true
		raw, err := os.ReadFile(clean)
		if err != nil {
			continue
		}
		tok := strings.TrimSpace(string(raw))
		if len(tok) < 32 || seenTok[tok] {
			continue
		}
		seenTok[tok] = true
		tokens = append(tokens, tok)
	}
	return tokens
}

func resolveLocalOperatorTokens(env *ctxRunEnv, port int, dataDir string, lookup func(string) (string, bool)) []string {
	cfg := resolveCLIRuntimeConfig(lookup)
	var tokens []string
	add := func(raw string) {
		if tok := strings.TrimSpace(raw); tok != "" && !slices.Contains(tokens, tok) {
			tokens = append(tokens, tok)
		}
	}
	// Strict priority: CLI (--token / target token) > env (VRN_OPERATOR_TOKEN) > dataDir/target.DataDir/LiveRuntimePorts/default operator.token files.
	var dataDirs []string
	if strings.TrimSpace(dataDir) != "" {
		dataDirs = append(dataDirs, dataDir)
	}
	if env != nil {
		add(env.rawToken)
		add(env.target.Token)
		if strings.TrimSpace(env.target.DataDir) != "" {
			dataDirs = append(dataDirs, env.target.DataDir)
		}
	}
	add(cfg.OperatorToken)
	for _, tok := range loadOperatorTokenCandidatesForDirs(port, dataDirs, lookup) {
		add(tok)
	}
	return tokens
}
