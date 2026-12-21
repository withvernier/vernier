"""Generate docs/diagrams/atlas.html from Mermaid sources and atlas-manifest.json.

Requires local mmdc and Chrome/Chromium (auto-detected or via PUPPETEER_EXECUTABLE_PATH).
"""

from __future__ import annotations

from html import escape
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[2]
DIAGRAMS_DIR = ROOT / "docs" / "diagrams"
MANIFEST_PATH = DIAGRAMS_DIR / "atlas-manifest.json"
ATLAS_OUT = DIAGRAMS_DIR / "atlas.html"

CHROME_CANDIDATES = (
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    "/Applications/Chromium.app/Contents/MacOS/Chromium",
    "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
    "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
    "/usr/bin/google-chrome",
    "/usr/bin/chromium",
    "/usr/bin/chromium-browser",
)


def compute_source_sha(root: Path = ROOT) -> str:
    """Compute a deterministic SHA-256 over the manifest, generator, and all source Markdown files."""
    manifest_path = root / "docs" / "diagrams" / "atlas-manifest.json"
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    sources = sorted({c["source_md"] for c in manifest["charts"]})
    h = hashlib.sha256()
    for rel in [
        "docs/diagrams/atlas-manifest.json",
        "docs/print/build_atlas.py",
        *[f"docs/diagrams/{name}" for name in sources],
    ]:
        data = (root / rel).read_bytes()
        h.update(rel.encode("utf-8"))
        h.update(b"\0")
        h.update(data)
        h.update(b"\0")
    return h.hexdigest()[:16]


def find_chrome() -> str:
    env = os.getenv("PUPPETEER_EXECUTABLE_PATH")
    if env and Path(env).is_file():
        return env
    for candidate in CHROME_CANDIDATES:
        if Path(candidate).is_file():
            return candidate
    home = Path.home()
    for base in (home / "Library/Caches/ms-playwright", home / ".cache/puppeteer"):
        if not base.exists():
            continue
        for name in ("chrome-headless-shell", "Google Chrome for Testing", "chrome", "Chromium"):
            for found in base.rglob(name):
                if found.is_file() and os.access(found, os.X_OK):
                    return str(found)
    raise RuntimeError("Не найден Chrome/Chromium для mmdc. Укажите PUPPETEER_EXECUTABLE_PATH.")


def find_mmdc() -> str:
    found = shutil.which("mmdc")
    if found:
        return found
    local = Path.home() / ".local" / "bin" / "mmdc"
    if local.is_file():
        return str(local)
    raise RuntimeError("Не найден mmdc в PATH или ~/.local/bin/mmdc.")


def git_short_head(root: Path = ROOT) -> str:
    try:
        out = subprocess.check_output(
            ["git", "-C", str(root), "rev-parse", "--short=7", "HEAD"],
            text=True,
            stderr=subprocess.DEVNULL,
        ).strip()
        return out or "main"
    except Exception:
        return "main"


def extract_mermaid_blocks(md_text: str) -> list[str]:
    return [m.group(1).strip() for m in re.finditer(r"```mermaid\n(.*?)```", md_text, re.S)]


def extract_section_markdown(md_text: str, heading: str) -> str:
    """Extract the prose/tables/lists under a specific ## heading, omitting Mermaid code blocks."""
    lines = md_text.splitlines()
    start = None
    for idx, line in enumerate(lines):
        if line.strip() == heading.strip():
            start = idx + 1
            break
    if start is None:
        return ""
    body: list[str] = []
    for line in lines[start:]:
        if line.startswith("## "):
            break
        body.append(line)
    section = "\n".join(body)
    section = re.sub(r"```mermaid\n.*?```", "", section, flags=re.S)
    return section.strip()


def inline_md(text: str) -> str:
    out = escape(text)
    out = re.sub(r"`([^`]+)`", r"<code>\1</code>", out)
    out = re.sub(r"\*\*([^*]+)\*\*", r"<strong>\1</strong>", out)
    out = re.sub(
        r"\[([^\]]+)\]\(([^)]+)\)",
        lambda m: f'<a href="{m.group(2)}">{m.group(1)}</a>',
        out,
    )
    return out


def render_md_fragment(md: str) -> str:
    """Minimal safe Markdown renderer for <details> blocks (paragraphs, lists, tables)."""
    if not md:
        return ""
    lines = md.splitlines()
    html_parts: list[str] = []
    i = 0
    while i < len(lines):
        line = lines[i].strip()
        if not line:
            i += 1
            continue
        if line.startswith("|") and i + 1 < len(lines) and re.match(r"^\|[-:| ]+\|$", lines[i + 1].strip()):
            headers = [c.strip() for c in line.strip("|").split("|")]
            i += 2
            rows = []
            while i < len(lines) and lines[i].strip().startswith("|"):
                rows.append([c.strip() for c in lines[i].strip().strip("|").split("|")])
                i += 1
            thead = "".join(f"<th>{inline_md(h)}</th>" for h in headers)
            tbody = "".join(
                "<tr>" + "".join(f"<td>{inline_md(c)}</td>" for c in row) + "</tr>"
                for row in rows
            )
            html_parts.append(f'<div class="tbl-wrap"><table><thead><tr>{thead}</tr></thead><tbody>{tbody}</tbody></table></div>')
            continue
        if line.startswith("- "):
            items = []
            while i < len(lines) and lines[i].strip().startswith("- "):
                items.append(f"<li>{inline_md(lines[i].strip()[2:].strip())}</li>")
                i += 1
            html_parts.append("<ul>" + "".join(items) + "</ul>")
            continue
        if re.match(r"^\d+\.\s+", line):
            items = []
            while i < len(lines) and re.match(r"^\d+\.\s+", lines[i].strip()):
                items.append(f"<li>{inline_md(re.sub(r'^\d+\.\s+', '', lines[i].strip()))}</li>")
                i += 1
            html_parts.append("<ol>" + "".join(items) + "</ol>")
            continue
        para: list[str] = []
        while i < len(lines):
            cur = lines[i].strip()
            if not cur or cur.startswith("|") or cur.startswith("- ") or re.match(r"^\d+\.\s+", cur):
                break
            para.append(cur)
            i += 1
        html_parts.append(f"<p>{inline_md(' '.join(para))}</p>")
    return "\n".join(html_parts)


