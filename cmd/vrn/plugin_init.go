package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"vernier/pkg/pluginapi"
)

const (
	defaultPluginInitLang       = "go"
	defaultPluginInitCapability = "demo.echo"
)

var (
	pluginInitIDRe    = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,63}$`)
	pluginInitLangs   = []string{"go", "python", "ts"}
)

type pluginInitSpec struct {
	ID         string
	Name       string
	Lang       string
	Dir        string
	Capability pluginapi.Capability
	Method     string
	Force      bool
}

type pluginInitResult struct {
	ID         string   `json:"id"`
	Lang       string   `json:"lang"`
	Dir        string   `json:"dir"`
	Capability string   `json:"capability"`
	Files      []string `json:"files"`
}

func runPluginInit(env *ctxRunEnv, args []string) error {
	fs := newDiscardFlagSet("plugin init")
	langFlag := fs.String("lang", defaultPluginInitLang, "")
	dirFlag := fs.String("dir", "", "")
	capFlag := fs.String("capability", defaultPluginInitCapability, "")
	force := fs.Bool("force", false, "")
	asJSON := fs.Bool("json", false, "")

	pos, err := parsePluginFlags(fs, args, map[string]bool{"force": true, "json": true})
	if err != nil || len(pos) != 1 {
		return errors.New("usage: vrn plugin init <name> [--lang go|python|ts] [--dir PATH] [--capability CAP] [--force] [--json]")
	}

	spec, err := buildPluginInitSpec(pos[0], *langFlag, *dirFlag, *capFlag, *force)
	if err != nil {
		return err
	}
	res, err := generatePluginScaffold(spec)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeMarshaledJSON(env.out, res)
	}
	_, err = fmt.Fprintf(
		env.out,
		"Initialized %s plugin %s in %s (%s)\nNext: see %s for build, test, and 'vrn plugin install' steps.\n",
		res.Lang, res.ID, res.Dir, strings.Join(res.Files, ", "), filepath.Join(res.Dir, "README.md"),
	)
	return err
}

func buildPluginInitSpec(rawID, rawLang, rawDir, rawCap string, force bool) (pluginInitSpec, error) {
	id := strings.TrimSpace(rawID)
	if err := validatePluginInitID(id); err != nil {
		return pluginInitSpec{}, err
	}
	lang := strings.ToLower(strings.TrimSpace(rawLang))
	if !slices.Contains(pluginInitLangs, lang) {
		return pluginInitSpec{}, fmt.Errorf("unsupported --lang %q (supported: go, python, ts)", rawLang)
	}
	capName := pluginapi.Capability(strings.TrimSpace(rawCap))
	if err := pluginapi.ValidateCapability(capName); err != nil {
		return pluginInitSpec{}, fmt.Errorf("invalid --capability %q: %w", rawCap, err)
	}
	targetDir := strings.TrimSpace(rawDir)
	if targetDir == "" {
		targetDir = id
	}
	if strings.ContainsRune(targetDir, '\x00') {
		return pluginInitSpec{}, errors.New("invalid --dir path")
	}
	return pluginInitSpec{
		ID:         id,
		Name:       pluginDisplayName(id),
		Lang:       lang,
		Dir:        filepath.Clean(targetDir),
		Capability: capName,
		Method:     strings.Replace(string(capName), ".", "/", 1),
		Force:      force,
	}, nil
}

func validatePluginInitID(id string) error {
	if id == "" || strings.ContainsAny(id, "/\\\r\n\x00") || strings.Contains(id, "..") {
		return fmt.Errorf("invalid plugin name %q: must not contain path separators or traversal", id)
	}
	if !pluginInitIDRe.MatchString(id) {
		return fmt.Errorf("invalid plugin name %q: must match ^[a-z][a-z0-9._-]{1,63}$", id)
	}
	return nil
}

func pluginDisplayName(id string) string {
	parts := strings.FieldsFunc(id, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	if len(parts) == 0 {
		return id
	}
	return strings.Join(parts, " ")
}

func ensureScaffoldDir(dir string, force bool) error {
	fi, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return os.MkdirAll(dir, 0o755)
		}
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("target path %q exists and is not a directory", dir)
	}
	if force {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("directory %q already exists and is not empty (use --force to overwrite)", dir)
	}
	return nil
}

type scaffoldFile struct {
	name    string
	content []byte
	mode    os.FileMode
}

func generatePluginScaffold(spec pluginInitSpec) (pluginInitResult, error) {
	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              spec.ID,
		Name:            spec.Name,
		Version:         "0.1.0",
		Description:     fmt.Sprintf("Vernier %s plugin (%s)", spec.Lang, spec.ID),
		Capabilities:    []pluginapi.Capability{spec.Capability},
		MinProtocol:     pluginapi.ProtocolVersion,
		MaxProtocol:     pluginapi.ProtocolVersion,
	}
	if err := manifest.Validate(); err != nil {
		return pluginInitResult{}, err
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return pluginInitResult{}, err
	}
	manifestBytes = append(manifestBytes, '\n')

	if err := ensureScaffoldDir(spec.Dir, spec.Force); err != nil {
		return pluginInitResult{}, err
	}

	files := buildScaffoldFiles(spec, manifestBytes)
	names := make([]string, 0, len(files))
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(spec.Dir, f.name), f.content, f.mode); err != nil {
			return pluginInitResult{}, err
		}
		names = append(names, f.name)
	}
	return pluginInitResult{
		ID:         spec.ID,
		Lang:       spec.Lang,
		Dir:        spec.Dir,
		Capability: string(spec.Capability),
		Files:      names,
	}, nil
}

func buildScaffoldFiles(spec pluginInitSpec, manifestJSON []byte) []scaffoldFile {
	files := []scaffoldFile{
		{name: "manifest.json", content: manifestJSON, mode: 0o644},
	}
	switch spec.Lang {
	case "go":
		files = append(files,
			scaffoldFile{name: "go.mod", content: []byte(renderGoMod(spec)), mode: 0o644},
			scaffoldFile{name: "main.go", content: []byte(renderGoMain(spec, string(manifestJSON))), mode: 0o644},
		)
	case "python":
		files = append(files,
			scaffoldFile{name: "plugin.py", content: []byte(renderPythonPlugin(spec, string(manifestJSON))), mode: 0o755},
		)
	case "ts":
		files = append(files,
			scaffoldFile{name: "plugin.ts", content: []byte(renderTSPlugin(spec, string(manifestJSON))), mode: 0o755},
		)
	}
	files = append(files, scaffoldFile{name: "README.md", content: []byte(renderPluginReadme(spec)), mode: 0o644})
	return files
}

func renderGoMod(spec pluginInitSpec) string {
	return fmt.Sprintf("module vrn-plugin-%s\n\ngo 1.24\n", spec.ID)
}

func renderGoMain(spec pluginInitSpec, manifestJSON string) string {
	return fmt.Sprintf(`package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const manifestJSON = %q

