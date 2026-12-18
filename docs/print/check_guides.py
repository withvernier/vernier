"""Check the local atlas, its SSOT freshness, navigation and the printable guides using Poppler."""

from html.parser import HTMLParser
import json
from pathlib import Path
import subprocess
import sys
from urllib.parse import unquote, urlsplit
from xml.etree import ElementTree

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from build_atlas import compute_source_sha  # noqa: E402

root = Path(__file__).resolve().parents[2]


class Navigation(HTMLParser):
    def __init__(self, path):
        super().__init__()
        self.ids = set()
        self.references = []
        self.charts = []
        self.source_sha = ""
        self.feed(path.read_text(encoding="utf-8"))
        self.close()

    def handle_starttag(self, tag, attrs):
        values = dict(attrs)
        if tag == "html" and values.get("data-source-sha"):
            self.source_sha = values["data-source-sha"]
        ident = values.get("id")
        if ident:
            assert ident not in self.ids, f"duplicate id {ident}"
            self.ids.add(ident)
        if tag == "svg":
            self.charts.append(ident)
            assert values.get("viewbox"), ident
        for key in ("href", "src"):
            if key in values:
                self.references.append(values[key])


def check_navigation():
    atlas = root / "docs/diagrams/atlas.html"
    manifest = json.loads((root / "docs/diagrams/atlas-manifest.json").read_text(encoding="utf-8"))
    pages = {path: Navigation(path) for path in (atlas, root / "docs/c4.html")}
    guide = pages[atlas]
    expected_charts = [f"chart{c['chart_index']}" for c in manifest["charts"]]
    assert guide.charts == expected_charts, (guide.charts, expected_charts)
    for c in manifest["charts"]:
        assert f"#{c['id']}" in guide.references, c["id"]
        assert c["id"] in guide.ids, c["id"]
    expected_sha = compute_source_sha(root)
    assert guide.source_sha == expected_sha, (
        f"atlas.html устарел (data-source-sha={guide.source_sha}, expected={expected_sha}). "
        "Запустите: python3 docs/print/build_atlas.py"
    )
    for path, page in pages.items():
        for ref in page.references:
            url = urlsplit(ref)
            if url.scheme or url.netloc:
                continue
            target = (path.parent / unquote(url.path)).resolve() if url.path else path
            assert target.exists(), (path, ref)
            if url.fragment and target in pages:
                assert unquote(url.fragment) in pages[target].ids, (path, ref)
    print(
        "HTML:",
        len(guide.charts),
        "charts,",
        sum(len(p.references) for p in pages.values()),
        "links, SSOT",
        guide.source_sha,
    )


def check_pdf(name, count, page_format):
    path = root / "output/pdf" / f"vernier-{name}.pdf"
    xml = subprocess.check_output(["pdftotext", "-bbox", str(path), "-"])
    pages = ElementTree.fromstring(xml).findall(".//{*}page")
    assert len(pages) == count, (path, len(pages), count)
    expected_dims = {
        "a4-portrait": (595, 842),
        "a4-landscape": (842, 595),
        "16:9": (960, 540),
    }[page_format]
    for index, page in enumerate(pages, start=1):
        width, height = (float(page.get(k)) for k in ("width", "height"))
        assert (round(width), round(height)) == expected_dims, (name, index, width, height, expected_dims)
        words = page.findall(".//{*}word")
        assert words, (name, index)
        for word in words:
            x, y, right, bottom = (float(word.get(k)) for k in ("xMin", "yMin", "xMax", "yMax"))
            assert -1 <= x <= right <= width + 1 and -1 <= y <= bottom <= height + 1, (name, index, word.text, x, y, right, bottom)
    print(path.name, len(pages), f"pages ({page_format})")


if __name__ == "__main__":
    check_navigation()
    check_pdf("atlas", 31, "a4-portrait")
    check_pdf("data-model", 17, "a4-portrait")
    check_pdf("work-context", 6, "a4-landscape")
    check_pdf("presentation", 12, "16:9")
