//go:build pagesgen

package main

import "vernier/scripts/pagesgen"

const defaultGitHubRepo = pagesgen.DefaultGitHubRepo

type (
	generateConfig     = pagesgen.Config
	generateStats      = pagesgen.Stats
	linkContext        = pagesgen.LinkContext
	vpSidebarItem      = pagesgen.VPSidebarItem
	vpGeneratedSidebar = pagesgen.VPGeneratedSidebar
)

func main() {
	pagesgen.RunCLI()
}

func generateSite(cfg generateConfig) (generateStats, error) {
	return pagesgen.GenerateSite(cfg)
}

func generateVitePressDocs(cfg generateConfig) (generateStats, error) {
	return pagesgen.GenerateVitePressDocs(cfg)
}

func rewriteLink(rawURL, srcRepoRel, rootPrefix string, lctx linkContext) (string, bool) {
	return pagesgen.RewriteLink(rawURL, srcRepoRel, rootPrefix, lctx)
}

func renderMarkdown(md, srcRepoRel, rootPrefix string, lctx linkContext) string {
	return pagesgen.RenderMarkdown(md, srcRepoRel, rootPrefix, lctx)
}

func renderInline(text, srcRepoRel, rootPrefix string, lctx linkContext) string {
	return pagesgen.RenderInline(text, srcRepoRel, rootPrefix, lctx)
}

func escapeVueTagsOutsideCode(md string) string {
	return pagesgen.EscapeVueTagsOutsideCode(md)
}
