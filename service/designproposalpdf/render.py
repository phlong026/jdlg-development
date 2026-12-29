#!/usr/bin/env python3
"""Proposal and report PDF renderer. AI supplies bounded text; code fixes the layout.

Input is a validated snapshot JSON produced by the Agent build_document tool:
  {
    "title": "...", "subtitle": "...", "date": "...",
    "sections": [{"kind": "design_note|concept|room_note|material_table|other",
                  "title": "...", "content": "..."}],
    "pages": [{"title": "一层平面图", "image": "<asset name>"},
              {"title": "主人房效果图", "image": "<asset name>", "note": "room note"}],
    "assets": {"<name>": {"path": "/abs/path.png"}}
  }
General reports set report_type, supply summary/body/table sections in reading
order, and have no assets or design pages.
Comparison books use comparison=true, no sections, and one original plan
(plan_image) plus its color rendering (image) per selected target.
Fonts are static-weight Noto CJK TTFs. Every text draw names its font explicitly
(the default Latin font renders Chinese as black boxes).
"""
import argparse
import hashlib
import json
import math
import os
import re
import subprocess
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path

from PIL import Image
from pypdf.errors import PdfReadError
from reportlab.lib.colors import HexColor
from reportlab.lib.utils import ImageReader
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.pdfbase.cidfonts import UnicodeCIDFont
from reportlab.pdfgen.canvas import Canvas as ReportLabCanvas

from layout import Book, H, W, LEFT, WIDTH, END, HAIRLINE, MUTED, BRONZE, REPORT_STYLES
from preflight import verify_sources, check_layout, verify_file, verify_pixels

MAX_SECTION_CHARS = 32768
MAX_PAGES = 120
MAX_ASSETS = 120
MAX_PDF_BYTES = 64 << 20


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
    if not isinstance(data["title"], str) or not data["title"].strip() or len(data["title"]) > 128:
        raise ValueError("invalid title")
    if not isinstance(data["sections"], list) or len(data["sections"]) > 40:
        raise ValueError("too many sections")
    report = "report_type" in data
    comparison = data.get("comparison", False)
    if type(comparison) is not bool or (comparison and (
            report or data.get("draft", False) is not False or data["sections"])):
        raise ValueError("invalid comparison document")
    kinds = ("design_note", "concept", "room_note", "material_table", "other")
    if report:
        if not isinstance(data["report_type"], str) or data["report_type"] not in REPORT_STYLES:
            raise ValueError("invalid report type")
        if data["pages"] != [] or data["assets"] != {} or data.get("draft"):
            raise ValueError("report cannot include design assets or drafts")
        if not 2 <= len(data["sections"]) <= 12 or len(data["title"]) > 80:
            raise ValueError("invalid report outline")
        kinds = ("summary", "body", "table")
    for section in data["sections"]:
        if not isinstance(section, dict):
            raise ValueError("invalid section")
        # All metadata comes from the owned delivery snapshot.
        if set(section) - {"kind", "title", "content", "target_id"} or not {"kind", "title", "content"}.issubset(section):
            raise ValueError("unexpected section fields")
        if "target_id" in section and (not isinstance(section["target_id"], str) or len(section["target_id"]) > 128):
            raise ValueError("invalid section target")
        if section.get("kind") not in kinds or (report and "target_id" in section):
            raise ValueError("invalid section kind")
        title, content = section.get("title"), section.get("content")
        if not isinstance(title, str) or not title.strip() or len(title) > 128:
            raise ValueError("invalid section title")
        if not isinstance(content, str) or not content.strip() or len(content) > MAX_SECTION_CHARS:
            raise ValueError("invalid section content")
    if report:
        outline = [section["kind"] for section in data["sections"]]
        if outline[0] != "summary" or outline.count("summary") != 1 or "body" not in outline:
            raise ValueError("report requires one opening summary and a body")
    if not isinstance(data["pages"], list) or len(data["pages"]) > MAX_PAGES:
        raise ValueError("too many pages")
    for page in data["pages"]:
        if not isinstance(page, dict) or not isinstance(page.get("title"), str) or not page["title"].strip() or len(page["title"]) > 256:
            raise ValueError("invalid page")
        if set(page) - {"title", "image", "note", "artifact_id", "target_id", "purpose",
                        "plan_image", "room_box"}:
            raise ValueError("unexpected page fields")
        if "artifact_id" in page and (not isinstance(page["artifact_id"], str) or
                                       not re.fullmatch(r"art_[a-f0-9]{32}", page["artifact_id"])):
            raise ValueError("invalid page artifact")
        image = page.get("image")
        if image is not None and (not isinstance(image, str) or not re.fullmatch(r"[a-zA-Z0-9_-]{1,64}", image)):
            raise ValueError("invalid page image")
        for key, limit in (("target_id", 128), ("purpose", 64), ("note", MAX_SECTION_CHARS)):
            if key in page and (not isinstance(page[key], str) or len(page[key]) > limit):
                raise ValueError("invalid page " + key)
        if "artifact_id" in page and image != "artifact-" + page["artifact_id"]:
            raise ValueError("missing or mismatched artifact")
    plans = {p["target_id"]: p.get("image") for p in data["pages"]
             if p.get("purpose") == "color_plan" and p.get("target_id")}
    pairs = set()
    for page in data["pages"]:
        if comparison:
            target, artifact = page.get("target_id", ""), page.get("artifact_id")
            plan = "floor-" + target
            if (not re.fullmatch(r"D[1-9][0-9]*P[1-9][0-9]*", target) or not artifact
                    or page.get("purpose") != "color_plan" or page.get("plan_image") != plan
                    or "room_box" in page or page.get("note")
                    or plan in pairs or page["image"] in pairs):
                raise ValueError("invalid or duplicate floor comparison")
            pairs.update((plan, page["image"]))
            continue
        key, _, room = page.get("target_id", "").partition("R")
        if "plan_image" not in page and "room_box" not in page:
            if page.get("purpose") == "room_render" and (key in plans or data.get("draft") is not True):
                raise ValueError("room missing its floor plan")
            continue
        plan = page.get("plan_image")
        if (page.get("purpose") != "room_render" or not key or not room or not page.get("image")
                or not plan or plan == page["image"] or plan != plans.get(key, "floor-" + key)):
            raise ValueError("room and floor plan mismatch")
        if "room_box" in page:
            box = page["room_box"]
            if (not isinstance(box, dict) or set(box) != {"x", "y", "width", "height"}
                    or not all(type(v) in (float, int) and math.isfinite(v) for v in box.values())
                    or min(box["x"], box["y"]) < 0 or min(box["width"], box["height"]) <= 0
                    or box["x"] + box["width"] > 100 or box["y"] + box["height"] > 100):
                raise ValueError("room outside floor plan")
    for key in ("subtitle", "date"):
        if key in data and (not isinstance(data[key], str) or len(data[key]) > 128):
            raise ValueError("invalid " + key)
    if not data["sections"] and not data["pages"]:
        raise ValueError("proposal is empty")
    if not isinstance(data["assets"], dict) or len(data["assets"]) > MAX_ASSETS:
        raise ValueError("too many assets")
    if comparison and pairs != set(data["assets"]):
        raise ValueError("incomplete comparison assets")
    for name, asset in data["assets"].items():
        if not re.fullmatch(r"[a-zA-Z0-9_-]{1,64}", name) or not isinstance(asset, dict):
            raise ValueError("invalid asset name")
        path = asset.get("path")
        if not isinstance(path, str) or not os.path.isabs(path) or not os.path.isfile(path):
            raise ValueError("asset path must be an existing absolute file")


