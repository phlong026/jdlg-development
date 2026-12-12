#!/usr/bin/env python3
"""Design proposal PDF renderer. AI supplies bounded text; code fixes the layout.

Input is a validated snapshot JSON produced by the Agent build_document tool:
  {
    "title": "...", "subtitle": "...", "date": "...",
    "sections": [{"kind": "design_note|concept|room_note|material_table|other",
                  "title": "...", "content": "..."}],
    "pages": [{"title": "一层平面图", "image": "<asset name>"},
              {"title": "主人房效果图", "image": "<asset name>", "note": "room note"}],
    "assets": {"<name>": {"path": "/abs/path.png"}}
  }
Fonts are static-weight Noto CJK TTFs. Every text draw names its font explicitly
(the default Latin font renders Chinese as black boxes).
"""
import argparse
import json
import os
import re
import sys
import time
from pathlib import Path

from reportlab.lib import colors
from reportlab.lib.enums import TA_CENTER, TA_JUSTIFY
from reportlab.lib.pagesizes import A4
from reportlab.lib.styles import ParagraphStyle
from reportlab.lib.units import mm
from reportlab.lib.utils import ImageReader
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.pdfbase.cidfonts import UnicodeCIDFont
from reportlab.platypus import (Image, PageBreak, Paragraph, SimpleDocTemplate,
                                Spacer, Table, TableStyle, KeepTogether)

W, H = A4
CW = W - 76  # content width in points (20mm margins)

GOLD = colors.HexColor("#A87943")
INK = colors.HexColor("#2B2B2B")
GREY = colors.HexColor("#6B6B6B")
LIGHT = colors.HexColor("#F3EDE4")
MAX_SECTION_CHARS = 32768
MAX_PAGES = 120
MAX_ASSETS = 120


def register_fonts(font_dir):
    """Register static CJK fonts; fall back to built-in CID fonts for tests."""
    serif, serif_bold, sans = "STSong-Light", "STSong-Light", "STSong-Light"
    if font_dir:
        for name, filename in (("SerifSC", "NotoSerifSC-Regular.ttf"),
                               ("SerifSC-Bold", "NotoSerifSC-SemiBold.ttf"),
                               ("SansSC", "NotoSansSC-Regular.ttf")):
            path = Path(font_dir) / filename
            if not path.is_file():
                raise ValueError("missing font: " + str(path))
            pdfmetrics.registerFont(TTFont(name, str(path)))
        serif, serif_bold, sans = "SerifSC", "SerifSC-Bold", "SansSC"
    else:
        # Fallback for local smoke tests only: production always supplies static
        # Noto CJK fonts. Register a family so ParagraphStyle can map bold/italic.
        pdfmetrics.registerFont(UnicodeCIDFont("STSong-Light"))
        pdfmetrics.registerFontFamily("STSong-Light", normal="STSong-Light", bold="STSong-Light", italic="STSong-Light", boldItalic="STSong-Light")
    pdfmetrics.registerFontFamily(serif, normal=serif, bold=serif_bold, italic=serif, boldItalic=serif_bold)
    if sans != serif:
        pdfmetrics.registerFontFamily(sans, normal=sans, bold=serif_bold, italic=sans, boldItalic=serif_bold)
    return serif, serif_bold, sans