def namespace_svg(svg: str, chart_id: str) -> tuple[str, int, int]:
    """Ensure every id/url/href inside the SVG is uniquely prefixed with chart_id."""
    svg = re.sub(r"^<\?xml[^>]*>\s*", "", svg).strip()
    # Strip unused FontAwesome CSS (~167 KB per SVG) and any external @import rules.
    def clean_style(match: re.Match[str]) -> str:
        body = match.group(0)
        if ".fa-" in body or "Font Awesome" in body or "fontawesome" in body.lower():
            return ""
        body = re.sub(r"@import\s+url\([^)]*\);?", "", body)
        return body
    svg = re.sub(r"<style[^>]*>.*?</style>", clean_style, svg, flags=re.S)
    svg = svg.replace("my-svg", chart_id)
    # Remove opaque white background from root svg style so dark/light themes apply cleanly.
    svg = re.sub(r"background-color:\s*white;?", "", svg)
    svg = re.sub(r"background-color:\s*#fff(?:fff)?;?", "", svg)

    # Collect every internal id except the root chart_id itself and prefix it.
    ids = set(re.findall(r'\bid="([^"]+)"', svg))
    ids.discard(chart_id)
    # Sort longest first to avoid partial prefix replacement collisions.
    for old_id in sorted(ids, key=len, reverse=True):
        if old_id.startswith(chart_id + "-"):
            continue
        new_id = f"{chart_id}-{old_id}"
        svg = svg.replace(f'id="{old_id}"', f'id="{new_id}"')
        svg = svg.replace(f"url(#{old_id})", f"url(#{new_id})")
        svg = svg.replace(f'href="#{old_id}"', f'href="#{new_id}"')
        svg = svg.replace(f'xlink:href="#{old_id}"', f'xlink:href="#{new_id}"')

    # Deduplicate repeated IDs emitted by Mermaid (e.g. top/bottom actor stick figures).
    seen_ids: dict[str, int] = {}

    def dedup_id(match: re.Match[str]) -> str:
        ident = match.group(1)
        count = seen_ids.get(ident, 0) + 1
        seen_ids[ident] = count
        return match.group(0) if count == 1 else f'id="{ident}-dup{count}"'

    svg = re.sub(r'\bid="([^"]+)"', dedup_id, svg)

    vb = re.search(r'viewBox="([^"]+)"', svg)
    width, height = 900, 500
    if vb:
        parts = [float(x) for x in vb.group(1).split()]
        if len(parts) == 4:
            width, height = max(360, round(parts[2])), max(200, round(parts[3]))
    return svg, width, height


def render_all_svgs(manifest: dict, md_cache: dict[str, str]) -> dict[int, tuple[str, int, int]]:
    mmdc = find_mmdc()
    chrome = find_chrome()
    mermaid_cfg = {
        "theme": "base",
        "flowchart": {"htmlLabels": False, "curve": "basis", "padding": 14},
        "sequence": {"useMaxWidth": False, "actorFontFamily": "Arial", "messageFontFamily": "Arial", "noteFontFamily": "Arial"},
        "themeVariables": {
            "fontFamily": "Arial, sans-serif",
            "fontSize": "16px",
            "primaryColor": "#F4F3F0",
            "primaryTextColor": "#18191C",
            "primaryBorderColor": "#CECCC5",
            "lineColor": "#666870",
            "secondaryColor": "#F5F2FA",
            "tertiaryColor": "#FAF9F6",
            "actorBkg": "#F1F5FA",
            "actorBorder": "#2D5F9A",
            "actorTextColor": "#18191C",
            "signalColor": "#666870",
            "signalTextColor": "#18191C",
            "labelBoxBkgColor": "#FAF9F6",
            "labelBoxBorderColor": "#CECCC5",
            "labelTextColor": "#18191C",
            "noteBkgColor": "#FBF6EC",
            "noteBorderColor": "#8C5A1B",
            "noteTextColor": "#18191C",
        },
    }
    pptr_cfg = {"executablePath": chrome, "args": ["--no-sandbox", "--disable-setuid-sandbox"]}

    with TemporaryDirectory() as tmpdir:
        tmp = Path(tmpdir)
        cfg_path = tmp / "mermaid.json"
        pptr_path = tmp / "pptr.json"
        cfg_path.write_text(json.dumps(mermaid_cfg, ensure_ascii=False), encoding="utf-8")
        pptr_path.write_text(json.dumps(pptr_cfg), encoding="utf-8")

        # Render all charts in a single mmdc / Chromium invocation for speed and reliability.
        bundle_parts: list[str] = []
        order: list[int] = []
        for chart in manifest["charts"]:
            idx = chart["chart_index"]
            blocks = extract_mermaid_blocks(md_cache[chart["source_md"]])
            mmd_src = blocks[chart["mermaid_index"]]
            bundle_parts.append(f"```mermaid\n{mmd_src}\n```")
            order.append(idx)

        bundle_in = tmp / "bundle.md"
        bundle_out = tmp / "out.md"
        bundle_in.write_text("\n\n".join(bundle_parts) + "\n", encoding="utf-8")
        subprocess.run(
            [mmdc, "-p", str(pptr_path), "-c", str(cfg_path), "-b", "transparent", "-i", str(bundle_in), "-o", str(bundle_out), "-e", "svg"],
            check=True,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
            text=True,
        )
        rendered: dict[int, tuple[str, int, int]] = {}
        for pos, idx in enumerate(order, start=1):
            svg_path = tmp / f"out-{pos}.svg"
            rendered[idx] = namespace_svg(svg_path.read_text(encoding="utf-8"), f"chart{idx}")
        return rendered