def load_assets(data, asset_root):
    assets = {}
    compared = set()
    locators = {p["plan_image"] for p in data["pages"] if p.get("plan_image")}
    root = Path(asset_root).resolve() if asset_root else None
    for name in (p.get(k) for p in data["pages"] for k in ("image", "plan_image")):
        if not name or name in assets:
            continue
        if name not in data["assets"]:
            raise ValueError("missing page image")
        path = Path(data["assets"][name]["path"]).resolve()
        if root and root not in path.parents:
            raise ValueError("asset outside asset root")
        width, height = ImageReader(str(path)).getSize()
        if width < 1 or height < 1:
            raise ValueError("invalid image geometry")
        if name in locators or data.get("comparison"):
            # Check the actual plan before the vector marker adds ink to the page.
            with Image.open(path) as source:
                if "A" in source.getbands() or "transparency" in source.info:
                    rgba = source.convert("RGBA")
                    source = Image.alpha_composite(Image.new("RGBA", source.size, "white"), rgba)
                if source.convert("L").getextrema()[0] >= 250:
                    raise ValueError("blank picture in floor plan")
                if data.get("comparison"):
                    # Compare visible pixels, not paths, alpha modes or file metadata.
                    digest = hashlib.sha256(source.convert("RGB").tobytes()).digest()
                    if (width, height, digest) in compared:
                        raise ValueError("identical pictures in floor comparisons")
                    compared.add((width, height, digest))
        assets[name] = (str(path), width, height)
    return assets


def encode_for_pdf(assets, directory, lossless):
    """Only optimize embedded copies. Keep pixel dimensions and the original files."""
    encoded = {}
    for i, (name, (path, w, h)) in enumerate(assets.items()):
        # A recompressed digit or dimension tick invalidates the geometry proof.
        if name in lossless:
            encoded[name] = (path, w, h)
            continue
        dest = Path(directory) / f"image-{i}.jpg"
        with Image.open(path) as im:
            if "A" in im.getbands() or "transparency" in im.info:
                rgba = im.convert("RGBA")
                image = Image.new("RGB", im.size, "white")
                image.paste(rgba, mask=rgba.getchannel("A"))
            else:
                image = im.convert("RGB")
            image.save(dest, quality=90, subsampling=0, optimize=True)
        encoded[name] = (str(dest), w, h)
    return encoded


