"""Render only the verified local images. No links, HTML, URLs or callbacks."""
import argparse
import io
import json
import sys
from pathlib import Path

from PIL import Image, ImageOps
from reportlab.lib.pagesizes import A4
from reportlab.lib.utils import ImageReader
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.pdfgen.canvas import Canvas

W, H = A4
INK, GOLD, PAPER = "#202522", "#886337", "#F8F6F0"


def picture(root, index):
    with Image.open(root / f"image-{index}") as source:
        if source.width * source.height > 32000000 or getattr(source, "n_frames", 1) != 1:
            raise ValueError("unsupported picture")
        source.thumbnail((1800, 1800), Image.Resampling.LANCZOS)
        image = ImageOps.exif_transpose(source).convert("RGBA")
        flat = Image.new("RGB", image.size, "white")
        flat.paste(image, mask=image.getchannel("A"))
        buf = io.BytesIO()
        if max(image.size) > 600:
            flat.save(buf, "JPEG", quality=88, subsampling=0)
        else:
            flat.save(buf, "PNG")
        buf.seek(0)
        return ImageReader(buf), image.width, image.height


def render(args):
    pages = json.loads(args.input.read_text(encoding="utf-8"))["pages"]
    if not 1 <= len(pages) <= 12 or args.mode != "preview":
        raise ValueError("invalid selection")
    font = TTFont("Body", str(args.font))
    pdfmetrics.registerFont(font)
    # Codes 80..103 are the fixed protocol shared with agent_material_pdf.go.
    # The report process must never print the offending character or input.
    for i, page in enumerate(pages):
        if any(not font.face.charToGlyph.get(ord(ch)) for ch in page["title"]):
            sys.exit(80 + i * 2)
        if any(not font.face.charToGlyph.get(ord(ch)) for ch in page.get("note", "")):
            sys.exit(81 + i * 2)
    pdf = Canvas(str(args.output), pagesize=A4, pageCompression=1, invariant=1)
    pdf.setTitle("甲第灵光 · 方案图册")
    pdf.setAuthor("甲第灵光")

    def text(x, y, value, size, color=INK, width=W-88):
        if any(not font.face.charToGlyph.get(ord(ch)) for ch in value):
            raise ValueError("unsupported glyph")
        if pdfmetrics.stringWidth(value, "Body", size) > width:
            raise ValueError("text will be clipped")
        pdf.setFont("Body", size)
        pdf.setFillColor(color)
        pdf.drawString(x, y, value)

    def frame(number):
        pdf.setFillColor(PAPER)
        pdf.rect(0, 0, W, H, fill=1, stroke=0)
        text(44, H-48, "甲第灵光    /    方案图册", 11, GOLD)
        text(44, 34, "临时预览   ·   仅供设计沟通，非施工图", 10, GOLD)
        text(W-90, 34, f"{number:02d} / {len(pages)+2:02d}", 10, GOLD)
        pdf.setStrokeColor("#D9CBB1")
        pdf.line(44, 58, W-44, 58)

    def label(p):
        return {"floor_plan": "楼层平面", "room": "房间"}[p["kind"]]

    count = sum(p["kind"] == "floor_plan" for p in pages)
    frame(1)
    text(44, 636, "方案图册", 44)
    text(44, 582, "本次已选图片    /    私有预览", 17, GOLD)
    pdf.setFillColor(INK)
    pdf.rect(44, 185, W-88, 241, fill=1, stroke=0)
    text(72, 337, f"{count:02d}   楼层平面", 24, "#F8F6F0")
    text(72, 270, f"{len(pages)-count:02d}   房间", 24, "#F8F6F0")
    text(44, 130, "仅展示已选图片，不代表完整方案。", 12)
    pdf.showPage()
    frame(2)
    text(44, H-116, "目录", 29)
    for i, p in enumerate(pages):
        y = H - 174 - i * 49
        text(44, y, label(p), 11, GOLD)
        text(141, y, p["title"], 14, width=W-235)
        text(W-66, y, f"{i+3:02d}", 12, GOLD)
    pdf.showPage()
    for i, p in enumerate(pages):
        frame(i+3)
        title = p["title"]
        revision = p.get("revision", 0)
        source = f"成果   /   版本 {revision}" if revision else "图片附件"
        text(44, H-96, f"{label(p)}    /    {source}", 12, GOLD)
        text(44, H-136, title, 19)
        lines = []
        line, length = "", 0
        for char in p.get("note", ""):
            advance = pdfmetrics.stringWidth(char, "Body", 10)
            if length + advance > W-90:
                lines.append(line)
                line, length = "", 0
            line += char
            length += advance
        if line:
            lines.append(line)
        lower = 82 + (len(lines)*14+32 if lines else 0)
        if lower > H - 350:
            raise ValueError("note too long")
        if lines:
            text(44, lower - 22, "原任务输入", 10, GOLD)
            for j, line in enumerate(lines):
                text(44, lower-43-j*14, line, 10)
        image, width, height = picture(args.asset_root, i+1)
        area = H-166-lower
        scale = min((W-88)/width, area/height)
        w, h = width*scale, height*scale
        pdf.drawImage(image, (W-w)/2, lower+(area-h)/2, w, h)
        pdf.showPage()
    pdf.save()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    for item in ("input", "output", "font", "asset-root"):
        parser.add_argument("--" + item, type=Path, required=True)
    parser.add_argument("--mode", required=True)
    render(parser.parse_args())