CSS = r"""
:root {
  color-scheme: light;
  --ui-window: #faf9f6;
  --ui-paper: #ffffff;
  --ui-panel: #f4f3f0;
  --ui-field: #f4f3f0;
  --ui-hover: #eceae4;
  --ui-line: #e5e3de;
  --ui-focus: #f1f5f6;
  --ui-ink: #18191c;
  --ui-copy: #3f4046;
  --ui-muted: #666870;
  --ui-selected: #18191c;
  --ui-link: #2e5b94;
  --ui-positive: #3e5c4e;
  --ui-positive-bg: #f2f5f3;
  --ui-wait: #8c5a1b;
  --ui-wait-bg: #fbf6ec;
  --ui-model: #5b3e96;
  --ui-model-bg: #f5f2fa;
  --ui-archive-bg: #f4f3f0;
  --ui-action: #18191c;
  --svg-node-bg: #ffffff;
  --svg-node-border: #8e959e;
  --svg-actor-bg: #f1f5fa;
  --svg-actor-border: #2d5f9a;
  --svg-cluster-bg: #faf9f6;
  --svg-cluster-border: #ceccc5;
  --svg-edge: #666870;
  --svg-edge-bg: #ffffff;
  --svg-ink: #18191c;
  --svg-actor-line: #9c9a94;
  --svg-note-bg: #fbf6ec;
  --svg-note-border: #8c5a1b;
}
html[data-theme="dark"] {
  color-scheme: dark;
  --ui-window: #161618;
  --ui-paper: #1e1e21;
  --ui-panel: #252529;
  --ui-field: #2a2a2f;
  --ui-hover: #323238;
  --ui-line: #36363c;
  --ui-focus: #262a2e;
  --ui-ink: #f5f4f0;
  --ui-copy: #d8d5ce;
  --ui-muted: #9c9a94;
  --ui-selected: #f5f4f0;
  --ui-link: #8ab4e8;
  --ui-positive: #86b39b;
  --ui-positive-bg: #1d2923;
  --ui-wait: #e0b973;
  --ui-wait-bg: #302618;
  --ui-model: #bfb0e8;
  --ui-model-bg: #261e3b;
  --ui-archive-bg: #2a2a2f;
  --ui-action: #f5f4f0;
  --svg-node-bg: #232428;
  --svg-node-border: #6e737d;
  --svg-actor-bg: #1d2736;
  --svg-actor-border: #689cd2;
  --svg-cluster-bg: #222226;
  --svg-cluster-border: #3e3e46;
  --svg-edge: #9c9a94;
  --svg-edge-bg: #1e1e21;
  --svg-ink: #f5f4f0;
  --svg-actor-line: #566678;
  --svg-note-bg: #332a1d;
  --svg-note-border: #b58d3d;
}
*{box-sizing:border-box}
html{scroll-padding-top:76px;scroll-behavior:smooth}
body{margin:0;color:var(--ui-ink);background:var(--ui-window);font:16px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}
a{color:var(--ui-link);text-decoration:none}
a:hover{text-decoration:underline}
:is(a,button,input,summary,.figure):focus-visible{outline:2.5px solid var(--ui-link);outline-offset:2px}
header{position:sticky;top:0;background:var(--ui-paper);z-index:20;border-bottom:1px solid var(--ui-line)}
.header-inner,.layout{max-width:1660px;margin:auto;display:flex}
.header-inner{gap:12px;align-items:center;padding:11px 24px;font-size:14px;flex-wrap:wrap}
.brand{margin-right:auto;letter-spacing:-.35px;font-size:16.5px;font-weight:700;display:flex;align-items:center;gap:8px}
.brand span{color:var(--ui-muted);font-weight:500}
.search-wrap{position:relative;flex:0 1 300px;min-width:190px}
.search-wrap input{width:100%;padding:7px 34px 7px 12px;border-radius:8px;border:1px solid var(--ui-line);background:var(--ui-field);color:var(--ui-ink);font:inherit;font-size:13.5px}
.search-wrap kbd{position:absolute;right:8px;top:50%;transform:translateY(-50%);font:600 11px ui-monospace,monospace;padding:1px 5px;border-radius:4px;border:1px solid var(--ui-line);color:var(--ui-muted);background:var(--ui-paper);pointer-events:none}
.hdr-links{display:flex;gap:12px;align-items:center}
.btn{appearance:none;border:1px solid var(--ui-line);background:var(--ui-paper);color:var(--ui-ink);font:500 13px/1 inherit;padding:7px 11px;border-radius:8px;cursor:pointer;display:inline-flex;align-items:center;gap:6px}
.btn:hover{background:var(--ui-hover);border-color:var(--ui-link);text-decoration:none}
.btn.primary{background:var(--ui-action);color:#fff;border-color:var(--ui-action)}
.btn.primary:hover{opacity:.92}
aside{background:var(--ui-panel);width:292px;flex:none;padding:16px 14px 28px;position:sticky;top:56px;height:calc(100vh - 56px);overflow:auto;border-right:1px solid var(--ui-line)}
.progress-track{height:3px;border-radius:2px;background:var(--ui-line);margin:0 6px 14px;overflow:hidden}
.progress-fill{height:100%;width:0;background:var(--ui-action);transition:width .15s ease}
.filter-block{margin:0 4px 12px}
.filter-label{font-size:11px;font-weight:700;text-transform:uppercase;letter-spacing:.06em;color:var(--ui-muted);margin:0 0 6px}
.chips{display:flex;flex-wrap:wrap;gap:5px}
.chip{appearance:none;border:1px solid var(--ui-line);background:var(--ui-paper);color:var(--ui-copy);font:500 12px/1.2 inherit;padding:4px 8px;border-radius:999px;cursor:pointer;display:inline-flex;align-items:center;gap:4px}
.chip:hover{background:var(--ui-hover)}
.chip[aria-pressed="true"]{background:var(--ui-action);color:#fff;border-color:var(--ui-action)}
.chip small{opacity:.8;font-variant-numeric:tabular-nums}
.active-c4{display:none;align-items:center;gap:6px;padding:6px 10px;border-radius:8px;background:var(--ui-focus);color:var(--ui-selected);font-size:12.5px;margin:0 4px 10px}
.active-c4.show{display:flex}
.active-c4 button{margin-left:auto;border:0;background:transparent;color:inherit;cursor:pointer;font-weight:700}
nav a,nav b{display:block;padding:5px 9px;font-size:13.5px;color:var(--ui-copy);border-radius:7px}
nav b{font-size:11.5px;color:var(--ui-muted);margin-top:12px;text-transform:uppercase;letter-spacing:.04em}
nav a:hover,nav a[aria-current="location"]{background:var(--ui-focus);color:var(--ui-selected);text-decoration:none}
nav a.hidden-item{display:none}
nav span{font-variant-numeric:tabular-nums;margin-right:7px;color:var(--ui-muted);font-size:12px}
main{min-width:0;flex:1;padding:0 36px 48px}
#top{padding:30px 0 26px}
.meta-line{display:flex;gap:10px;align-items:center;flex-wrap:wrap;font-size:13px;color:var(--ui-muted);font-family:ui-monospace,monospace}
h1,h2,h3{letter-spacing:-.03em;line-height:1.18;margin:10px 0}
h1{font-size:clamp(28px,3.4vw,44px)}
h2{font-size:clamp(22px,2.2vw,30px)}
h3{font-size:17.5px;margin-top:6px;color:var(--ui-muted);font-weight:500}
p{margin:8px 0 14px;max-width:82ch;color:var(--ui-copy)}
.journey{display:grid;grid-template-columns:repeat(auto-fit,minmax(138px,1fr));gap:8px;margin:20px 0 18px}
.j-step{display:block;padding:10px 12px;border-radius:10px;background:var(--ui-paper);border:1px solid var(--ui-line);color:var(--ui-ink);transition:border-color .15s,transform .15s}
.j-step:hover{border-color:var(--ui-link);transform:translateY(-1px);text-decoration:none}
.j-step strong{display:block;font-size:13.5px;margin-bottom:2px}
.j-step span{display:block;font-size:12px;color:var(--ui-muted)}
.refs{display:flex;gap:14px;align-items:center;flex-wrap:wrap;font-size:14px}
.refs a{font-weight:550}
.empty-filter{display:none;padding:28px;border-radius:12px;background:var(--ui-paper);border:1px dashed var(--ui-line);text-align:center;color:var(--ui-muted);margin:18px 0}
.empty-filter.show{display:block}
article{background:var(--ui-paper);border:1px solid var(--ui-line);border-radius:14px;padding:22px 24px 20px;margin:18px 0}
article.hidden-item{display:none}
.card-top{display:flex;gap:10px;align-items:center;flex-wrap:wrap;margin-bottom:6px}
.tag{font-size:13px;font-weight:600;color:var(--ui-muted);display:inline-flex;gap:8px;align-items:center}
.pill{font-size:11.5px;border-radius:6px;padding:2px 8px;font-weight:600}
.pill.live{background:var(--ui-positive-bg);color:var(--ui-positive)}
.pill.part{background:var(--ui-wait-bg);color:var(--ui-wait)}
.pill.model{background:var(--ui-model-bg);color:var(--ui-model)}
.pill.archive{background:var(--ui-archive-bg);color:var(--ui-muted)}
.c4-row{display:flex;gap:5px;flex-wrap:wrap;margin-left:auto}
.c4-chip{appearance:none;border:1px solid var(--ui-line);background:var(--ui-panel);color:var(--ui-muted);font:500 11.5px ui-monospace,monospace;padding:2px 7px;border-radius:6px;cursor:pointer}
.c4-chip:hover,.c4-chip.active{border-color:var(--ui-link);color:var(--ui-link);background:var(--ui-focus)}
.figure-wrap{position:relative;margin:16px 0}
.figure-bar{display:flex;justify-content:flex-end;gap:8px;margin-bottom:6px}
.figure{overflow:auto;border:1px solid var(--ui-line);border-radius:12px;padding:16px 10px;background:var(--ui-paper);cursor:zoom-in}
.canvas{margin:auto}
.figure svg{width:100%!important;max-width:none!important;height:auto!important;display:block}
/* Theme-aware Mermaid SVG overrides */
article svg .node rect,article svg .node circle,article svg .node ellipse,article svg .node polygon,article svg .node path,
#lightbox svg .node rect,#lightbox svg .node circle,#lightbox svg .node ellipse,#lightbox svg .node polygon,#lightbox svg .node path{fill:var(--svg-node-bg)!important;stroke:var(--svg-node-border)!important}
article svg .cluster rect,#lightbox svg .cluster rect{fill:var(--svg-cluster-bg)!important;stroke:var(--svg-cluster-border)!important}
article svg .actor,#lightbox svg .actor{fill:var(--svg-actor-bg)!important;stroke:var(--svg-actor-border)!important}
article svg .note,#lightbox svg .note{fill:var(--svg-note-bg)!important;stroke:var(--svg-note-border)!important}
article svg text,article svg tspan,article svg .label,article svg .nodeLabel,article svg .cluster-label text,article svg .messageText,article svg .loopText,article svg .actor-box,
#lightbox svg text,#lightbox svg tspan,#lightbox svg .label,#lightbox svg .nodeLabel,#lightbox svg .cluster-label text,#lightbox svg .messageText,#lightbox svg .loopText,#lightbox svg .actor-box{fill:var(--svg-ink)!important;color:var(--svg-ink)!important}
article svg .flowchart-link,article svg .messageLine0,article svg .messageLine1,article svg .loopLine,
#lightbox svg .flowchart-link,#lightbox svg .messageLine0,#lightbox svg .messageLine1,#lightbox svg .loopLine{stroke:var(--svg-edge)!important}
article svg .marker,article svg .arrowheadPath,article svg #arrowhead path,
#lightbox svg .marker,#lightbox svg .arrowheadPath{fill:var(--svg-edge)!important;stroke:var(--svg-edge)!important}
article svg .edgeLabel rect,article svg .labelBkg,article svg .labelBox,
#lightbox svg .edgeLabel rect,#lightbox svg .labelBkg,#lightbox svg .labelBox{fill:var(--svg-edge-bg)!important;opacity:1!important;fill-opacity:1!important;stroke:var(--svg-cluster-border)!important}
article svg .messageText,article svg .loopText,#lightbox svg .messageText,#lightbox svg .loopText{paint-order:stroke;stroke:var(--svg-edge-bg)!important;stroke-width:3.5px!important;stroke-linejoin:round}
article svg .actor-line,#lightbox svg .actor-line{stroke:var(--svg-actor-line)!important;stroke-dasharray:5 4!important}
.try-box{margin:14px 0 10px;padding:12px 14px;border-radius:10px;background:var(--ui-panel);border:1px solid var(--ui-line);display:flex;gap:10px;align-items:center;flex-wrap:wrap}
.try-title{font-size:12px;font-weight:700;text-transform:uppercase;letter-spacing:.05em;color:var(--ui-muted);margin-right:4px}
.cmd-chip{appearance:none;border:1px solid var(--ui-line);background:var(--ui-paper);color:var(--ui-ink);font:12.5px/1.3 ui-monospace,monospace;padding:5px 9px;border-radius:7px;cursor:pointer;display:inline-flex;align-items:center;gap:6px;max-width:100%;overflow-wrap:anywhere;text-align:left}
.cmd-chip:hover{border-color:var(--ui-link);background:var(--ui-hover)}
.cmd-chip.copied{border-color:var(--ui-positive);color:var(--ui-positive)}
.try-mail{margin-left:auto;font-size:13px;font-weight:600}
details.more{margin-top:12px;border-top:1px solid var(--ui-line);padding-top:10px}
details.more summary{cursor:pointer;font-size:13.5px;font-weight:600;color:var(--ui-link);list-style:none;display:inline-flex;align-items:center;gap:6px}
details.more summary::-webkit-details-marker{display:none}
details.more summary::before{content:"▸";transition:transform .15s}
details.more[open] summary::before{transform:rotate(90deg)}
.more-body{margin-top:10px;font-size:14.5px;color:var(--ui-copy)}
.more-body ul,.more-body ol{padding-left:20px;margin:8px 0}
.more-body li{margin:4px 0}
.tbl-wrap{overflow:auto;margin:10px 0}
.more-body table{border-collapse:collapse;width:100%;font-size:13.5px}
.more-body th,.more-body td{border:1px solid var(--ui-line);padding:6px 10px;text-align:left;vertical-align:top}
.more-body th{background:var(--ui-panel);font-weight:600}
footer.card-foot{display:flex;gap:14px;align-items:center;flex-wrap:wrap;margin-top:14px;padding-top:10px;border-top:1px solid var(--ui-line);font-size:13px;color:var(--ui-muted)}
footer.card-foot a:first-child{margin-right:auto}
code{font:13.5px/1.5 ui-monospace,monospace;background:var(--ui-field);padding:1px 5px;border-radius:5px;overflow-wrap:anywhere}
#archive-section{margin-top:28px;border:1px solid var(--ui-line);border-radius:14px;background:var(--ui-panel);padding:14px 18px}
#archive-section > summary{cursor:pointer;font-size:16px;font-weight:700;color:var(--ui-ink);display:flex;align-items:center;gap:10px;list-style:none}
#archive-section > summary::-webkit-details-marker{display:none}
#archive-section > summary::before{content:"▸";color:var(--ui-muted);transition:transform .15s}
#archive-section[open] > summary::before{transform:rotate(90deg)}
#archive-section > summary small{font-weight:400;color:var(--ui-muted);font-size:13px}
dialog#lightbox{width:96vw;height:94vh;max-width:none;max-height:none;padding:0;border:1px solid var(--ui-line);border-radius:14px;background:var(--ui-paper);color:var(--ui-ink)}
dialog#lightbox::backdrop{background:rgba(10,16,24,.72)}
.lb-shell{display:flex;flex-direction:column;height:100%}
.lb-head{display:flex;gap:8px;align-items:center;padding:10px 14px;border-bottom:1px solid var(--ui-line);background:var(--ui-panel)}
.lb-head strong{margin-right:auto;font-size:15px}
.lb-stage{flex:1;overflow:auto;padding:24px;display:flex;align-items:flex-start;justify-content:center;cursor:grab;background:var(--ui-paper)}
.lb-stage.grabbing{cursor:grabbing}
.lb-inner{transform-origin:top center;transition:transform .12s ease}
.lb-inner svg{display:block;max-width:none!important}
@media(max-width:1020px){
  .layout{display:block}
  aside{width:auto;height:auto;position:static;border-right:0;border-bottom:1px solid var(--ui-line)}
  main{padding:0 16px 36px}
  .wide{display:none}
}
@media print{
  header,aside,footer.card-foot,.figure-bar,.try-box,.journey,#lightbox{display:none!important}
  body{background:#fff;color:#111;font-size:11pt}
  .layout{display:block}
  main{padding:0}
  article{break-inside:avoid;border:0;border-top:1px solid #ccc;border-radius:0;padding:16px 0}
  .figure{overflow:visible;border:0;padding:0}
  .figure svg{max-height:155mm}
  details.more, #archive-section{display:block}
}
"""

