"""Check the measured layout, the saved PDF content streams and every rasterized page."""
import os
import subprocess
import shutil
from collections import defaultdict
from pathlib import Path

from PIL import Image, ImageChops, ImageStat
from pypdf import PdfReader
from reportlab.lib.utils import ImageReader
from reportlab.pdfbase import pdfmetrics

from layout import END, H, LEFT, W


def compact(text):
    return "".join(text.split())


def verify_sources(book, matches):
    """Compare each field in the input with all its laid-out fragments, in order."""
    fields = defaultdict(list)
    for sheet in book.sheets:
        for text, *_, key in sheet.words:
            if key is not None:
                fields[key].append(text)

    def check(key, value):
        if compact("".join(fields.pop(key, []))) != compact(value):
            raise ValueError("source text mismatch")

    for field in ("title", "subtitle", "date"):
        check(field, book.data.get(field, ""))
    for i, page in enumerate(book.data["pages"]):
        check(("page", i), page["title"])
        check(("note", i), page.get("note", ""))
    images = [p for p in book.data["pages"] if p.get("image")]
    illustrated = [s for s in book.sheets[1:] if s.pictures]
    if len(images) != len(illustrated):
        raise ValueError("missing image sheet")
    order = ("image", "plan_image")
    if book.data.get("comparison"):
        order = ("plan_image", "image")
        if (len(book.sheets) != len(images) + 1
                or [link[0] for link in book.sheets[0].links] != list(range(2, len(images) + 2))):
            raise ValueError("missing comparison or directory entry")
    for page, sheet in zip(images, illustrated):
        if [page[k] for k in order if k in page] != [p[0] for p in sheet.pictures]:
            raise ValueError("missing or reordered image")
        if book.data.get("comparison"):
            _, ax, ay, aw, ah = sheet.pictures[0]
            _, bx, by, _, _ = sheet.pictures[1]
            if ax + aw > bx and ay + ah > by:
                raise ValueError("overlapping comparison pictures")
            for _, x, y, w, h in sheet.pictures:
                if (min(w, h) <= 0 or x < LEFT - .1 or x + w > W - LEFT + .1
                        or y < sheet.bands[0][2] or y + h > END + .1):
                    raise ValueError("comparison picture outside bounds")
        if bool(page.get("room_box")) != bool(sheet.marker):
            raise ValueError("missing room marker")
    merged = {idx for i, idx in matches.items()
              if book.data["sections"][idx]["title"] == book.data["pages"][i]["title"]}
    for idx, section in enumerate(book.data["sections"]):
        if idx not in merged:
            check(("title", idx), section["title"])
        value = section["content"]
        if section["kind"] == "table":
            # Drop only the alignment row, not a data row of missing-value dashes.
            rows = [line for line in value.splitlines() if line.strip()]
            check(("content", idx), "".join(rows[:1] + rows[2:]).replace("|", ""))
            continue
        if section["kind"] == "material_table":
            # Only the separators and the alignment row are Markdown syntax.
            # Read the original lines independently of the layout parser. A cap
            # or skipped cell there must not also shrink the acceptance criteria.
            def table_text(text):
                parts = []
                for line in text.splitlines():
                    plain = line.replace("|", "").strip()
                    if "|" in line and "-" in plain and not plain.strip(" :-"):
                        continue
                    parts.append(plain)
                return "".join(parts)

            actual = "".join(fields.pop(("content", idx), []))
            if compact(table_text(value)) != compact(table_text(actual)):
                raise ValueError("material content mismatch")
            continue
        check(("content", idx), value)
    if fields:
        raise ValueError("unexpected source fragments")