def validate(data):
    if not isinstance(data, dict):
        raise ValueError("snapshot must be an object")
    for key in ("title", "sections", "pages", "assets"):
        if key not in data:
            raise ValueError("missing " + key)
    if not isinstance(data["title"], str) or not data["title"] or len(data["title"]) > 128:
        raise ValueError("invalid title")
    if not isinstance(data["sections"], list) or len(data["sections"]) > 40:
        raise ValueError("too many sections")
    for section in data["sections"]:
        if not isinstance(section, dict):
            raise ValueError("invalid section")
        # Only the three contracted fields; a model cannot smuggle a URL or
        # other instruction into the renderer.
        if set(section) - {"kind", "title", "content", "target_id"} or not {"kind", "title", "content"}.issubset(section):
            raise ValueError("unexpected section fields")
        if "target_id" in section and (not isinstance(section["target_id"], str) or len(section["target_id"]) > 128):
            raise ValueError("invalid section target")
        if section.get("kind") not in ("design_note", "concept", "room_note", "material_table", "other"):
            raise ValueError("invalid section kind")
        title, content = section.get("title"), section.get("content")
        if not isinstance(title, str) or not title or len(title) > 128:
            raise ValueError("invalid section title")
        if not isinstance(content, str) or not content or len(content) > MAX_SECTION_CHARS:
            raise ValueError("invalid section content")
    if not isinstance(data["pages"], list) or len(data["pages"]) > MAX_PAGES:
        raise ValueError("too many pages")
    for page in data["pages"]:
        if not isinstance(page, dict) or not isinstance(page.get("title"), str) or not page["title"]:
            raise ValueError("invalid page")
        if set(page) - {"title", "image", "note", "artifact_id"}:
            raise ValueError("unexpected page fields")
        if "artifact_id" in page and (not isinstance(page["artifact_id"], str) or
                                       not re.fullmatch(r"art_[a-f0-9]{32}", page["artifact_id"])):
            raise ValueError("invalid page artifact")
        image = page.get("image")
        if image is not None and (not isinstance(image, str) or not re.fullmatch(r"[a-zA-Z0-9_-]{1,64}", image)):
            raise ValueError("invalid page image")
        if "note" in page and not isinstance(page["note"], str):
            raise ValueError("invalid page note")
    if not isinstance(data["assets"], dict) or len(data["assets"]) > MAX_ASSETS:
        raise ValueError("too many assets")
    for name, asset in data["assets"].items():
        if not re.fullmatch(r"[a-zA-Z0-9_-]{1,64}", name) or not isinstance(asset, dict):
            raise ValueError("invalid asset name")
        path = asset.get("path")
        if not isinstance(path, str) or not os.path.isabs(path) or not os.path.isfile(path):
            raise ValueError("asset path must be an existing absolute file")


def material_rows(content):
    """Parse a simple Markdown table into rows, with a hard cell bound."""
    rows = []
    for line in content.splitlines():
        line = line.strip()
        if not line.startswith("|"):
            continue
        cells = [c.strip()[:200] for c in line.strip("|").split("|")]
        if cells and not all(set(c) <= set("-: ") for c in cells):
            rows.append(cells)
    return rows[:30]


def paragraph_text(content):
    """Escape user/model text for ReportLab Paragraph without dropping it."""
    return content.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;").replace("\n", "<br/>")


