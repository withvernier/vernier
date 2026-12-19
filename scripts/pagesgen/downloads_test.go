//go:build pagesgen

package pagesgen

import (
	"strings"
	"testing"
)

func TestDownloadsMacOS(t *testing.T) {
	const repo = "example/vernier"
	const asset = "Vernier-v1.20.3-arm64.dmg"
	const url = "https://github.com/" + repo + "/releases/download/v1.20.3/" + asset
	const changelog = "# Changelog\n\n## [Unreleased]\n\n## [v1.20.3] - 2026-12-01\n\n## [v1.0.0]\n"
	for _, page := range []struct {
		name  string
		build func(string, string, LinkContext) string
		link  string
		end   string
	}{
		{"EN", buildVitePressDownloadsENMD, "](", ")"},
		{"RU", buildVitePressDownloadsMD, "](", ")"},
		{"HTML", func(repo, md string, ctx LinkContext) string {
			return string(buildDownloadsPage(repo, md, ctx))
		}, `href="`, `"`},
	} {
		t.Run(page.name, func(t *testing.T) {
			got := page.build(repo, changelog, LinkContext{})
			for _, want := range []string{
				page.link + url + page.end,
				page.link + url + ".sha256" + page.end,
				"shasum -a 256 -c " + asset + ".sha256",
				"Apple Silicon",
				"/releases/latest/download/checksums.txt",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q", want)
				}
			}
			for _, md := range []string{"", "## [Unreleased]\nSee [v9.9.9]", "## [v1.2.3/other]"} {
				got := page.build(repo, md, LinkContext{})
				if strings.Contains(got, ".dmg.sha256") || !strings.Contains(got, "https://github.com/"+repo+"/releases"+page.end) {
					t.Errorf("expected Releases link without a DMG checksum for %q", md)
				}
			}
		})
	}
}
