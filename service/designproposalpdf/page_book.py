#!/usr/bin/env python3
"""Render, check, checkpoint and assemble one fixed proposal page at a time.

The input remains the server-produced proposalSnapshot contract used by
render.py.  A page command only reads assets needed by that page.  Finish
accepts checked page files whose content fingerprints still match the current
outline and page source, then joins those immutable pages into the booklet.
"""
import argparse
import hashlib
import json
import os
import subprocess
import tempfile
from pathlib import Path

from PIL import Image
from pypdf import PdfReader, PdfWriter
from pypdf.annotations import Link
from pypdf.errors import PdfReadError
from pypdf.generic import NameObject
from reportlab.pdfbase import pdfmetrics

import render
from layout import BRONZE, END, H, HAIRLINE, LEFT, MUTED, W, WIDTH, Book
from layout import cover_room_priority, material_parts
from preflight import check_layout, compact, raster_environment, verify_file, verify_pixels


PAGE_CHECKS = ["文本完整", "布局无溢出", "图片完整", "像素可见"]
FINISH_CHECKS = ["页面齐全", "单页哈希一致", "书签完整", "页面链接完整", "逐页像素一致"]
MAX_BOOKLET_BYTES = 64 << 20
PAGE_BOOK_VERSION = 2


def digest_bytes(value):
    return hashlib.sha256(value).hexdigest()


def digest_file(path):
    digest = hashlib.sha256()
    with Path(path).open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def canonical(value):
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode("utf-8")


def matching_room_sections(data):
    matches = {}
    claimed = set()
    for page_index, page in enumerate(data["pages"]):
        if not page.get("image"):
            continue
        for section_index, section in enumerate(data["sections"]):
            if section["kind"] != "room_note" or section_index in claimed:
                continue
            target = section.get("target_id")
            if (target and target == page.get("target_id")) or (
                    not target and section["title"] == page["title"]):
                matches[page_index] = section_index
                claimed.add(section_index)
                break
    return matches


def page_contract(data):
    """Return the immutable one-page outline without measuring or reading images."""
    entries = [{"kind": "cover", "title": data["title"]}]
    if any(not page.get("image") for page in data["pages"]):
        raise ValueError("fixed page booklet requires every design page image")
    if data.get("comparison"):
        entries.extend({"kind": "comparison", "title": page["title"], "page": index}
                       for index, page in enumerate(data["pages"]) if page.get("image"))
        return entries
    descriptive = [index for index, section in enumerate(data["sections"])
                   if section["kind"] not in ("room_note", "material_table")]
    if descriptive:
        entries.append({"kind": "description", "title": "设计说明", "sections": descriptive})
    matches = matching_room_sections(data)
    room_sections = {index for index, section in enumerate(data["sections"])
                     if section["kind"] == "room_note"}
    if set(matches.values()) != room_sections:
        raise ValueError("fixed page booklet has unmatched room notes")
    for index, page in enumerate(data["pages"]):
        if page.get("image"):
            group = "平面布局" if page.get("purpose") == "color_plan" else "空间效果"
            entry = {"kind": "illustration", "group": group,
                     "title": page["title"], "page": index}
            if index in matches:
                entry["section"] = matches[index]
            entries.append(entry)
    entries.extend({"kind": "materials", "title": section["title"], "section": index}
                   for index, section in enumerate(data["sections"])
                   if section["kind"] == "material_table")
    return entries


def outline_hash(entries):
    public = [{key: value for key, value in entry.items() if key != "section" and key != "sections"}
              for entry in entries]
    return digest_bytes(canonical({"version": PAGE_BOOK_VERSION, "entries": public}))


def validate_asset_root(data, asset_root):
    if not asset_root or not Path(asset_root).is_absolute():
        raise ValueError("absolute asset root required")
    root = Path(asset_root).resolve()
    if not root.is_dir():
        raise ValueError("asset root must be a directory")
    for asset in data["assets"].values():
        path = Path(asset["path"]).resolve()
        if root not in path.parents:
            raise ValueError("asset outside asset root")


