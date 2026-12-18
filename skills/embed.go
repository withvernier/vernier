package skills

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
)

//go:embed all:vernier
var FS embed.FS

const (
	SkillPath      = "vernier/SKILL.md"
	OpenAIYAMLPath = "vernier/agents/openai.yaml"
)

// ReadFile reads an embedded skill asset by its relative path inside skills/.
func ReadFile(name string) ([]byte, error) {
	return FS.ReadFile(name)
}

// ListSkillFiles returns sorted relative paths of all embedded files under vernier/
// (for example, "SKILL.md", "agents/openai.yaml", "references/openspec-and-adr.md").
func ListSkillFiles() ([]string, error) {
	var files []string
	err := fs.WalkDir(FS, "vernier", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() != "vernier" && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel := strings.TrimPrefix(path.Clean(p), "vernier/")
		if rel == "" || rel == "vernier" {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	return files, nil
}

var (
	skillSHAOnce sync.Once
	skillSHAVal  string
	skillSHAErr  error
)

// SkillSHA256 returns the deterministic SHA-256 hex digest of the embedded vernier/ skill tree.
func SkillSHA256() (string, error) {
	skillSHAOnce.Do(func() {
		skillSHAVal, skillSHAErr = computeSkillTreeSHA256(FS, "vernier")
	})
	return skillSHAVal, skillSHAErr
}

func computeSkillTreeSHA256(fsys fs.FS, root string) (string, error) {
	var files []string
	err := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != root && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel := strings.TrimPrefix(path.Clean(p), path.Clean(root)+"/")
		if rel == "" || rel == path.Clean(root) {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return "", err
	}
	slices.Sort(files)
	h := sha256.New()
	for _, rel := range files {
		data, err := fs.ReadFile(fsys, path.Join(root, rel))
		if err != nil {
			return "", err
		}
		h.Write([]byte(rel))
		h.Write([]byte{0})
		h.Write([]byte(strconv.Itoa(len(data))))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