SCRIPT = r"""
(() => {
  const root = document.documentElement;
  const themeBtn = document.getElementById('theme-toggle');
  const saved = localStorage.getItem('vernier-atlas-theme');
  const sysDark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
  function applyTheme(mode) {
    root.setAttribute('data-theme', mode);
    themeBtn.textContent = mode === 'dark' ? 'Светлая тема' : 'Тёмная тема';
    themeBtn.setAttribute('aria-pressed', String(mode === 'dark'));
  }
  applyTheme(saved || (sysDark ? 'dark' : 'light'));
  themeBtn.addEventListener('click', () => {
    const next = root.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
    localStorage.setItem('vernier-atlas-theme', next);
    applyTheme(next);
  });

  const articles = Array.from(document.querySelectorAll('article[data-status]'));
  const navLinks = Array.from(document.querySelectorAll('aside nav a[href^="#s"]'));
  const searchInput = document.getElementById('atlas-search');
  const roleBtns = Array.from(document.querySelectorAll('[data-filter-role]'));
  const statusBtns = Array.from(document.querySelectorAll('[data-filter-status]'));
  const c4Banner = document.getElementById('active-c4');
  const c4Label = document.getElementById('active-c4-name');
  const c4Clear = document.getElementById('clear-c4');
  const emptyBox = document.getElementById('empty-filter');
  const archiveDetails = document.getElementById('archive-section');
  const progressFill = document.getElementById('progress-fill');

  let state = { role: 'all', status: 'all', c4: '', q: '' };

  function applyFilters() {
    const q = state.q.trim().toLowerCase();
    let shown = 0;
    let shownArchive = 0;
    for (const art of articles) {
      const roles = (art.dataset.roles || '').split(',');
      const comps = (art.dataset.c4 || '').split(',');
      const st = art.dataset.status || '';
      const hay = (art.dataset.search || '').toLowerCase();
      const ok =
        (state.role === 'all' || roles.includes(state.role)) &&
        (state.status === 'all' || st === state.status) &&
        (!state.c4 || comps.includes(state.c4)) &&
        (!q || hay.includes(q));
      art.classList.toggle('hidden-item', !ok);
      if (ok) {
        shown++;
        if (st === 'archive') shownArchive++;
      }
      const link = document.querySelector(`aside nav a[href="#${art.id}"]`);
      if (link) link.classList.toggle('hidden-item', !ok);
    }
    if (archiveDetails && (state.status === 'archive' || state.role === 'arch' || (q && shownArchive > 0))) {
      archiveDetails.open = true;
    }
    c4Banner.classList.toggle('show', !!state.c4);
    c4Label.textContent = state.c4;
    document.querySelectorAll('.c4-chip').forEach(btn => {
      btn.classList.toggle('active', btn.dataset.c4Chip === state.c4);
    });
    emptyBox.classList.toggle('show', shown === 0);
  }

  roleBtns.forEach(btn => btn.addEventListener('click', () => {
    state.role = btn.dataset.filterRole;
    roleBtns.forEach(b => b.setAttribute('aria-pressed', String(b === btn)));
    applyFilters();
  }));
  statusBtns.forEach(btn => btn.addEventListener('click', () => {
    const val = btn.dataset.filterStatus;
    state.status = state.status === val ? 'all' : val;
    statusBtns.forEach(b => b.setAttribute('aria-pressed', String(b.dataset.filterStatus === state.status)));
    applyFilters();
  }));
  document.querySelectorAll('.c4-chip').forEach(btn => btn.addEventListener('click', () => {
    const val = btn.dataset.c4Chip;
    state.c4 = state.c4 === val ? '' : val;
    applyFilters();
  }));
  c4Clear.addEventListener('click', () => { state.c4 = ''; applyFilters(); });
  document.getElementById('reset-filters').addEventListener('click', () => {
    state = { role: 'all', status: 'all', c4: '', q: '' };
    searchInput.value = '';
    roleBtns.forEach(b => b.setAttribute('aria-pressed', String(b.dataset.filterRole === 'all')));
    statusBtns.forEach(b => b.setAttribute('aria-pressed', 'false'));
    applyFilters();
  });
  searchInput.addEventListener('input', () => { state.q = searchInput.value; applyFilters(); });
  window.addEventListener('keydown', e => {
    if (e.key === '/' && document.activeElement !== searchInput && !document.getElementById('lightbox').open) {
      e.preventDefault();
      searchInput.focus();
    } else if (e.key === 'Escape' && document.activeElement === searchInput) {
      searchInput.value = '';
      state.q = '';
      applyFilters();
      searchInput.blur();
    }
  });

  function ensureTargetVisible(hash) {
    if (!hash || !hash.startsWith('#s')) return;
    const target = document.getElementById(hash.slice(1));
    if (!target) return;
    if (target.closest('#archive-section')) archiveDetails.open = true;
    if (target.classList.contains('hidden-item')) {
      state = { role: 'all', status: 'all', c4: '', q: '' };
      searchInput.value = '';
      roleBtns.forEach(b => b.setAttribute('aria-pressed', String(b.dataset.filterRole === 'all')));
      statusBtns.forEach(b => b.setAttribute('aria-pressed', 'false'));
      applyFilters();
    }
  }
  window.addEventListener('hashchange', () => ensureTargetVisible(location.hash));
  ensureTargetVisible(location.hash);

  function setActiveNav(id) {
    const hash = id ? '#' + id : '#top';
    document.querySelectorAll('aside nav a').forEach(a => {
      if (a.getAttribute('href') === hash) a.setAttribute('aria-current', 'location');
      else a.removeAttribute('aria-current');
    });
  }
  if ('IntersectionObserver' in window) {
    const io = new IntersectionObserver(entries => {
      const visible = entries.filter(e => e.isIntersecting).sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top);
      if (visible.length) setActiveNav(visible[0].target.id);
    }, { rootMargin: '-80px 0px -60% 0px', threshold: 0.05 });
    articles.forEach(a => io.observe(a));
  }
  window.addEventListener('scroll', () => {
    const max = document.documentElement.scrollHeight - window.innerHeight;
    const pct = max > 0 ? Math.min(100, Math.max(0, (window.scrollY / max) * 100)) : 0;
    progressFill.style.width = pct.toFixed(1) + '%';
  }, { passive: true });

  document.querySelectorAll('.cmd-chip').forEach(btn => btn.addEventListener('click', async () => {
    const cmd = btn.dataset.cmd || '';
    try {
      await navigator.clipboard.writeText(cmd);
      const orig = btn.textContent;
      btn.classList.add('copied');
      btn.textContent = 'Скопировано: ' + cmd;
      setTimeout(() => { btn.classList.remove('copied'); btn.textContent = orig; }, 1400);
    } catch {}
  }));

  const lb = document.getElementById('lightbox');
  const lbTitle = document.getElementById('lb-title');
  const lbInner = document.getElementById('lb-inner');
  const lbStage = document.getElementById('lb-stage');
  let zoom = 1;
  function setZoom(z) {
    zoom = Math.min(3, Math.max(0.4, z));
    lbInner.style.transform = `scale(${zoom})`;
    document.getElementById('lb-zoom-val').textContent = Math.round(zoom * 100) + '%';
  }
  function openLightbox(art) {
    const svg = art.querySelector('.figure svg');
    if (!svg) return;
    lbTitle.textContent = art.querySelector('h2').textContent;
    lbInner.innerHTML = '';
    const clone = svg.cloneNode(true);
    clone.removeAttribute('id');
    clone.querySelectorAll('[id]').forEach(el => el.removeAttribute('id'));
    lbInner.appendChild(clone);
    setZoom(1);
    lb.showModal();
    lbStage.scrollTo(0, 0);
  }
  articles.forEach(art => {
    const fig = art.querySelector('.figure');
    const expand = art.querySelector('.expand-btn');
    if (fig) fig.addEventListener('click', () => openLightbox(art));
    if (expand) expand.addEventListener('click', () => openLightbox(art));
  });
  document.getElementById('lb-in').addEventListener('click', () => setZoom(zoom + 0.25));
  document.getElementById('lb-out').addEventListener('click', () => setZoom(zoom - 0.25));
  document.getElementById('lb-reset').addEventListener('click', () => setZoom(1));
  document.getElementById('lb-fit').addEventListener('click', () => {
    const svg = lbInner.querySelector('svg');
    if (!svg) return;
    const vb = (svg.getAttribute('viewBox') || '').split(/\s+/).map(Number);
    if (vb.length === 4 && vb[2] > 0) setZoom((lbStage.clientWidth - 48) / vb[2]);
  });
  document.getElementById('lb-close').addEventListener('click', () => lb.close());
  lb.addEventListener('click', e => { if (e.target === lb) lb.close(); });
  let drag = null;
  lbStage.addEventListener('mousedown', e => {
    drag = { x: e.clientX, y: e.clientY, sx: lbStage.scrollLeft, sy: lbStage.scrollTop };
    lbStage.classList.add('grabbing');
  });
  window.addEventListener('mousemove', e => {
    if (!drag) return;
    lbStage.scrollLeft = drag.sx - (e.clientX - drag.x);
    lbStage.scrollTop = drag.sy - (e.clientY - drag.y);
  });
  window.addEventListener('mouseup', () => { drag = null; lbStage.classList.remove('grabbing'); });
})();
"""


