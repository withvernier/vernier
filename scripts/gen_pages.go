//go:build pagesgen

package main

import "vernier/scripts/pagesgen"

const defaultGitHubRepo = pagesgen.DefaultGitHubRepo

type (
	generateConfig     = pagesgen.Config
	generateStats      = pagesgen.Stats
	vpGeneratedSidebar = pagesgen.VPGeneratedSidebar
)

func main() {
	pagesgen.RunCLI()
}

func generateVitePressDocs(cfg generateConfig) (generateStats, error) {
	return pagesgen.GenerateVitePressDocs(cfg)
}
