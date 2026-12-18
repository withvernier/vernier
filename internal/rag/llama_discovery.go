package rag

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// DefaultModelsDir returns the directory holding local GGUF models.
func DefaultModelsDir() string {
	if raw := strings.TrimSpace(os.Getenv("VRN_RAG_MODELS_DIR")); raw != "" {
		return expandHomePath(raw)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(cmp.Or(strings.TrimSpace(home), "."), ".vernier", "models")
}

// FindLlamaServer discovers llama-server in priority order:
// env override, bundled app helper, ~/.vernier/helpers/llama, cached portable runtime, PATH.
func FindLlamaServer() (string, string) {
	if envBin := strings.TrimSpace(os.Getenv("VRN_LLAMA_SERVER_BIN")); envBin != "" {
		if p := expandHomePath(envBin); isFile(p, true) {
			return p, "env"
		}
		return "", ""
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		realExe, _ := filepath.EvalSymlinks(exe)
		for _, dir := range []string{filepath.Dir(exe), filepath.Dir(realExe)} {
			for _, rel := range []string{"../Helpers/llama/llama-server", "llama/llama-server", "Helpers/llama/llama-server"} {
				if p := filepath.Clean(filepath.Join(dir, rel)); dir != "" && dir != "." && isFile(p, true) {
					return p, "bundled"
				}
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		homeBin := filepath.Join(home, ".vernier", "helpers", "llama", "llama-server")
		if isFile(homeBin, true) {
			return homeBin, "home"
		}
	}
	if cached := findCachedLlamaRuntime(); cached != "" {
		return cached, "runtime"
	}
	if looked, err := exec.LookPath("llama-server"); err == nil && isFile(looked, true) {
		return looked, "path"
	}
	return "", ""
}

// ResolveModelPath resolves the installed GGUF file path for role ("embed" or "rerank").
func ResolveModelPath(modelsDir, role string) string {
	dir, role := cmp.Or(strings.TrimSpace(modelsDir), DefaultModelsDir()), strings.ToLower(strings.TrimSpace(role))
	envKey := map[string]string{LlamaRoleEmbed: "VRN_RAG_LLAMA_EMBED_MODEL", LlamaRoleRerank: "VRN_RAG_LLAMA_RERANK_MODEL"}[role]
	if ov := strings.TrimSpace(os.Getenv(envKey)); envKey != "" && ov != "" {
		exp := expandHomePath(ov)
		if p := filepath.Join(dir, exp); !filepath.IsAbs(exp) && !strings.ContainsRune(exp, filepath.Separator) && isFile(p, false) {
			return p
		} else if isFile(exp, false) {
			return exp
		}
		return ""
	}
	if spec, ok := DefaultLlamaModelSpec(role); ok && isFile(filepath.Join(dir, spec.FileName), false) {
		return filepath.Join(dir, spec.FileName)
	}
	return ""
}

func defaultLlamaCacheDir() string {
	if raw := strings.TrimSpace(os.Getenv("VRN_LLAMA_CACHE_DIR")); raw != "" {
		return expandHomePath(raw)
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(strings.TrimSpace(home), ".vernier", "runtime")
}

func findCachedLlamaRuntime() string {
	cacheDir := defaultLlamaCacheDir()
	if cacheDir == "" {
		return ""
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return ""
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "llama-") {
			continue
		}
		if isFile(filepath.Join(cacheDir, name, "llama-server"), true) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	slices.SortFunc(names, compareVersionNames)
	return filepath.Join(cacheDir, names[len(names)-1], "llama-server")
}

// compareVersionNames compares runtime directory names using natural numeric ordering
// so e.g. llama-b13050-macos-arm64 sorts above llama-b9000-macos-arm64.
func compareVersionNames(a, b string) int {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if isASCIIDigit(a[i]) && isASCIIDigit(b[j]) {
			iEnd, jEnd := i, j
			for iEnd < len(a) && isASCIIDigit(a[iEnd]) {
				iEnd++
			}
			for jEnd < len(b) && isASCIIDigit(b[jEnd]) {
				jEnd++
			}
			na := strings.TrimLeft(a[i:iEnd], "0")
			nb := strings.TrimLeft(b[j:jEnd], "0")
			if c := cmp.Compare(len(na), len(nb)); c != 0 {
				return c
			}
			if c := cmp.Compare(na, nb); c != 0 {
				return c
			}
			i, j = iEnd, jEnd
			continue
		}
		if a[i] != b[j] {
			return cmp.Compare(a[i], b[j])
		}
		i++
		j++
	}
	if c := cmp.Compare(len(a)-i, len(b)-j); c != 0 {
		return c
	}
	return cmp.Compare(a, b)
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func expandHomePath(p string) string {
	if p = strings.TrimSpace(p); p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/"))
		}
	}
	return p
}

func isFile(path string, execOnly bool) bool {
	fi, err := os.Stat(strings.TrimSpace(path))
	return err == nil && fi.Mode().IsRegular() && (!execOnly || fi.Mode().Perm()&0o111 != 0)
}
