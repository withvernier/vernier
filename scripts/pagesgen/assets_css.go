//go:build pagesgen

package pagesgen

const siteCSS = `:root {
  --bg: #f8f7f4;
  --surface: #ffffff;
  --surface-alt: #f1efe9;
  --ink: #1a1917;
  --muted: #5c5952;
  --border: #e3dfd6;
  --accent: #1d4ed8;
  --accent-soft: #eff6ff;
  --accepted-bg: #ecfdf5;
  --accepted-ink: #047857;
  --accepted-border: #a7f3d0;
  --proposed-bg: #fffbeb;
  --proposed-ink: #b45309;
  --proposed-border: #fde68a;
  --code-bg: #16181d;
  --code-ink: #e8ecf2;
  --radius: 12px;
  --font-sans: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif;
  --font-mono: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
}

[data-theme="dark"] {
  --bg: #111317;
  --surface: #181b21;
  --surface-alt: #20242c;
  --ink: #eceef2;
  --muted: #9aa2b1;
  --border: #2a2f3a;
  --accent: #60a5fa;
  --accent-soft: #172554;
  --accepted-bg: #052e22;
  --accepted-ink: #6ee7b7;
  --accepted-border: #065f46;
  --proposed-bg: #362507;
  --proposed-ink: #fcd34d;
  --proposed-border: #78350f;
  --code-bg: #0d1016;
  --code-ink: #e5eaf2;
}

* { box-sizing: border-box; }

html, body {
  margin: 0;
  padding: 0;
  background: var(--bg);
  color: var(--ink);
  font-family: var(--font-sans);
  line-height: 1.62;
  -webkit-font-smoothing: antialiased;
}

a { color: var(--accent); text-decoration: none; }
a:hover { text-decoration: underline; }

code {
  font-family: var(--font-mono);
  font-size: 0.88em;
  background: var(--surface-alt);
  padding: 0.14em 0.42em;
  border-radius: 6px;
}

.container {
  width: 100%;
  max-width: 1120px;
  margin: 0 auto;
  padding: 0 24px;
}

.site-header {
  position: sticky;
  top: 0;
  z-index: 20;
  background: color-mix(in srgb, var(--surface) 92%, transparent);
  backdrop-filter: blur(10px);
  border-bottom: 1px solid var(--border);
}

.header-inner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  min-height: 62px;
  flex-wrap: wrap;
  padding-top: 8px;
  padding-bottom: 8px;
}

.brand {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--ink);
  font-weight: 700;
  letter-spacing: -0.02em;
}
.brand:hover { text-decoration: none; }
.brand-mark {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 3px 8px;
  border-radius: 7px;
  background: var(--ink);
  color: var(--bg);
  font-size: 0.82rem;
  font-family: var(--font-mono);
}
.brand-name { font-size: 1.05rem; }

.site-nav {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
}
.site-nav a {
  color: var(--muted);
  font-size: 0.92rem;
  font-weight: 500;
  padding: 6px 11px;
  border-radius: 8px;
}
.site-nav a:hover {
  color: var(--ink);
  background: var(--surface-alt);
  text-decoration: none;
}
.site-nav a.active {
  color: var(--accent);
  background: var(--accent-soft);
}

.header-actions {
  display: flex;
  align-items: center;
  gap: 10px;
}
.icon-link {
  font-size: 0.88rem;
  color: var(--muted);
  font-weight: 500;
}
.theme-toggle {
  appearance: none;
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--ink);
  padding: 5px 12px;
  border-radius: 8px;
  font-size: 0.85rem;
  font-weight: 500;
  cursor: pointer;
}
.theme-toggle:hover { background: var(--surface-alt); }

.site-main {
  padding-top: 34px;
  padding-bottom: 64px;
  display: flex;
  flex-direction: column;
  gap: 28px;
}

.hero {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 16px;
  padding: 40px 36px;
}
.hero-kicker {
  font-size: 0.8rem;
  text-transform: uppercase;
  letter-spacing: 0.08em;
  color: var(--accent);
  font-weight: 600;
  margin-bottom: 10px;
}
.hero h1 {
  margin: 0 0 12px;
  font-size: clamp(2rem, 4vw, 2.85rem);
  line-height: 1.15;
  letter-spacing: -0.03em;
}
.hero-lead {
  margin: 0 0 24px;
  max-width: 760px;
  color: var(--muted);
  font-size: 1.06rem;
}
.hero-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
}

.btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 9px 16px;
  border-radius: 9px;
  font-size: 0.92rem;
  font-weight: 600;
  border: 1px solid transparent;
}
.btn:hover { text-decoration: none; opacity: 0.92; }
.btn-primary { background: var(--accent); color: #ffffff; }
.btn-secondary { background: var(--surface-alt); color: var(--ink); border-color: var(--border); }
.btn-ghost { background: transparent; color: var(--muted); border-color: var(--border); }

.stats-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(210px, 1fr));
  gap: 14px;
}
.stat-card {
  display: block;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 18px 20px;
  color: var(--ink);
  transition: border-color 0.15s ease;
}
.stat-card:hover { border-color: var(--accent); text-decoration: none; }
.stat-value { font-size: 1.9rem; font-weight: 700; letter-spacing: -0.03em; line-height: 1.1; }
.stat-label { font-weight: 600; margin-top: 6px; font-size: 0.95rem; }
.stat-sub { color: var(--muted); font-size: 0.84rem; margin-top: 3px; }

.panel {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 26px 28px;
}
.subpanel {
  background: var(--surface-alt);
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 16px 18px;
}
.subpanel h3 { margin: 0 0 10px; font-size: 0.96rem; }

.section-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 16px;
}
.section-head h2 { margin: 0; font-size: 1.32rem; letter-spacing: -0.02em; }
.section-head p { margin: 4px 0 0; color: var(--muted); font-size: 0.94rem; }
.text-link { font-size: 0.9rem; font-weight: 600; white-space: nowrap; }

.gates-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(190px, 1fr));
  gap: 12px;
}
.gate-card {
  background: var(--surface-alt);
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 16px;
}
.gate-card h3 { margin: 10px 0 6px; font-size: 0.98rem; }
.gate-card p { margin: 0; color: var(--muted); font-size: 0.87rem; }

.cards-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(250px, 1fr));
  gap: 14px;
}
.cards-grid-2 { grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); }

.card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 20px 22px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.link-card { color: var(--ink); transition: border-color 0.15s ease; }
.link-card:hover { border-color: var(--accent); text-decoration: none; }
.card h2, .card h3 { margin: 0; font-size: 1.08rem; letter-spacing: -0.01em; }
.card p { margin: 0; color: var(--muted); font-size: 0.92rem; }
.card-meta { font-size: 0.82rem; color: var(--muted); display: flex; gap: 6px; align-items: center; }
.card-footer { margin-top: auto; padding-top: 8px; }

.two-col {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(320px, 1fr));
  gap: 18px;
}
.compact-mt { margin-top: 16px; }

.compact-list {
  list-style: none;
  padding: 0;
  margin: 0;
}
.compact-list li + li { border-top: 1px solid var(--border); }
.compact-list a {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 0;
  color: var(--ink);
}
.compact-list a:hover { color: var(--accent); text-decoration: none; }
.compact-list span { color: var(--muted); font-size: 0.84rem; white-space: nowrap; }

.tag-list {
  list-style: none;
  padding: 0;
  margin: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 0.9rem;
}

.page-header {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.page-header h1 {
  margin: 0;
  font-size: clamp(1.6rem, 3.2vw, 2.25rem);
  line-height: 1.2;
  letter-spacing: -0.025em;
}
.page-lead { margin: 0; color: var(--muted); max-width: 820px; }
.breadcrumb { font-size: 0.86rem; color: var(--muted); }
.meta-bar { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
.relations-strip {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 6px;
}

.badge {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 0.78rem;
  font-weight: 600;
  border: 1px solid var(--border);
  white-space: nowrap;
}
.badge-level { background: var(--accent-soft); color: var(--accent); border-color: color-mix(in srgb, var(--accent) 30%, transparent); }
.badge-accepted { background: var(--accepted-bg); color: var(--accepted-ink); border-color: var(--accepted-border); }
.badge-proposed { background: var(--proposed-bg); color: var(--proposed-ink); border-color: var(--proposed-border); }
.badge-neutral { background: var(--surface-alt); color: var(--muted); }
.badge-link { background: var(--surface-alt); color: var(--ink); }
.badge-link:hover { border-color: var(--accent); color: var(--accent); text-decoration: none; }

.chip-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.chip-label { font-size: 0.8rem; color: var(--muted); font-weight: 600; }
.chip-stack { display: flex; flex-wrap: wrap; gap: 5px; }
.code-chip { display: inline-block; }
.code-chip code { font-size: 0.78rem; }

.table-wrap {
  width: 100%;
  overflow-x: auto;
  margin: 12px 0;
}
table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.91rem;
}
th, td {
  text-align: left;
  padding: 11px 12px;
  border-bottom: 1px solid var(--border);
  vertical-align: top;
}
th {
  font-size: 0.8rem;
  text-transform: uppercase;
  letter-spacing: 0.04em;
  color: var(--muted);
  background: var(--surface-alt);
}
.cell-sub { color: var(--muted); font-size: 0.84rem; margin-top: 3px; }
.row-title { color: var(--ink); }
.row-title:hover { color: var(--accent); }

.code-block {
  background: var(--code-bg);
  color: var(--code-ink);
  border-radius: 10px;
  overflow: hidden;
  margin: 14px 0;
  border: 1px solid var(--border);
}
.code-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 7px 14px;
  font-size: 0.78rem;
  font-family: var(--font-mono);
  color: #9aa4b2;
  border-bottom: 1px solid rgba(255, 255, 255, 0.08);
}
.copy-btn {
  appearance: none;
  border: 1px solid rgba(255, 255, 255, 0.16);
  background: transparent;
  color: #d5dce6;
  border-radius: 6px;
  padding: 2px 9px;
  font-size: 0.75rem;
  cursor: pointer;
}
.copy-btn:hover { background: rgba(255, 255, 255, 0.1); }
.code-block pre {
  margin: 0;
  padding: 14px 16px;
  overflow-x: auto;
}
.code-block code {
  background: transparent;
  color: inherit;
  padding: 0;
  font-size: 0.86rem;
  line-height: 1.55;
}

.prose h2 { margin: 26px 0 10px; font-size: 1.32rem; letter-spacing: -0.02em; }
.prose h2:first-child { margin-top: 0; }
.prose h3 { margin: 20px 0 8px; font-size: 1.08rem; }
.prose h4 { margin: 16px 0 6px; font-size: 0.98rem; color: var(--accent); }
.prose p { margin: 0 0 12px; }
.prose ul, .prose ol { margin: 0 0 14px; padding-left: 22px; }
.prose li { margin-bottom: 5px; }
.prose hr { border: 0; border-top: 1px solid var(--border); margin: 22px 0; }
.prose blockquote {
  margin: 14px 0;
  padding: 10px 16px;
  border-left: 3px solid var(--accent);
  background: var(--surface-alt);
  border-radius: 0 8px 8px 0;
}
.prose blockquote p:last-child { margin-bottom: 0; }

.callout {
  margin: 14px 0;
  padding: 12px 16px;
  border-radius: 10px;
  border: 1px solid var(--border);
  background: var(--surface-alt);
}
.callout-title { font-size: 0.78rem; font-weight: 700; letter-spacing: 0.05em; margin-bottom: 4px; color: var(--accent); }
.callout p { margin: 0; }
.task-done { color: var(--accepted-ink); font-weight: 700; }
.task-todo { color: var(--muted); }
.muted { color: var(--muted); font-size: 0.88rem; }

.pager {
  display: flex;
  justify-content: space-between;
  gap: 14px;
  flex-wrap: wrap;
}
.pager-link {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 12px 16px;
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 180px;
  color: var(--ink);
}
.pager-link:hover { border-color: var(--accent); text-decoration: none; }
.pager-link span { font-size: 0.8rem; color: var(--muted); }
.pager-next { text-align: right; margin-left: auto; }

.site-footer {
  border-top: 1px solid var(--border);
  background: var(--surface);
  padding: 20px 0;
  font-size: 0.86rem;
  color: var(--muted);
}
.footer-inner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
  flex-wrap: wrap;
}
.footer-links { display: flex; gap: 14px; flex-wrap: wrap; }

@media (max-width: 720px) {
  .hero { padding: 26px 20px; }
  .panel { padding: 20px 18px; }
  .prose :not(pre) > code { overflow-wrap: anywhere; }
  .container { padding: 0 16px; }
}
`