def hero_page(data):
    pictures = [(index, page) for index, page in enumerate(data["pages"]) if page.get("image")]
    if not pictures:
        return None
    if data.get("comparison"):
        return pictures[0][0]
    rooms = [(index, page) for index, page in pictures if page.get("purpose") == "room_render"]
    return min(rooms, key=lambda item: cover_room_priority(item[1]), default=pictures[0])[0]


def entry_assets(data, entry):
    names = []
    if entry["kind"] == "cover":
        index = hero_page(data)
        if index is not None:
            names.append(data["pages"][index]["image"])
    elif entry["kind"] in ("illustration", "comparison"):
        page = data["pages"][entry["page"]]
        names.extend(page.get(key) for key in ("image", "plan_image") if page.get(key))
    return list(dict.fromkeys(names))


def lossless_assets(data, entry):
    """Keep drawings exact; room perspectives may use the existing JPEG policy."""
    if entry["kind"] == "cover":
        index = hero_page(data)
        if index is not None and data["pages"][index].get("purpose") == "color_plan":
            return {data["pages"][index]["image"]}
        return set()
    if entry["kind"] not in ("illustration", "comparison"):
        return set()
    page = data["pages"][entry["page"]]
    result = {page["plan_image"]} if page.get("plan_image") else set()
    if page.get("purpose") == "color_plan":
        result.add(page["image"])
    if entry["kind"] == "comparison":
        result.add(page["image"])
    return result


def entry_source(data, entry):
    source = {"entry": entry, "assets": {}}
    kind = entry["kind"]
    if kind == "cover":
        source["fields"] = {key: data.get(key, "") for key in ("title", "subtitle", "date")}
        index = hero_page(data)
        source["hero"] = data["pages"][index] if index is not None else None
    elif kind == "description":
        source["sections"] = [data["sections"][index] for index in entry["sections"]]
    elif kind in ("illustration", "comparison"):
        source["page"] = data["pages"][entry["page"]]
        if "section" in entry:
            source["section"] = data["sections"][entry["section"]]
    elif kind == "materials":
        source["section"] = data["sections"][entry["section"]]
    for name in entry_assets(data, entry):
        source["assets"][name] = digest_file(data["assets"][name]["path"])
    return source


def entry_hash(data, entry):
    return digest_bytes(canonical(entry_source(data, entry)))


def load_entry_assets(data, entry, asset_root):
    names = entry_assets(data, entry)
    subset = {name: data["assets"][name] for name in names}
    pages = []
    if names:
        pages = [{"title": entry["title"], "image": names[0]}]
        if len(names) > 1:
            pages[0]["plan_image"] = names[1]
    return render.load_assets({"pages": pages, "assets": subset,
                               "comparison": entry["kind"] == "comparison"}, asset_root)


def compose_entry(data, entry, fonts, assets, repairs):
    book = Book(data, fonts, assets, repairs)
    kind = entry["kind"]
    if kind == "cover":
        book.cover()
    elif kind == "description":
        book.new("设计说明")
        for position, index in enumerate(entry["sections"]):
            if position:
                book.y += 18
            section = data["sections"][index]
            book.heading(section["title"], ("title", index), 48)
            book.prose(section["content"], ("content", index))
    elif kind == "illustration":
        room = None
        if "section" in entry:
            room = (entry["section"], data["sections"][entry["section"]])
        book.illustration(entry["page"], data["pages"][entry["page"]], room)
    elif kind == "comparison":
        book.comparison(entry["page"], data["pages"][entry["page"]])
    elif kind == "materials":
        index = entry["section"]
        section = data["sections"][index]
        book.new("材料清单")
        book.heading(section["title"], ("title", index))
        for part in material_parts(section["content"]):
            if isinstance(part, str):
                book.prose(part, ("content", index))
            else:
                book.table(section["title"], part, ("content", index))
    else:
        raise ValueError("unsupported page contract")
    return book


def source_fragments(book):
    fields = {}
    for sheet in book.sheets:
        for text, *_, key in sheet.words:
            if key is not None:
                fields.setdefault(key, []).append(text)
    return fields


def material_text(text):
    parts = []
    for line in text.splitlines():
        plain = line.replace("|", "").strip()
        if "|" in line and "-" in plain and not plain.strip(" :-"):
            continue
        parts.append(plain)
    return "".join(parts)


