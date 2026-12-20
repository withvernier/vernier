package openspec

import (
	"io/fs"

	"vernier/internal/openspec/core"
)

const CtxIgnoreFile = core.CtxIgnoreFile

type CtxIgnore = core.CtxIgnore

func LoadCtxIgnore(dir string) (*CtxIgnore, error) {
	return core.LoadCtxIgnore(dir)
}

func LoadCtxIgnoreFS(fsys fs.FS) (*CtxIgnore, error) {
	return core.LoadCtxIgnoreFS(fsys)
}

func ParseCtxIgnore(content string) *CtxIgnore {
	return core.ParseCtxIgnore(content)
}

func normalizeIgnorePath(p string) string {
	return core.NormalizeIgnorePath(p)
}

func matchGlob(pattern, name string) bool {
	return core.MatchGlob(pattern, name)
}
