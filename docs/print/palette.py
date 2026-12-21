"""Quiet Precision (Warm Alabaster) shared palette, font loader, and Git metadata for Vernier PDFs."""

from __future__ import annotations

from datetime import datetime, timezone
import os
from pathlib import Path
import subprocess

# Quiet Precision Warm Alabaster monochrome palette (sRGB conversions of web/src/styles/globals.css OKLCH tokens)
CANVAS = "#FAF9F6"
PAPER = "#FFFFFF"
SUBTLE = "#F4F3F0"
INK = "#18191C"
BODY = "#3F4046"
MUTED = "#666870"
RULE = "#E5E3DE"
RULE_STRONG = "#CECCC5"

# Monochrome primary chrome & desaturated VitePress slate-blue links (ZERO decorative green/teal)
ACCENT = "#18191C"
LINK = "#2E5B94"
LINK_BG = "#F1F5FA"

# Desaturated semantic tokens ONLY for small L1-L4 / C4 / Conflict badges
L1 = "#2D5F9A"
L1_BG = "#F1F5FA"
L1_BORDER = "#C9D8EA"
L2 = "#5B3E96"
L2_BG = "#F5F2FA"
L2_BORDER = "#D8CEEC"
L3 = "#8C5A1B"
L3_BG = "#FBF6EC"
L3_BORDER = "#E7D4B1"
L4 = "#3E5C4E"
L4_BG = "#F2F5F3"
L4_BORDER = "#CBD8D1"
C4 = "#385E6B"
C4_BG = "#F1F5F6"
C4_BORDER = "#C8D7DC"
DANGER = "#9E3329"
DANGER_BG = "#FBF2F1"
DANGER_BORDER = "#E9C8C5"

# Dark surface accents for high-emphasis hero cards
OBSIDIAN = "#18191C"
OBSIDIAN_MUTED = "#9C9A94"


def git_head_meta(root: Path) -> tuple[str, str, str]:
    """Return (short_sha, dd.mm.yyyy, human_ru_date) deterministically."""
    try:
        sha = subprocess.check_output(
            ["git", "-C", str(root), "rev-parse", "--short=7", "HEAD"],
            text=True,
            stderr=subprocess.DEVNULL,
        ).strip() or "main"
    except Exception:
        sha = "main"

    epoch_raw = os.getenv("SOURCE_DATE_EPOCH")
    if epoch_raw and epoch_raw.isdigit():
        dt = datetime.fromtimestamp(int(epoch_raw), tz=timezone.utc)
    else:
        try:
            iso = subprocess.check_output(
                ["git", "-C", str(root), "show", "-s", "--format=%cI", "HEAD"],
                text=True,
                stderr=subprocess.DEVNULL,
            ).strip()
            dt = datetime.fromisoformat(iso)
        except Exception:
            dt = datetime.now(tz=timezone.utc)

    months = [
        "января", "февраля", "марта", "апреля", "мая", "июня",
        "июля", "августа", "сентября", "октября", "ноября", "декабря",
    ]
    short_date = dt.strftime("%d.%m.%Y")
    human_date = f"{dt.day} {months[dt.month - 1]} {dt.year}"
    return sha, short_date, human_date


def register_reportlab_fonts(pdfmetrics, TTFont) -> None:
    """Register normal, bold, serif, and mono TrueType fonts with Cyrillic support."""
    mac = Path(os.getenv("ATLAS_FONTS", "/System/Library/Fonts/Supplemental"))
    if (mac / "Arial.ttf").exists():
        mapping = {
            "normal": mac / "Arial.ttf",
            "bold": mac / "Arial Bold.ttf",
            "serif": mac / "Georgia.ttf",
            "R": mac / "Arial.ttf",
            "B": mac / "Arial Bold.ttf",
        }
    else:
        lin = Path("/usr/share/fonts/truetype/liberation2")
        mapping = {
            "normal": lin / "LiberationSans-Regular.ttf",
            "bold": lin / "LiberationSans-Bold.ttf",
            "serif": lin / "LiberationSerif-Regular.ttf",
            "R": lin / "LiberationSans-Regular.ttf",
            "B": lin / "LiberationSans-Bold.ttf",
        }
    for alias, path in mapping.items():
        pdfmetrics.registerFont(TTFont(alias, str(path)))