def verify_entry_source(data, entry, book):
    fields = source_fragments(book)

    def check(key, expected, transform=lambda value: value):
        actual = "".join(fields.pop(key, []))
        if compact(transform(actual)) != compact(transform(expected)):
            raise ValueError("page source text mismatch")

    kind = entry["kind"]
    if kind == "cover":
        for field in ("title", "subtitle", "date"):
            check(field, data.get(field, ""))
    elif kind == "description":
        for index in entry["sections"]:
            section = data["sections"][index]
            check(("title", index), section["title"])
            check(("content", index), section["content"])
    elif kind in ("illustration", "comparison"):
        index = entry["page"]
        page = data["pages"][index]
        check(("page", index), page["title"])
        check(("note", index), page.get("note", ""))
        if "section" in entry:
            section_index = entry["section"]
            section = data["sections"][section_index]
            if section["title"] != page["title"]:
                check(("title", section_index), section["title"])
            check(("content", section_index), section["content"])
    elif kind == "materials":
        index = entry["section"]
        section = data["sections"][index]
        check(("title", index), section["title"])
        check(("content", index), section["content"], material_text)
    if fields:
        raise ValueError("unexpected page source fragments")


def contract_starts(entries):
    labels = {"description": "设计说明",
              "comparison": "分层对照", "materials": "材料清单"}
    starts = {}
    for number, entry in enumerate(entries[1:], 2):
        label = entry.get("group", labels.get(entry["kind"], "设计图册"))
        starts.setdefault(label, number)
    return starts


def floor_page_numbers(data, entries):
    result = {}
    for number, entry in enumerate(entries, 1):
        if entry["kind"] != "illustration":
            continue
        page = data["pages"][entry["page"]]
        if page.get("purpose") == "color_plan":
            result[page.get("image")] = number
    return result


def decorate_entry(data, entries, number, book):
    sheet = book.sheets[0]
    entry = entries[number - 1]
    if entry["kind"] == "cover":
        starts = contract_starts(entries)
        if starts:
            slot = WIDTH / len(starts)
            for index, (name, target) in enumerate(starts.items()):
                x = LEFT + index * slot
                sheet.text(f"{target:02d}", x, END - 5, book.serif, 12, BRONZE)
                sheet.text(name, x + 24, END - 5, book.sans, 10)
                sheet.links.append((target, x, END - 22, slot, 22))
    if sheet.inset and len(sheet.pictures) > 1:
        plan = sheet.pictures[1][0]
        target = floor_page_numbers(data, entries).get(plan)
        if target:
            _, x, y, width, height = sheet.pictures[1]
            sheet.text(f"见第 {target:02d} 页", LEFT + 74, y - 12, book.sans, 9, BRONZE)
            sheet.links.append((target, x, y - 26, width, height + 26))
    label = sheet.kind
    if sheet.table_rows:
        label = f"{sheet.kind}    01 - {sheet.table_rows:02d}"
    sheet.text("甲 第 灵 光", LEFT, 40, book.bold, 12)
    sheet.text(label, W - LEFT - pdfmetrics.stringWidth(label, book.sans, 9), 40, book.sans, 9, MUTED)
    sheet.rects += [(LEFT, 54, WIDTH, .6, HAIRLINE), (LEFT, H - 53, WIDTH, .6, HAIRLINE)]
    sheet.text("J I A D I    /    D E S I G N", LEFT, H - 31, book.sans, 8, MUTED)
    folio = f"{number:02d}   /   {len(entries):02d}"
    sheet.text(folio, W - LEFT - pdfmetrics.stringWidth(folio, book.sans, 9), H - 31, book.sans, 9, book.accent)


def draw_single(book, path):
    links = list(book.sheets[0].links)
    book.sheets[0].links.clear()
    try:
        render.draw(book, path)
        verify_file(path, book)
    finally:
        book.sheets[0].links[:] = links
    return links