type rpcRequest struct {
	JSONRPC string          `+"`json:\"jsonrpc\"`"+`
	ID      json.RawMessage `+"`json:\"id,omitempty\"`"+`
	Method  string          `+"`json:\"method\"`"+`
	Params  json.RawMessage `+"`json:\"params,omitempty\"`"+`
}

type rpcError struct {
	Code    int    `+"`json:\"code\"`"+`
	Message string `+"`json:\"message\"`"+`
}

type rpcResponse struct {
	JSONRPC string          `+"`json:\"jsonrpc\"`"+`
	ID      json.RawMessage `+"`json:\"id\"`"+`
	Result  any             `+"`json:\"result,omitempty\"`"+`
	Error   *rpcError       `+"`json:\"error,omitempty\"`"+`
}

func main() {
	for _, arg := range os.Args[1:] {
		if arg == "--manifest" {
			fmt.Print(manifestJSON)
			return
		}
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	enc := json.NewEncoder(os.Stdout)
	initialized := false

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: -32700, Message: err.Error()}})
			continue
		}
		if req.Method == "plugin/cancel" {
			continue
		}
		id := req.ID
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		switch req.Method {
		case "plugin/initialize":
			initialized = true
			_ = enc.Encode(rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{"protocol_version": 1, "manifest": json.RawMessage(manifestJSON)}})
		case "plugin/health":
			_ = enc.Encode(rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{"status": "ok"}})
		case "plugin/shutdown":
			_ = enc.Encode(rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{"ok": true}})
			return
		case %q:
			if !initialized {
				_ = enc.Encode(rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32002, Message: "plugin not initialized"}})
				continue
			}
			_ = enc.Encode(rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{"ok": true, "plugin": %q, "params": json.RawMessage(req.Params)}})
		default:
			_ = enc.Encode(rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32601, Message: "method not found"}})
		}
	}
}
`, manifestJSON, spec.Method, spec.ID)
}