def decorate(book):
    # Use final pagination, never an estimated table-of-contents offset.
    starts = {}
    for number, sheet in enumerate(book.sheets[1:], 2):
        starts.setdefault(sheet.kind, number)
    cover = book.sheets[0]
    if starts and not book.report and not book.data.get("comparison"):
        slot = WIDTH / len(starts)
        for i, (name, number) in enumerate(starts.items()):
            x = LEFT + i * slot
            cover.text(f"{number:02d}", x, END - 5, book.serif, 12, BRONZE)
            cover.text(name, x + 24, END - 5, book.sans, 10)
            cover.links.append((number, x, END - 22, slot, 22))
    overviews = {s.pictures[0][0]: n for n, s in enumerate(book.sheets, 1)
                 if s.kind == "平面布局" and s.pictures}
    for sheet in book.sheets:
        if not sheet.inset:
            continue
        plan, x, y, w, h = sheet.pictures[1]
        if plan in overviews:
            number = overviews[plan]
            sheet.text(f"见第 {number:02d} 页", LEFT + 74, y - 12, book.sans, 9, BRONZE)
            sheet.links.append((number, x, y - 26, w, h + 26))
    row = 0
    for number, sheet in enumerate(book.sheets, 1):
        label = sheet.kind
        if sheet.table_rows and not book.report:
            label = f"{sheet.kind}    {row+1:02d} - {row+sheet.table_rows:02d}"
            row += sheet.table_rows
        sheet.text("甲第AI助手" if book.report else "甲 第 灵 光", LEFT, 40, book.bold, 12)
        sheet.text(label, W - LEFT - pdfmetrics.stringWidth(label, book.sans, 9), 40, book.sans, 9, MUTED)
        sheet.rects += [(LEFT, 54, WIDTH, .6, HAIRLINE), (LEFT, H - 53, WIDTH, .6, HAIRLINE)]
        footer = "J I A D I    /    R E P O R T" if book.report else "J I A D I    /    D E S I G N"
        sheet.text(footer, LEFT, H - 31, book.sans, 8, MUTED)
        folio = f"{number:02d}   /   {len(book.sheets):02d}"
        sheet.text(folio, W - LEFT - pdfmetrics.stringWidth(folio, book.sans, 9),
                   H - 31, book.sans, 9, book.accent)


@dataclass(frozen=True)
class _ImageSource(os.PathLike):
    # ReportLab names a PDF image using str(source), but opens the real file
    # through os.fspath. A worker's random directory must never enter the name.
    path: str
    number: int

    def __fspath__(self):
        return self.path

    def __str__(self):
        return f"picture-{self.number}"


class Canvas(ReportLabCanvas):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self._pictures = {}

    def drawImage(self, image, *args, **kwargs):
        # First paint defines the slot. Preserve distinct sources and reuse
        # the same floor image for its overview and all its room locators.
        number = self._pictures.setdefault(image, len(self._pictures))
        return super().drawImage(_ImageSource(image, number), *args, **kwargs)


def draw(book, path):
    canvas = Canvas(str(path), pagesize=(W, H), pageCompression=1, invariant=1)
    canvas.setAuthor("甲第AI助手" if book.report else "甲第灵光")
    canvas.setTitle(book.data["title"])
    for number, sheet in enumerate(book.sheets, 1):
        destination = f"page-{number}"
        canvas.bookmarkPage(destination)
        for index, title in enumerate(sheet.bookmarks):
            bookmark = f"{destination}-{index}"
            canvas.bookmarkPage(bookmark)
            canvas.addOutlineEntry(title, bookmark)
        for link, x, y, width, height in sheet.links:
            canvas.linkRect("", f"page-{link}", (x, H - y - height, x + width, H - y))
        for x, y, w, h, color in sheet.rects:
            canvas.setFillColor(HexColor(color))
            canvas.rect(x, H - y - h, w, h, stroke=0, fill=1)
        for name, x, y, w, h in sheet.pictures:
            canvas.drawImage(book.assets[name][0], x, H - y - h, w, h, mask="auto")
        if sheet.marker:
            x, y, w, h = sheet.marker
            # A vector outline stays crisp when zoomed in. It never obscures the plan.
            for color, line in (("#FFFFFF", 4), ("#B94C26", 2)):
                canvas.setStrokeColor(HexColor(color))
                canvas.setLineWidth(line)
                canvas.rect(x, H - y - h, w, h, stroke=1, fill=0)
        for text, x, y, font, size, color, _ in sheet.words:
            canvas.setFillColor(HexColor(color))
            canvas.setFont(font, size)
            canvas.drawString(x, H - y, text)
        canvas.showPage()
    canvas.save()