def preview(pdf, output, pdftoppm):
    if not pdftoppm or not Path(pdftoppm).is_absolute():
        raise ValueError("absolute pdftoppm path required")
    prefix = output.with_suffix("")
    subprocess.run([pdftoppm, "-f", "1", "-l", "1", "-singlefile", "-scale-to-x", "1100",
                    "-scale-to-y", "-1", str(pdf), str(prefix)], check=True,
                   timeout=50, env=raster_environment(pdftoppm),
                   stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
    rendered = prefix.with_suffix(".ppm")
    if not rendered.is_file():
        raise ValueError("missing page preview")
    with Image.open(rendered) as image:
        if image.width != 1100 or image.getbbox() is None:
            raise ValueError("invalid page preview")
        image.save(output, format="PNG", compress_level=3)
    rendered.unlink()


def current_receipt(output_dir, number, expected_hash, expected_outline):
    receipt_path = output_dir / f"page-{number}.json"
    pdf = output_dir / f"page-{number}.pdf"
    png = output_dir / f"page-{number}.png"
    if not receipt_path.is_file() or not pdf.is_file() or not png.is_file():
        return None
    try:
        receipt = json.loads(receipt_path.read_text(encoding="utf-8"))
        valid = (receipt.get("page") == number
                 and receipt.get("page_hash") == expected_hash
                 and receipt.get("outline_hash") == expected_outline
                 and receipt.get("checks") == PAGE_CHECKS
                 and receipt.get("pdf_sha256") == digest_file(pdf)
                 and receipt.get("png_sha256") == digest_file(png)
                 and len(PdfReader(pdf, strict=True).pages) == 1)
        return receipt if valid else None
    except (OSError, ValueError, PdfReadError, json.JSONDecodeError):
        return None


def render_page(data, number, output_dir, font_dir, asset_root, pdftoppm):
    render.validate(data)
    validate_asset_root(data, asset_root)
    entries = page_contract(data)
    if number < 1 or number > len(entries):
        raise ValueError("page outside fixed outline")
    entry = entries[number - 1]
    expected_outline = outline_hash(entries)
    expected_hash = entry_hash(data, entry)
    cached = current_receipt(output_dir, number, expected_hash, expected_outline)
    if cached:
        result = {key: cached[key] for key in ("page", "total", "checks", "attempts")}
        result["cached"] = True
        return result

    fonts = render.register_fonts(font_dir)
    repairs = set()
    output_dir.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output_dir) as temporary:
        temporary = Path(temporary)
        candidate = temporary / f"page-{number}.pdf"
        preview_path = temporary / f"page-{number}.png"
        assets = load_entry_assets(data, entry, asset_root)
        if assets:
            assets = render.encode_for_pdf(assets, temporary, lossless_assets(data, entry))
            if set(assets) - lossless_assets(data, entry):
                repairs.add("image_encoding")
        for attempt in range(1, 4):
            book = compose_entry(data, entry, fonts, assets, repairs)
            if len(book.sheets) != 1:
                # A spill creates a continuation before check_layout sees an
                # overflow. Try the existing body and leading presets in turn.
                if entry["kind"] == "description" and attempt < 3:
                    repairs.discard("expand_text")
                    repairs.add("text_tail" if "overflow" in repairs else "overflow")
                    continue
                raise ValueError(f"page source exceeds fixed page: {entry['title']}")
            verify_entry_source(data, entry, book)
            issues = check_layout(book)
            if issues - repairs:
                repairs.update(issues)
                continue
            if "overflow" in issues:
                raise ValueError("page layout overflow after reflow")
            decorate_entry(data, entries, number, book)
            links = draw_single(book, candidate)
            try:
                verify_pixels(candidate, book, pdftoppm)
            except (ValueError, PdfReadError):
                if "rebuild" in repairs or attempt == 3:
                    raise
                repairs.add("rebuild")
                continue
            preview(candidate, preview_path, pdftoppm)
            receipt = {
                "page": number, "total": len(entries), "title": entry["title"],
                "kind": entry["kind"], "checks": PAGE_CHECKS, "attempts": attempt,
                "adjustments": sorted(repairs), "page_hash": expected_hash,
                "outline_hash": expected_outline, "pdf_sha256": digest_file(candidate),
                "png_sha256": digest_file(preview_path),
                "links": [{"target": target, "rect": [x, y, width, height]}
                          for target, x, y, width, height in links],
            }
            os.replace(candidate, output_dir / f"page-{number}.pdf")
            os.replace(preview_path, output_dir / f"page-{number}.png")
            receipt_path = temporary / f"page-{number}.json"
            receipt_path.write_text(json.dumps(receipt, ensure_ascii=False, sort_keys=True), encoding="utf-8")
            os.replace(receipt_path, output_dir / f"page-{number}.json")
            return {"page": number, "total": len(entries), "checks": PAGE_CHECKS,
                    "attempts": attempt, "cached": False}
    raise ValueError("page layout did not converge")