def render(data, out_path, font_dir, asset_root):
    started = time.time()
    validate(data)
    serif, serif_bold, sans = register_fonts(font_dir)
    styles = {
        "kicker": ParagraphStyle("kicker", fontName=sans, fontSize=11, leading=16, textColor=GOLD, alignment=TA_CENTER),
        "title": ParagraphStyle("title", fontName=serif_bold, fontSize=30, leading=42, textColor=INK, alignment=TA_CENTER),
        "subtitle": ParagraphStyle("subtitle", fontName=serif, fontSize=14, leading=22, textColor=GREY, alignment=TA_CENTER),
        "h1": ParagraphStyle("h1", fontName=serif_bold, fontSize=17, leading=25, textColor=INK, spaceBefore=6, spaceAfter=8),
        "body": ParagraphStyle("body", fontName=sans, fontSize=10.5, leading=18, textColor=INK, alignment=TA_JUSTIFY, wordWrap="CJK", firstLineIndent=21, spaceAfter=6),
        "caption": ParagraphStyle("caption", fontName=sans, fontSize=9, leading=13, textColor=GREY, alignment=TA_CENTER, spaceBefore=4),
        "cell": ParagraphStyle("cell", fontName=sans, fontSize=9, leading=14, textColor=INK, wordWrap="CJK"),
        "cell_head": ParagraphStyle("cell_head", fontName=sans, fontSize=9.5, leading=14, textColor=colors.white, wordWrap="CJK"),
        "footer": ParagraphStyle("footer", fontName=sans, fontSize=8, leading=10, textColor=GREY, alignment=TA_CENTER),
    }

    def footer(canvas, doc):
        canvas.saveState()
        canvas.setStrokeColor(LIGHT)
        canvas.setLineWidth(0.6)
        canvas.line(20 * mm, 16 * mm, A4[0] - 20 * mm, 16 * mm)
        canvas.setFont(sans, 8)
        canvas.setFillColor(GREY)
        canvas.drawString(20 * mm, 11 * mm, "甲第灵光 · 设计方案")
        canvas.drawRightString(A4[0] - 20 * mm, 11 * mm, "第 %d 页" % doc.page)
        canvas.restoreState()

    def image_flow(name, max_h):
        asset = data["assets"].get(name)
        if not asset:
            return None
        path = asset["path"]
        if asset_root:
            root = Path(asset_root).resolve()
            target = Path(path).resolve()
            if root not in target.parents:
                raise ValueError("asset outside asset root")
        image = ImageReader(path)
        width, height = image.getSize()
        scale = min(CW / width, max_h / height)
        return Image(path, width=width * scale, height=height * scale)

    content_w = A4[0] - 40 * mm
    story = []
    # Cover
    story += [Spacer(1, 32 * mm), Paragraph("室 内 设 计 方 案", styles["kicker"]), Spacer(1, 6 * mm),
              Paragraph(paragraph_text(data["title"]), styles["title"]), Spacer(1, 4 * mm)]
    if data.get("subtitle"):
        story += [Paragraph(paragraph_text(data["subtitle"]), styles["subtitle"]), Spacer(1, 12 * mm)]
    if data["pages"]:
        cover = image_flow(data["pages"][0].get("image"), 100 * mm)
        if cover:
            story += [cover, Spacer(1, 8 * mm)]
    if data.get("date"):
        story += [Paragraph(paragraph_text(data["date"]), styles["subtitle"])]
    story += [PageBreak()]

    # Text sections in the order written. Missing sections are simply absent.
    for section in data["sections"]:
        if section["kind"] == "material_table":
            rows = material_rows(section["content"])
            if rows:
                head = [Paragraph(paragraph_text(c), styles["cell_head"]) for c in rows[0]]
                table_rows = [head] + [[Paragraph(paragraph_text(c), styles["cell"]) for c in row] for row in rows[1:]]
                col = content_w / max(1, len(rows[0]))
                table = Table(table_rows, colWidths=[col] * len(rows[0]), repeatRows=1)
                table.setStyle(TableStyle([
                    ("BACKGROUND", (0, 0), (-1, 0), GOLD), ("VALIGN", (0, 0), (-1, -1), "MIDDLE"),
                    ("ROWBACKGROUNDS", (0, 1), (-1, -1), [colors.white, LIGHT]),
                    ("GRID", (0, 0), (-1, -1), 0.4, colors.HexColor("#D9CFC0")),
                    ("LEFTPADDING", (0, 0), (-1, -1), 6), ("RIGHTPADDING", (0, 0), (-1, -1), 6),
                    ("TOPPADDING", (0, 0), (-1, -1), 5), ("BOTTOMPADDING", (0, 0), (-1, -1), 5)]))
                story += [Paragraph(paragraph_text(section["title"]), styles["h1"]), table, Spacer(1, 6 * mm)]
            else:
                # Never make a malformed Markdown table silently disappear from a
                # customer PDF. Preserve the supplied material notes as readable text.
                story += [Paragraph(paragraph_text(section["title"]), styles["h1"]),
                          Paragraph("材料说明（未按表格格式提供）", styles["caption"]),
                          Paragraph(paragraph_text(section["content"]), styles["body"]), Spacer(1, 6 * mm)]
            continue
        # Plain text: escape markup so model-written '<' cannot inject flowables.
        safe = paragraph_text(section["content"])
        story += [Paragraph(paragraph_text(section["title"]), styles["h1"]), Paragraph(safe, styles["body"]), Spacer(1, 4 * mm)]

    # Plans and room renders, with an optional per-page note.
    for page in data["pages"]:
        image = image_flow(page.get("image"), 118 * mm)
        if not image:
            continue
        block = [image, Paragraph(paragraph_text(page["title"]), styles["caption"])]
        if page.get("note"):
            note = paragraph_text(str(page["note"])[:2000])
            block.append(Paragraph(note, styles["body"]))
        story += [PageBreak(), KeepTogether(block)]

    doc = SimpleDocTemplate(out_path, pagesize=A4, leftMargin=20 * mm, rightMargin=20 * mm,
                            topMargin=20 * mm, bottomMargin=20 * mm, title=data["title"], author="甲第灵光")
    doc.build(story, onFirstPage=footer, onLaterPages=footer)
    print("pdf=%s bytes=%d pages_est=%d elapsed=%.1fs" % (
        out_path, os.path.getsize(out_path), len(data["pages"]) + len(data["sections"]) // 2 + 1, time.time() - started))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--input", required=True)
    parser.add_argument("--output", required=True)
    parser.add_argument("--font-dir", default="")
    parser.add_argument("--asset-root", default="")
    args = parser.parse_args()
    with open(args.input, encoding="utf-8") as handle:
        data = json.load(handle)
    render(data, args.output, args.font_dir, args.asset_root)


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        print("error: %s" % exc, file=sys.stderr)
        sys.exit(1)