def render(data, out_path, font_dir, asset_root, pdftoppm=None):
    validate(data)
    fonts = register_fonts(font_dir)
    assets = load_assets(data, asset_root)
    lossless = {p["plan_image"] for p in data["pages"] if p.get("plan_image")}
    lossless.update(p["image"] for p in data["pages"]
                    if p.get("purpose") == "color_plan" and p.get("image"))
    repairs = set()
    # Never replace a known-good document with an unchecked candidate.
    with tempfile.TemporaryDirectory(dir=Path(out_path).parent) as tmp:
        candidate = Path(tmp) / "candidate.pdf"
        # Bound peak memory before ReportLab constructs one large uncompressed book.
        if sum(w * h * 3 for _, w, h in assets.values()) > 2 * MAX_PDF_BYTES:
            assets = encode_for_pdf(assets, tmp, lossless)
            repairs.add("image_encoding")
        for attempt in range(1, 4):
            book = Book(data, fonts, assets, repairs)
            matches = book.compose()
            verify_sources(book, matches)
            issues = check_layout(book)
            if issues - repairs:
                repairs.update(issues)
                continue
            if "overflow" in issues:
                raise ValueError("layout overflow after reflow")
            decorate(book)
            draw(book, candidate)
            if candidate.stat().st_size > MAX_PDF_BYTES:
                if "image_encoding" in repairs or not assets:
                    raise ValueError("PDF exceeds publication limit")
                repairs.add("image_encoding")
                assets = encode_for_pdf(assets, tmp, lossless)
                continue
            try:
                verify_file(candidate, book)
                verify_pixels(candidate, book, pdftoppm)
            except (ValueError, PdfReadError):
                # Rebuild once from the immutable input. Never infer missing text,
                # publish a partial file or loop on a corrupt input.
                if "rebuild" in repairs or attempt == 3:
                    raise
                repairs.add("rebuild")
                continue
            digest = hashlib.sha256()
            with candidate.open("rb") as handle:
                for chunk in iter(lambda: handle.read(1024 * 1024), b""):
                    digest.update(chunk)
            os.replace(candidate, out_path)
            return {"status": "passed", "sha256": digest.hexdigest(), "pages": len(book.sheets),
                    "checked_pages": len(book.sheets), "images": sum(bool(p.get("image")) for p in data["pages"]),
                    "sections": len(data["sections"]), "materials": book.materials,
                    "attempts": attempt, "adjustments": sorted(repairs)}
    raise ValueError("layout did not converge")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--input")
    parser.add_argument("--output")
    probe = parser.add_mutually_exclusive_group()
    probe.add_argument("--check-runtime", action="store_true")
    probe.add_argument("--check-report-runtime", action="store_true")
    parser.add_argument("--pdftoppm")
    parser.add_argument("--font-dir", default="")
    parser.add_argument("--asset-root", default="")
    args = parser.parse_args()
    if args.check_runtime or args.check_report_runtime:
        # Exercise font loading, text extraction and actual rasterization before
        # registering a tool which may follow billable design steps.
        sample = {"title": "设计方案", "pages": [], "assets": {},
                  "sections": [{"kind": "concept", "title": "设计说明", "content": "甲第灵光"}]}
        if args.check_report_runtime:
            sample = {"title": "回访周报", "report_type": "work_report", "pages": [], "assets": {},
                      "sections": [
                          {"kind": "summary", "title": "进展", "content": "已完成两次回访。"},
                          {"kind": "table", "title": "回访明细", "content": "门店|次数\n---|---\n南店|2"},
                          {"kind": "body", "title": "后续安排", "content": "周五核对回访记录。"},
                      ]}
        with tempfile.TemporaryDirectory() as tmp:
            receipt = render(sample, Path(tmp) / "probe.pdf", args.font_dir, tmp, args.pdftoppm)
            if args.check_report_runtime and (receipt["sections"] != 3 or receipt["materials"] != 1):
                raise ValueError("incomplete report probe")
        print("ready")
        return
    if not args.input or not args.output:
        parser.error("--input and --output are required")
    with open(args.input, encoding="utf-8") as handle:
        data = json.load(handle)
    print(json.dumps(render(data, args.output, args.font_dir, args.asset_root, args.pdftoppm)))


def run_cli(command):
    try:
        command()
    except subprocess.TimeoutExpired:
        # The Go caller discards stderr, which can contain confidential paths.
        print("error: rasterization timeout", file=sys.stderr)
        sys.exit(124)
    except Exception as exc:
        print("error: %s" % exc, file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    run_cli(main)