def deduplicate_images(writer):
    """Point repeated embedded drawings at one PDF object before publication."""
    seen = {}
    decoded = {}
    for page in writer.pages:
        resources = page.get("/Resources")
        xobjects = resources.get("/XObject") if resources else None
        if not xobjects:
            continue
        xobjects = xobjects.get_object()
        for name, reference in list(xobjects.items()):
            obj = reference.get_object()
            if obj.get("/Subtype") != "/Image":
                continue
            rendering = tuple(str(obj.get(key)) for key in
                              ("/ColorSpace", "/BitsPerComponent", "/Decode",
                               "/ImageMask", "/Mask", "/SMask"))
            # ReportLab repeats each plan on its rooms' locator maps. Reuse
            # only byte-identical streams with the same parameter-free codec
            # chain in this one booklet. Still compare the decoded digest so
            # different compressed representations continue to deduplicate.
            raw = getattr(obj, "_data", None)
            filters = obj.get("/Filter")
            codecs = tuple(filters) if isinstance(filters, list) else (filters,)
            if (isinstance(raw, bytes) and "/DecodeParms" not in obj and "/DP" not in obj
                    and codecs in (("/FlateDecode",), ("/DCTDecode",),
                                   ("/ASCII85Decode", "/FlateDecode"),
                                   ("/ASCII85Decode", "/DCTDecode"))):
                key = (codecs, raw)
                if key not in decoded:
                    decoded[key] = digest_bytes(obj.get_data())
                digest = decoded[key]
            else:
                digest = digest_bytes(obj.get_data())
            signature = (obj.get("/Width"), obj.get("/Height"), rendering, digest)
            if signature in seen:
                xobjects[name] = seen[signature]
            else:
                seen[signature] = reference


