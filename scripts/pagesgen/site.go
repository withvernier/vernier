//go:build pagesgen

package pagesgen

import (
	"bytes"
	"fmt"
	"html/template"
	"os"
	"path"
	"path/filepath"
)

func GenerateSite(cfg Config) (Stats, error) {
	data, err := loadPortalData(cfg)
	if err != nil {
		return Stats{}, err
	}
	if err := os.RemoveAll(data.cfg.OutDir); err != nil {
		return Stats{}, fmt.Errorf("clean output dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(data.cfg.OutDir, "assets"), 0o755); err != nil {
		return Stats{}, fmt.Errorf("mkdir assets: %w", err)
	}
	if err := writeSiteAssets(data.cfg.OutDir); err != nil {
		return Stats{}, err
	}
	if err := writeHTMLCorePages(data); err != nil {
		return Stats{}, err
	}
	if err := writeHTMLCatalogPages(data); err != nil {
		return Stats{}, err
	}
	return data.stats, nil
}

func writeSiteAssets(outDir string) error {
	if err := writeTextFile(filepath.Join(outDir, ".nojekyll"), ""); err != nil {
		return err
	}
	if err := writeTextFile(filepath.Join(outDir, "assets", "style.css"), siteCSS); err != nil {
		return err
	}
	return writeTextFile(filepath.Join(outDir, "assets", "theme.js"), siteJS)
}

func writeHTMLPage(data *portalData, relOut, title, desc, activeNav, rootPrefix string, body template.HTML) error {
	htmlStr, err := renderLayout(layoutData{
		PageTitle:   title,
		Description: desc,
		ActiveNav:   activeNav,
		RootPrefix:  rootPrefix,
		GitHubRepo:  data.cfg.GitHubRepo,
		NavItems:    buildNavItems(rootPrefix),
		Body:        body,
	})
	if err != nil {
		return fmt.Errorf("render %s: %w", relOut, err)
	}
	if err := writeTextFile(filepath.Join(data.cfg.OutDir, filepath.FromSlash(relOut)), htmlStr); err != nil {
		return err
	}
	data.stats.PagesWritten++
	return nil
}

func writeHTMLCorePages(data *portalData) error {
	homeBody := buildHomePage(data.arch, data.specs, data.adrs, data.stats, data.readmeMD, data.lctx)
	if err := writeHTMLPage(data, "index.html", "Vernier — Decision Cockpit & OpenSpec Harness",
		"Локальный Decision Cockpit, спецификации OpenSpec, реестр ADR и C4-архитектура Vernier.",
		"home", "", homeBody); err != nil {
		return err
	}

	archBody := buildArchitecturePage(data.arch, data.adrs, data.c4MD, data.lctx)
	if err := writeHTMLPage(data, "architecture/index.html", "Архитектура C4 — Vernier",
		"Контейнеры, 11 компонентов C4, связи и трассы кода к тестам Vernier.",
		"architecture", "../", archBody); err != nil {
		return err
	}

	cliBody := buildCLIPage(data.agentMD, data.lctx)
	if err := writeHTMLPage(data, "cli/index.html", "Справка CLI (ctx & vrn agent) — Vernier",
		"Операторские команды vrn и непривилегированный JSON-интерфейс vrn agent.",
		"cli", "../", cliBody); err != nil {
		return err
	}

	dlBody := buildDownloadsPage(data.cfg.GitHubRepo, data.changelogMD, data.lctx)
	return writeHTMLPage(data, "downloads/index.html", "Загрузки и установка — Vernier",
		"Кросс-платформенные бинарники ctx и vrn-desk, проверка SHA-256 и быстрый старт.",
		"downloads", "../", dlBody)
}

func writeHTMLCatalogPages(data *portalData) error {
	specsIndexBody := buildSpecsIndexPage(data.arch, data.specs, data.adrs)
	if err := writeHTMLPage(data, "specs/index.html", "Спецификации OpenSpec — Vernier",
		"Каталог действующих спецификаций OpenSpec, требований и проверяемых сценариев.",
		"specs", "../", specsIndexBody); err != nil {
		return err
	}
	for i, s := range data.specs {
		var prev, next *specDoc
		if i > 0 {
			prev = &data.specs[i-1]
		}
		if i+1 < len(data.specs) {
			next = &data.specs[i+1]
		}
		body := buildSpecDetailPage(s, data.arch, data.adrs, prev, next, data.lctx)
		if err := writeHTMLPage(data, path.Join("specs", s.Name, "index.html"),
			fmt.Sprintf("%s — Спецификация OpenSpec — Vernier", s.Name),
			s.Purpose, "specs", "../../", body); err != nil {
			return err
		}
	}

	adrIndexBody := buildADRIndexPage(data.adrs, data.stats, data.adrReadmeMD, data.lctx)
	if err := writeHTMLPage(data, "adr/index.html", "Реестр ADR — Vernier",
		"Архитектурные решения (accepted и proposed) с привязкой к C4-компонентам и OpenSpec.",
		"adr", "../", adrIndexBody); err != nil {
		return err
	}
	for i, a := range data.adrs {
		var prev, next *adrDoc
		if i > 0 {
			prev = &data.adrs[i-1]
		}
		if i+1 < len(data.adrs) {
			next = &data.adrs[i+1]
		}
		body := buildADRDetailPage(a, prev, next, data.lctx)
		if err := writeHTMLPage(data, path.Join("adr", a.ID, "index.html"),
			fmt.Sprintf("%s — Vernier", a.Title),
			a.Summary, "adr", "../../", body); err != nil {
			return err
		}
	}
	return nil
}

var layoutTmpl = template.Must(template.New("layout").Parse(`<!DOCTYPE html>
<html lang="ru">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.PageTitle}}</title>
  <meta name="description" content="{{.Description}}">
  <link rel="stylesheet" href="{{.RootPrefix}}assets/style.css">
  <script>
    (function(){
      try {
        var t = localStorage.getItem("ctx-pages-theme");
        if (t === "dark" || (!t && window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches)) {
          document.documentElement.setAttribute("data-theme", "dark");
        }
      } catch (e) {}
    })();
  </script>
</head>
<body>
  <header class="site-header">
    <div class="container header-inner">
      <a class="brand" href="{{.RootPrefix}}index.html">
        <span class="brand-mark">CTX</span>
        <span class="brand-name">Next</span>
      </a>
      <nav class="site-nav" aria-label="Основная навигация">
        {{- range .NavItems}}
        <a href="{{.Href}}"{{if eq $.ActiveNav .Key}} class="active" aria-current="page"{{end}}>{{.Label}}</a>
        {{- end}}
      </nav>
      <div class="header-actions">
        <a class="icon-link" href="https://github.com/{{.GitHubRepo}}" target="_blank" rel="noopener" aria-label="GitHub">GitHub ↗</a>
        <button type="button" class="theme-toggle" id="theme-toggle" aria-label="Переключить тему" title="Переключить светлую / тёмную тему">
          <span class="theme-label">Тема</span>
        </button>
      </div>
    </div>
  </header>

  <main class="container site-main">
    {{.Body}}
  </main>

  <footer class="site-footer">
    <div class="container footer-inner">
      <div>Vernier · Сгенерировано из <code>openspec/</code> и <code>docs/adr/</code></div>
      <div class="footer-links">
        <a href="{{.RootPrefix}}architecture/index.html">C4</a>
        <a href="{{.RootPrefix}}specs/index.html">OpenSpec</a>
        <a href="{{.RootPrefix}}adr/index.html">ADR</a>
        <a href="{{.RootPrefix}}cli/index.html">CLI</a>
        <a href="{{.RootPrefix}}downloads/index.html">Загрузки</a>
        <a href="https://github.com/{{.GitHubRepo}}/releases" target="_blank" rel="noopener">Releases ↗</a>
      </div>
    </div>
  </footer>
  <script src="{{.RootPrefix}}assets/theme.js" defer></script>
</body>
</html>
`))

func renderLayout(data layoutData) (string, error) {
	var buf bytes.Buffer
	if err := layoutTmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

const siteJS = `(function () {
  var btn = document.getElementById("theme-toggle");
  function currentTheme() {
    return document.documentElement.getAttribute("data-theme") === "dark" ? "dark" : "light";
  }
  function updateLabel() {
    if (!btn) return;
    var label = btn.querySelector(".theme-label");
    if (label) label.textContent = currentTheme() === "dark" ? "Светлая" : "Тёмная";
  }
  updateLabel();
  if (btn) {
    btn.addEventListener("click", function () {
      var next = currentTheme() === "dark" ? "light" : "dark";
      if (next === "dark") {
        document.documentElement.setAttribute("data-theme", "dark");
      } else {
        document.documentElement.removeAttribute("data-theme");
      }
      try { localStorage.setItem("ctx-pages-theme", next); } catch (e) {}
      updateLabel();
    });
  }
  document.querySelectorAll("[data-copy]").forEach(function (copyBtn) {
    copyBtn.addEventListener("click", function () {
      var block = copyBtn.closest(".code-block");
      var code = block ? block.querySelector("code") : null;
      if (!code || !navigator.clipboard) return;
      navigator.clipboard.writeText(code.textContent || "").then(function () {
        var prev = copyBtn.textContent;
        copyBtn.textContent = "Скопировано";
        setTimeout(function () { copyBtn.textContent = prev; }, 1600);
      }).catch(function () {});
    });
  });
})();
`