def check_layout(book):
    issues = set()
    descriptions = [sheet for sheet in book.sheets if sheet.kind == "设计说明" or book.report]
    if len(descriptions) == 1 and descriptions[0].bands[-1][2] < 540:
        issues.add("expand_text")
    for i, sheet in enumerate(book.sheets):
        last = 0
        for kind, top, bottom in sheet.bands:
            if top < last - .1 or bottom > END + .1:
                issues.add("overflow")
            last = bottom
        if (i or book.report) and (not sheet.bands or sheet.bands[-1][0] in ("heading", "header")):
            raise ValueError("orphan heading or blank sheet")
        if sheet.inset:
            _, x, y, width, height = sheet.pictures[1]
            _, _, top, _, main_height = sheet.pictures[0]
            if (x < LEFT - .1 or x + width > LEFT + sheet.inset or y + height > END
                    or y - 25 < top + main_height or min(width, height) <= 0):
                raise ValueError("floor plan outside column")
        if (sheet.continued or book.report and i) and last < 180:
            issues.add("text_tail")
        if i and sheet.table_rows and book.sheets[i-1].table_rows:
            prior = book.sheets[i-1]
            if prior.bands[-1][2] - last > 45 and not any(w[-1] and w[-1][0] == "title"
                                                            for w in sheet.words):
                issues.add("table_tail")
        baselines = {}
        for value, x, y, font, size, *_ in sheet.words:
            right = x + pdfmetrics.stringWidth(value, font, size)
            if x < LEFT - .1 or right > W - LEFT + .1 or y > END or y < size:
                issues.add("overflow")
            if x < baselines.get(y, 0) - .1:
                issues.add("overflow")
            baselines[y] = right
    return issues


def verify_picture(obj, path, page_number):
    # The wrong room or floor can have exactly the same size and luminance.
    # ReportLab embeds JPEG files directly and losslessly compresses other pixels.
    if "/DCTDecode" in obj.get("/Filter", []):
        expected = Path(path).read_bytes()
    else:
        expected = ImageReader(path).getRGBData()
    if obj.get_data() != expected:
        raise ValueError(f"PDF picture content mismatch on page {page_number}")


def verify_file(path, book):
    pdf = PdfReader(path, strict=True)
    if len(pdf.pages) != len(book.sheets):
        raise ValueError("PDF page count mismatch")
    outline = [(entry.title, pdf.get_destination_page_number(entry)) for entry in pdf.outline]
    if outline != [(title, i) for i, s in enumerate(book.sheets) for title in s.bookmarks]:
        raise ValueError("PDF outline mismatch")
    image_objects = {}
    for number, (page, sheet) in enumerate(zip(pdf.pages, book.sheets), 1):
        if abs(float(page.mediabox.width) - W) > .1 or abs(float(page.mediabox.height) - H) > .1:
            raise ValueError("unexpected media box")
        destinations = [a.get_object()["/Dest"][0] for a in page.get("/Annots", [])]
        if destinations != [pdf.pages[link[0] - 1].indirect_reference for link in sheet.links]:
            raise ValueError("incorrect PDF navigation")
        draws, positions, rectangles = [], [], []

        def visit(op, args, matrix, _tm):
            if op == b"Tm":
                positions.append(args)
            if op == b"re":
                rectangles.append(args)
            if op == b"Do":
                obj = page["/Resources"]["/XObject"][args[0]]
                if obj["/Subtype"] != "/Image":
                    raise ValueError("unexpected drawing")
                draws.append((obj["/Width"], obj["/Height"], matrix, obj))

        actual = page.extract_text(visitor_operand_before=visit)
        expected = "".join(word[0] for word in sheet.words)
        if compact(actual) != compact(expected) or "\ufffd" in actual:
            raise ValueError(f"PDF text mismatch on page {number}")
        if len(positions) != len(sheet.words):
            raise ValueError("missing PDF text positions")
        for matrix, (_, x, y, *_) in zip(positions, sheet.words):
            if any(abs(a - b) > .05 for a, b in zip(matrix, [1, 0, 0, 1, x, H - y])):
                raise ValueError("displaced PDF text")
        if len(draws) != len(sheet.pictures):
            raise ValueError("missing PDF picture")
        if sheet.marker:
            x, y, w, h = sheet.marker
            if not any(all(abs(a - b) < .05 for a, b in zip(rect, [x, H - y - h, w, h]))
                       for rect in rectangles):
                raise ValueError("missing or displaced room marker")
        for (iw, ih, m, obj), (name, x, y, w, h) in zip(draws, sheet.pictures):
            if name not in image_objects:
                verify_picture(obj, book.assets[name][0], number)
            ref = obj.indirect_reference
            if image_objects.setdefault(name, ref) != ref:
                raise ValueError("inconsistent floor plan or cover image")
            if (iw, ih) != book.assets[name][1:] or abs(iw * h - ih * w) > .1:
                raise ValueError("distorted PDF picture")
            if any(abs(a - b) > .05 for a, b in zip(m, [w, 0, 0, h, x, H - y - h])):
                raise ValueError("displaced PDF picture")