def verify_assembled_pixels(pdf, output_dir, total, pdftoppm, temporary):
    if not pdftoppm or not Path(pdftoppm).is_absolute():
        raise ValueError("absolute pdftoppm path required")
    prefix = temporary / "booklet-page"
    subprocess.run([pdftoppm, "-scale-to-x", "1100", "-scale-to-y", "-1",
                    str(pdf), str(prefix)], check=True, timeout=120,
                   env=raster_environment(pdftoppm), stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
    rendered = sorted(temporary.glob("booklet-page-*.ppm"),
                      key=lambda path: int(path.stem.rsplit("-", 1)[-1]))
    if len(rendered) != total:
        raise ValueError("missing rasterized booklet page")
    for number, raster in enumerate(rendered, 1):
        with Image.open(raster) as actual, Image.open(output_dir / f"page-{number}.png") as expected:
            actual = actual.convert("RGB")
            expected = expected.convert("RGB")
            if actual.size != expected.size:
                raise ValueError("booklet preview geometry mismatch")
            # After the size and RGB checks, exact byte equality checks every
            # channel, including a one-unit change at the very last pixel.
            if actual.tobytes() != expected.tobytes():
                raise ValueError(f"booklet changed checked page pixels: {number}")


def finish(data, output_dir, asset_root, pdftoppm):
    render.validate(data)
    validate_asset_root(data, asset_root)
    entries = page_contract(data)
    expected_outline = outline_hash(entries)
    receipts = []
    for number, entry in enumerate(entries, 1):
        receipt = current_receipt(output_dir, number, entry_hash(data, entry), expected_outline)
        if not receipt:
            raise ValueError(f"missing checked page {number}")
        receipts.append(receipt)

    with tempfile.TemporaryDirectory(dir=output_dir) as temporary:
        temporary = Path(temporary)
        candidate = temporary / "booklet.pdf"
        writer = PdfWriter()
        source_text = []
        for number in range(1, len(entries) + 1):
            source = PdfReader(output_dir / f"page-{number}.pdf", strict=True)
            source_text.append(compact(source.pages[0].extract_text()))
            writer.append(source, import_outline=False)
        for number, entry in enumerate(entries):
            writer.add_outline_item(entry["title"], number)
        for page_index, receipt in enumerate(receipts):
            for link in receipt.get("links", []):
                target = link["target"] - 1
                x, y, width, height = link["rect"]
                annotation = writer.add_annotation(page_index, Link(
                    rect=(x, H - y - height, x + width, H - y), target_page_index=target))
                # pypdf 6.13 leaves an integer in /Dest when supplied an index.
                # PDF viewers require the destination page's indirect object.
                annotation[NameObject("/Dest")][0] = writer.pages[target].indirect_reference
        deduplicate_images(writer)
        writer.add_metadata({"/Title": data["title"], "/Author": "甲第灵光"})
        with candidate.open("wb") as handle:
            writer.write(handle)
        if candidate.stat().st_size > MAX_BOOKLET_BYTES:
            raise ValueError("booklet exceeds publication limit")
        checked = PdfReader(candidate, strict=True)
        if len(checked.pages) != len(entries):
            raise ValueError("booklet page count mismatch")
        if [item.title for item in checked.outline] != [entry["title"] for entry in entries]:
            raise ValueError("booklet outline mismatch")
        if [compact(page.extract_text()) for page in checked.pages] != source_text:
            raise ValueError("booklet changed checked page text")
        actual_links = sum(len(page.get("/Annots", [])) for page in checked.pages)
        expected_links = sum(len(receipt.get("links", [])) for receipt in receipts)
        if actual_links != expected_links:
            raise ValueError("booklet link mismatch")
        for page, receipt in zip(checked.pages, receipts):
            annotations = [item.get_object() for item in page.get("/Annots", [])]
            if len(annotations) != len(receipt.get("links", [])):
                raise ValueError("booklet page link mismatch")
            for annotation, link in zip(annotations, receipt.get("links", [])):
                expected = checked.pages[link["target"] - 1].indirect_reference
                destination = annotation.get("/Dest", [])
                if not destination or destination[0] != expected:
                    raise ValueError("booklet link destination mismatch")
        verify_assembled_pixels(candidate, output_dir, len(entries), pdftoppm, temporary)
        digest = digest_file(candidate)
        os.replace(candidate, output_dir / "booklet.pdf")
        receipt = {"total": len(entries), "checks": FINISH_CHECKS, "attempts": 1,
                   "sha256": digest, "checked_pages": len(entries), "links": actual_links}
        receipt_path = temporary / "booklet.json"
        receipt_path.write_text(json.dumps(receipt, ensure_ascii=False, sort_keys=True), encoding="utf-8")
        os.replace(receipt_path, output_dir / "booklet.json")
        return receipt


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=("page", "finish"))
    parser.add_argument("--input", required=True)
    parser.add_argument("--asset-root", required=True)
    parser.add_argument("--font-dir", default="")
    parser.add_argument("--pdftoppm", default="")
    parser.add_argument("--output-dir", required=True)
    parser.add_argument("--page", type=int)
    args = parser.parse_args()
    input_path = Path(args.input)
    output_dir = Path(args.output_dir)
    if not input_path.is_absolute() or not output_dir.is_absolute():
        parser.error("--input and --output-dir must be absolute")
    if args.action == "page" and args.page is None:
        parser.error("page action requires --page")
    if args.action == "finish" and args.page is not None:
        parser.error("finish action does not accept --page")
    with input_path.open(encoding="utf-8") as handle:
        data = json.load(handle)
    result = (render_page(data, args.page, output_dir, args.font_dir, args.asset_root, args.pdftoppm)
              if args.action == "page" else finish(data, output_dir, args.asset_root, args.pdftoppm))
    print(json.dumps(result, ensure_ascii=False, sort_keys=True))


if __name__ == "__main__":
    render.run_cli(main)