func renderPythonPlugin(spec pluginInitSpec, manifestJSON string) string {
	return fmt.Sprintf(`#!/usr/bin/env python3
"""Vernier out-of-process plugin: %s.

For shared SDK helpers (bounded framing, fd:3 secrets), see sdk/python/vernier_plugin.py.
"""

from __future__ import annotations

import json
import sys

MANIFEST = json.loads(%q)


def write_response(payload: dict) -> None:
    sys.stdout.write(json.dumps(payload, separators=(",", ":")) + "\n")
    sys.stdout.flush()


def main() -> None:
    if "--manifest" in sys.argv[1:]:
        sys.stdout.write(json.dumps(MANIFEST, indent=2) + "\n")
        return

    initialized = False
    for raw in sys.stdin:
        line = raw.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
        except json.JSONDecodeError as exc:
            write_response({"jsonrpc": "2.0", "id": None, "error": {"code": -32700, "message": str(exc)}})
            continue

        method = req.get("method", "")
        if method == "plugin/cancel":
            continue
        req_id = req.get("id")
        if method == "plugin/initialize":
            initialized = True
            write_response({"jsonrpc": "2.0", "id": req_id, "result": {"protocol_version": 1, "manifest": MANIFEST}})
        elif method == "plugin/health":
            write_response({"jsonrpc": "2.0", "id": req_id, "result": {"status": "ok"}})
        elif method == "plugin/shutdown":
            write_response({"jsonrpc": "2.0", "id": req_id, "result": {"ok": True}})
            return
        elif method == %q:
            if not initialized:
                write_response({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32002, "message": "plugin not initialized"}})
                continue
            write_response({"jsonrpc": "2.0", "id": req_id, "result": {"ok": True, "plugin": %q, "params": req.get("params") or {}}})
        else:
            write_response({"jsonrpc": "2.0", "id": req_id, "error": {"code": -32601, "message": f"method {method!r} not found"}})


if __name__ == "__main__":
    main()
`, spec.ID, manifestJSON, spec.Method, spec.ID)
}

func renderTSPlugin(spec pluginInitSpec, manifestJSON string) string {
	return fmt.Sprintf(`#!/usr/bin/env bun
/**
 * Vernier out-of-process plugin: %s.
 * For shared SDK helpers (bounded framing, fd:3 secrets), see sdk/ts/vernier-plugin.ts.
 */

import * as readline from "node:readline";

const MANIFEST = JSON.parse(%q);

function send(msg: Record<string, unknown>): void {
  process.stdout.write(JSON.stringify(msg) + "\n");
}

async function main(): Promise<void> {
  if (process.argv.includes("--manifest")) {
    process.stdout.write(JSON.stringify(MANIFEST, null, 2) + "\n");
    return;
  }

  let initialized = false;
  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  for await (const raw of rl) {
    const line = raw.trim();
    if (!line) continue;
    let req: Record<string, unknown>;
    try {
      req = JSON.parse(line) as Record<string, unknown>;
    } catch (err) {
      send({ jsonrpc: "2.0", id: null, error: { code: -32700, message: String(err) } });
      continue;
    }
    const method = String(req.method ?? "");
    if (method === "plugin/cancel") continue;
    const id = req.id ?? null;
    if (method === "plugin/initialize") {
      initialized = true;
      send({ jsonrpc: "2.0", id, result: { protocol_version: 1, manifest: MANIFEST } });
    } else if (method === "plugin/health") {
      send({ jsonrpc: "2.0", id, result: { status: "ok" } });
    } else if (method === "plugin/shutdown") {
      send({ jsonrpc: "2.0", id, result: { ok: true } });
      rl.close();
      return;
    } else if (method === %q) {
      if (!initialized) {
        send({ jsonrpc: "2.0", id, error: { code: -32002, message: "plugin not initialized" } });
        continue;
      }
      send({ jsonrpc: "2.0", id, result: { ok: true, plugin: %q, params: req.params ?? {} } });
    } else {
      send({ jsonrpc: "2.0", id, error: { code: -32601, message: "method not found" } });
    }
  }
}

void main();
`, spec.ID, manifestJSON, spec.Method, spec.ID)
}

func renderPluginReadme(spec pluginInitSpec) string {
	var buildStep, binTarget string
	switch spec.Lang {
	case "go":
		binTarget = "./vrn-plugin-" + spec.ID
		buildStep = fmt.Sprintf("go build -o %s .", binTarget)
	case "python":
		binTarget = "./plugin.py"
		buildStep = "chmod +x ./plugin.py"
	case "ts":
		binTarget = "./vrn-plugin-" + spec.ID
		buildStep = fmt.Sprintf("bun build --compile plugin.ts --outfile %s", binTarget)
	}
	return fmt.Sprintf(`# %s

Vernier out-of-process plugin (%s) implementing capability `+"`%s`"+` (RPC method `+"`%s`"+`).

## Build & Verify Manifest

`+"```sh"+`
%s
%s --manifest
`+"```"+`

## Install & Test in Vernier

`+"```sh"+`
SHA=$(shasum -a 256 %s | awk '{print $1}')
vrn plugin install %s --sha256 "$SHA"
vrn plugin enable %s
vrn plugin test %s
`+"```"+`
`, spec.Name, spec.Lang, spec.Capability, spec.Method, buildStep, binTarget, binTarget, binTarget, spec.ID, spec.ID)
}