def picture_signature(path):
    # Use luminance averaged over cells so subpixel offsets and downsampling
    # do not flag high-resolution linework or the small vector locator box.
    with Image.open(path) as image:
        if "A" in image.getbands() or "transparency" in image.info:
            rgba = image.convert("RGBA")
            image = Image.alpha_composite(Image.new("RGBA", image.size, "white"), rgba)
        return image.convert("L").resize((8, 8), Image.Resampling.BOX)


def raster_environment(binary):
    """Use the relocated Poppler bundle's full Fontconfig for this child only."""
    if any(key in os.environ for key in ("FONTCONFIG_FILE", "FONTCONFIG_PATH", "FONTCONFIG_SYSROOT")):
        return None
    # A packaged launcher and the nested native executable can both be selected
    # as pdftoppm. The compiled-in build prefix no longer exists after relocation.
    launcher = Path(binary).resolve()
    if launcher.parent.parts[-2:] == ("bin", "override"):
        root = launcher.parents[2] / "native/poppler/poppler"
    elif launcher.parent.parts[-3:] == ("native", "poppler", "bin"):
        root = launcher.parents[1] / "poppler"
    elif launcher.parent.parts[-3:] == ("poppler", "poppler", "bin"):
        root = launcher.parents[1]
    else:
        return None
    config = root / "etc/fonts/fonts.conf"
    if not config.is_file() or not (root / "bin/pdftoppm").is_file():
        return None
    return dict(os.environ, FONTCONFIG_FILE=str(config), FONTCONFIG_PATH=str(config.parent))


def verify_pixels(path, book, pdftoppm=None):
    sheets = book.sheets
    signatures = {}
    # Use the same local Poppler renderer as reportpdf/review.py. A single
    # bounded process avoids loading every full-resolution page into Python.
    binary = pdftoppm or shutil.which("pdftoppm")
    if not binary or not Path(binary).is_absolute():
        raise ValueError("absolute pdftoppm path required")
    prefix = Path(path).parent / "sheet"
    # A failed visual pass can leave pages behind before an automatic rebuild.
    for stale in prefix.parent.glob("sheet-*.pgm"):
        stale.unlink()
    subprocess.run([binary, "-scale-to", "720", "-gray", str(path), str(prefix)],
                   check=True, timeout=50, env=raster_environment(binary),
                   stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
    files = sorted(prefix.parent.glob("sheet-*.pgm"), key=lambda f: int(f.stem.split("-")[-1]))
    if len(files) != len(sheets):
        raise ValueError("missing rasterized page")
    for n, (file, sheet) in enumerate(zip(files, sheets), 1):
        with Image.open(file) as raster:
            sx, sy = raster.width / W, raster.height / H
            # Exclude running heads and folios so they cannot hide an empty page.
            body = raster.crop((0, int(62 * sy), raster.width, int((END + 8) * sy)))
            ink = ImageChops.invert(body).point(lambda v: 255 if v > 38 else 0).getbbox()
            if not ink or ink[0] < (LEFT - 3) * sx or ink[2] > (W - LEFT + 3) * sx:
                raise ValueError(f"blank or clipped page {n}")
            for text, x, y, font, size, _, source in sheet.words:
                # Extractable text can be covered or share its background color.
                # Ignore punctuation-only fragments at this preview resolution.
                if source is None or not any(c.isalnum() for c in text):
                    continue
                right = x + pdfmetrics.stringWidth(text, font, size)
                line = raster.crop((round(x*sx), round((y-size)*sy), round(right*sx), round((y+1)*sy)))
                lo, hi = line.getextrema()
                if hi - lo < 16:
                    raise ValueError(f"invisible text on page {n}")
            for name, x, y, w, h in sheet.pictures:
                box = (round(x*sx), round(y*sy), round((x+w)*sx), round((y+h)*sy))
                picture = raster.crop(box)
                if picture.getextrema()[0] >= 250:
                    raise ValueError(f"blank picture on page {n}")
                if name not in signatures:
                    signatures[name] = picture_signature(book.assets[name][0])
                visible = picture.resize((8, 8), Image.Resampling.BOX)
                delta = ImageChops.difference(visible, signatures[name])
                if ImageStat.Stat(delta).mean[0] > 16:
                    raise ValueError(f"obscured or mismatched picture on page {n}")
        file.unlink()