def build(root: Path = ROOT) -> Path:
    manifest = json.loads((root / "docs" / "diagrams" / "atlas-manifest.json").read_text(encoding="utf-8"))
    source_sha = compute_source_sha(root)
    rev = git_short_head(root)

    md_cache: dict[str, str] = {}
    for c in manifest["charts"]:
        name = c["source_md"]
        if name not in md_cache:
            md_cache[name] = (root / "docs" / "diagrams" / name).read_text(encoding="utf-8")

    svgs = render_all_svgs(manifest, md_cache)
    total = len(manifest["charts"])

    status_counts = {"live": 0, "part": 0, "model": 0, "archive": 0}
    for c in manifest["charts"]:
        status_counts[c["status"]] = status_counts.get(c["status"], 0) + 1

    # Build sidebar navigation grouped in visual order (working cycle first, archive last).
    nav_parts = ['<a href="#top" aria-current="location">Обзор и карта пути</a>']
    for grp in manifest["groups"]:
        nav_parts.append(f'<b>{escape(grp["title"])}</b>')
        for c in manifest["charts"]:
            if c["group"] == grp["id"]:
                nav_parts.append(f'<a href="#{c["id"]}"><span>{c["num"]}</span>{escape(c["title"])}</a>')

    journey_html = "\n".join(
        f'<a class="j-step" href="#{j["target"]}"><strong>{escape(j["label"])}</strong><span>{escape(j["sub"])}</span></a>'
        for j in manifest["journey"]
    )

    def render_article(c: dict, next_chart: dict | None) -> str:
        idx = c["chart_index"]
        svg, w, _ = svgs[idx]
        min_w = min(max(520, round(w * 0.78)), 1080)
        max_w = max(w, 640)
        c4_chips = "".join(
            f'<button type="button" class="c4-chip" data-c4-chip="{escape(comp)}" title="Фильтр по компоненту {escape(comp)}">{escape(comp)}</button>'
            for comp in c["components"]
        )
        try_html = ""
        if c["try_commands"] or c["mail_link"]:
            cmds = "".join(
                f'<button type="button" class="cmd-chip" data-cmd="{escape(cmd)}" title="Нажмите, чтобы скопировать">{escape(cmd)}</button>'
                for cmd in c["try_commands"]
            )
            mail = (
                f'<a class="try-mail" href="{escape(c["mail_link"])}" target="_blank" rel="noreferrer">{escape(c["mail_label"])} ↗</a>'
                if c["mail_link"]
                else ""
            )
            try_html = f'<div class="try-box"><span class="try-title">Проверить у себя</span>{cmds}{mail}</div>'

        details_md = extract_section_markdown(md_cache[c["source_md"]], c["details_heading"])
        details_body = render_md_fragment(details_md)
        details_html = (
            f'<details class="more"><summary>Подробности из документации</summary><div class="more-body">{details_body}</div></details>'
            if details_body
            else ""
        )

        search_blob = " ".join([
            c["num"], c["title"], c["question"], c["summary"],
            " ".join(c["components"]), " ".join(c["try_commands"]),
        ])
        next_link = (
            f'<a href="#{next_chart["id"]}">Далее · {escape(next_chart["title"])}</a>'
            if next_chart
            else '<a href="#top">К началу</a>'
        )
        return (
            f'<article id="{c["id"]}" aria-labelledby="title{idx}" '
            f'data-status="{c["status"]}" data-roles="{",".join(c["roles"])}" '
            f'data-c4="{",".join(c["components"])}" data-search="{escape(search_blob)}">\n'
            f'<div class="card-top">'
            f'<div class="tag">{c["num"]} / {total} <span class="pill {c["status"]}">{escape(c["status_label"])}</span></div>'
            f'<div class="c4-row">{c4_chips}</div>'
            f'</div>\n'
            f'<h2 id="title{idx}">{escape(c["title"])}</h2>'
            f'<h3>{escape(c["question"])}</h3>'
            f'<p>{escape(c["summary"])}</p>\n'
            f'<div class="figure-wrap">'
            f'<div class="figure-bar"><button type="button" class="btn expand-btn">Развернуть схему</button></div>'
            f'<div class="figure" tabindex="0" role="region" aria-label="Схема {int(c["num"])}. {escape(c["title"])}">'
            f'<div class="canvas" style="min-width:{min_w}px;max-width:{max_w}px">\n{svg}\n</div></div></div>\n'
            f'{try_html}\n{details_html}\n'
            f'<footer class="card-foot">'
            f'<a href="{escape(c["source_md"])}">Исходник Markdown</a>'
            f'<a href="#contents">Содержание</a>'
            f'{next_link}'
            f'</footer></article>'
        )

    main_charts = [c for c in manifest["charts"] if c["group"] != "archive"]
    arch_charts = [c for c in manifest["charts"] if c["group"] == "archive"]

    main_articles = "\n".join(
        render_article(c, main_charts[i + 1] if i + 1 < len(main_charts) else (arch_charts[0] if arch_charts else None))
        for i, c in enumerate(main_charts)
    )
    arch_articles = "\n".join(
        render_article(c, arch_charts[i + 1] if i + 1 < len(arch_charts) else None)
        for i, c in enumerate(arch_charts)
    )

    html = f"""<!doctype html>
<html lang="ru" data-source-sha="{source_sha}"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{escape(manifest["title"])}</title>
<style>{CSS}</style>
</head>
<body>
<header><div class="header-inner">
  <div class="brand">Vernier <span class="wide">/ Атлас</span></div>
  <div class="search-wrap"><input id="atlas-search" type="search" placeholder="Поиск схем, команд, C4…" aria-label="Поиск по атласу"><kbd>/</kbd></div>
  <div class="hdr-links">
    <button type="button" class="btn" id="theme-toggle" aria-pressed="false">Тёмная тема</button>
    <a class="btn" href="../c4.html">C4</a>
    <a class="btn" href="../../output/pdf/vernier-atlas.pdf">PDF</a>
  </div>
</div></header>
<div class="layout">
<aside id="contents">
  <div class="progress-track" aria-hidden="true"><div class="progress-fill" id="progress-fill"></div></div>
  <div class="filter-block">
    <div class="filter-label">Роль</div>
    <div class="chips">
      <button type="button" class="chip" data-filter-role="all" aria-pressed="true">Все <small>{total}</small></button>
      <button type="button" class="chip" data-filter-role="dev" aria-pressed="false">Разработчик</button>
      <button type="button" class="chip" data-filter-role="agent" aria-pressed="false">Агент</button>
      <button type="button" class="chip" data-filter-role="arch" aria-pressed="false">Архитектура</button>
    </div>
  </div>
  <div class="filter-block">
    <div class="filter-label">Статус</div>
    <div class="chips">
      <button type="button" class="chip" data-filter-status="live" aria-pressed="false">Работает <small>{status_counts["live"]}</small></button>
      <button type="button" class="chip" data-filter-status="part" aria-pressed="false">Частично <small>{status_counts["part"]}</small></button>
      <button type="button" class="chip" data-filter-status="model" aria-pressed="false">Модель <small>{status_counts["model"]}</small></button>
      <button type="button" class="chip" data-filter-status="archive" aria-pressed="false">Архив <small>{status_counts["archive"]}</small></button>
    </div>
  </div>
  <div class="active-c4" id="active-c4">Компонент C4: <strong id="active-c4-name"></strong><button type="button" id="clear-c4" aria-label="Сбросить фильтр C4">×</button></div>
  <nav aria-label="Схемы">
    {"".join(nav_parts)}
  </nav>
</aside>
<main>
<section id="top">
  <div class="meta-line"><span>15 декабря 2026</span><span>·</span><span>main · {escape(rev)}</span><span>·</span><span>SSOT {source_sha[:8]}</span></div>
  <h1>{escape(manifest["hero_title"])}</h1>
  <p>{escape(manifest["hero_lead"])}</p>
  <div class="journey" aria-label="Сквозной маршрут работы">{journey_html}</div>
  <div class="refs">
    <a href="../../output/pdf/vernier-presentation.pdf">Презентация 16:9 (PDF)</a>
    <a href="../../output/pdf/vernier-work-context.pdf">Как работает агент (PDF)</a>
    <a href="../../output/pdf/vernier-data-model.pdf">Модель данных (PDF)</a>
    <a href="../c4.html">Интерактивная карта C4</a>
    <a href="../architecture/c4.md">Архитектура Vernier</a>
  </div>
</section>
<div class="empty-filter" id="empty-filter">
  <p>По выбранным фильтрам схем не найдено.</p>
  <button type="button" class="btn primary" id="reset-filters">Сбросить фильтры</button>
</div>
{main_articles}
<details id="archive-section">
  <summary>Исходный CTX (архив 653af718) <small>4 схемы для сравнения с прежней системой · якоря #s0–#s3 сохранены</small></summary>
  {arch_articles}
</details>
</main>
</div>
<dialog id="lightbox" aria-label="Просмотр схемы">
  <div class="lb-shell">
    <div class="lb-head">
      <strong id="lb-title"></strong>
      <button type="button" class="btn" id="lb-out">−</button>
      <span id="lb-zoom-val" style="min-width:44px;text-align:center;font-size:13px">100%</span>
      <button type="button" class="btn" id="lb-in">+</button>
      <button type="button" class="btn" id="lb-reset">100%</button>
      <button type="button" class="btn" id="lb-fit">По ширине</button>
      <button type="button" class="btn primary" id="lb-close">Закрыть</button>
    </div>
    <div class="lb-stage" id="lb-stage"><div class="lb-inner" id="lb-inner"></div></div>
  </div>
</dialog>
<script>{SCRIPT}</script>
</body></html>
"""
    out = root / "docs" / "diagrams" / "atlas.html"
    out.write_text(html, encoding="utf-8")
    return out


if __name__ == "__main__":
    out_path = build()
    print("Built:", out_path, f"({out_path.stat().st_size:,} bytes)")
