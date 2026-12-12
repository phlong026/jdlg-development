"""Measure the booklet before drawing so pagination never depends on clipping."""
from dataclasses import dataclass, field
from functools import lru_cache

from reportlab.lib.pagesizes import A4
from reportlab.pdfbase.pdfmetrics import stringWidth

W, H = A4
LEFT, TOP, END = 44, 78, H - 70
WIDTH = W - 2 * LEFT
INK, MUTED, BRONZE = "#252D29", "#5A625D", "#936231"
PAPER, HAIRLINE, DARK = "#F6F4EE", "#DCD8CE", "#30483F"
MAX_SHEETS = 256


@lru_cache(maxsize=16384)
def advance(char, font, size):
    return stringWidth(char, font, size)


def lines(text, font, size, width, narrow_rows=0, inset=0):
    """Break on measured glyph widths, keeping closing punctuation off the next line."""
    result = []
    for para in text.expandtabs(2).splitlines():
        start = 0
        used = 0
        for i, char in enumerate(para):
            cw = advance(char, font, size)
            limit = width - inset if len(result) < narrow_rows else width
            if used + cw > limit and i > start:
                end = i
                if char in "，。；：？！、）》」】,.;:!?" or para[i - 1] in "（《「【(":
                    if i > start + 1 and advance(para[i - 1], font, size) + cw <= limit:
                        end -= 1
                result.append(para[start:end].strip())
                used = stringWidth(para[end:i], font, size)
                start = end
            used += cw
        result.append(para[start:].strip())
    return [line for line in result if line]


def material_parts(text):
    """Keep prose, including notes before/after tables. Ambiguous rows stay readable."""
    parts, pending = [], []

    def flush():
        if not pending:
            return
        rows = [line.removeprefix("|").removesuffix("|").split("|") for line in pending]
        rows = [[cell.strip() for cell in row] for row in rows]
        if len(rows) > 1 and all(cell.strip(": ").strip("-") == "" and "-" in cell
                                 for cell in rows[1]):
            del rows[1]
        if len(rows) >= 2 and 2 <= len(rows[0]) <= 8 and any(rows[0]) and all(
                len(row) == len(rows[0]) and any(row) for row in rows):
            parts.append(rows)
        else:
            parts.append("\n".join(pending))
        pending.clear()

    for line in text.splitlines():
        line = line.strip()
        if "|" in line and "\\|" not in line:
            pending.append(line)
        else:
            flush()
            if line:
                parts.append(line)
    flush()
    return parts


@dataclass
class Sheet:
    kind: str
    # The rectangular bands are non-overlapping units (one row, paragraph or image).
    bands: list = field(default_factory=list)
    words: list = field(default_factory=list)
    rects: list = field(default_factory=list)
    pictures: list = field(default_factory=list)
    table_rows: int = 0
    continued: bool = False
    bookmarks: list = field(default_factory=list)
    links: list = field(default_factory=list)
    inset: float = 0
    marker: tuple = ()

    def text(self, value, x, y, font, size, color=INK, source=None):
        self.words.append((value, x, y, font, size, color, source))

    def band(self, kind, top, height):
        self.bands.append((kind, top, top + height))


class Book:
    def __init__(self, data, fonts, assets, repairs):
        self.data, self.assets = data, assets
        self.serif, self.bold, self.sans = fonts
        self.repairs = repairs
        self.sheets = []
        self.materials = 0
        self.body_size = 11 if "overflow" not in repairs else 10
        self.leading = self.body_size + (8 if "text_tail" in repairs else 10)
        self.number = 0

    def new(self, kind, continued=False):
        if len(self.sheets) >= MAX_SHEETS:
            raise ValueError("proposal exceeds page budget")
        self.sheet = Sheet(kind, continued=continued)
        self.sheets.append(self.sheet)
        self.y = TOP
        return self.sheet

    def picture(self, name, height, width=WIDTH):
        _, iw, ih = self.assets[name]
        scale = min(width / iw, height / ih)
        w, h = iw * scale, ih * scale
        self.sheet.pictures.append((name, (W - w) / 2, self.y, w, h))
        self.sheet.band("image", self.y, h)
        self.y += h

    def cover(self):
        page = self.new("设计方案")
        page.bookmarks.append(self.data["title"])
        margin = LEFT
        page.rects.append((margin, 106, 34, 2.5, BRONZE))
        page.text("室 内 设 计 方 案", margin, 137, self.sans, 10, BRONZE)
        self.y = 164
        for field, size, face, color in (("title", 39, self.bold, INK),
                                         ("subtitle", 13, self.sans, MUTED)):
            if not self.data.get(field):
                continue
            text = self.data[field]
            while size > 12 and len(lines(text, face, size, WIDTH)) > 3:
                size -= 2
            for line in lines(text, face, size, WIDTH):
                page.text(line, margin, self.y + size, face, size, color, field)
                self.y += size * 1.38
            self.y += 9
        self.y += 28
        if self.data.get("date"):
            for line in lines(self.data["date"], self.sans, 10, WIDTH):
                page.text(line, margin, self.y, self.sans, 10, MUTED, "date")
                self.y += 15
        pictures = [p for p in self.data["pages"] if p.get("image")]
        if pictures:
            hero = next((p for p in pictures if p.get("purpose") == "room_render"), pictures[0])
            self.y += 20
            available = END - self.y - 48
            if available < 110:
                raise ValueError("cover title too large")
            _, w, h = self.assets[hero["image"]]
            self.y += max(0, available - (W - 2 * margin) * h / w) / 2
            self.picture(hero["image"], available)
        else:
            page.rects.append((margin, END - 8, WIDTH, 1, BRONZE))

    def heading(self, title, key, reserve=0):
        numbered = self.sheet.kind == "设计说明"
        indent = 38 if numbered else self.sheet.inset
        title_lines = lines(title, self.bold, 21, WIDTH - indent)
        height = len(title_lines) * 31 + 18
        if self.y + height + reserve > END:
            self.new(self.sheet.kind)
            indent = 38 if numbered else 0
            title_lines = lines(title, self.bold, 21, WIDTH - indent)
            height = len(title_lines) * 31 + 18
        self.sheet.band("heading", self.y, height)
        if key is not None:
            self.sheet.bookmarks.append(title)
        if numbered:
            self.number += 1
            self.sheet.text(f"{self.number:02d}", LEFT, self.y + 21, self.serif, 13, BRONZE)
        for line in title_lines:
            self.sheet.text(line, LEFT + indent, self.y + 22, self.bold, 21, source=key)
            self.y += 31
        self.y += 18

    def prose(self, content, key):
        for paragraph in content.replace("\r\n", "\n").split("\n\n"):
            if paragraph.strip():
                self.paragraph(paragraph, key)
                self.y += 8
        self.y += 6

    def paragraph(self, content, key):
        size, leading = self.body_size, self.leading
        if self.sheet.kind == "设计说明" and "expand_text" in self.repairs:
            size, leading = 12, 24
        if self.sheet.inset:
            size, leading = 10.5, 18
        cap = int((END - self.y) // leading)
        body = lines(content, self.sans, size, WIDTH, cap, self.sheet.inset)
        start = 0
        while start < len(body):
            remaining = len(body) - start
            cap = int((END - self.y) // leading)
            if cap < min(2, remaining):
                self.new(self.sheet.kind, continued=True)
                continue
            n = min(cap, remaining)
            if remaining - n == 1 and n > 2:
                n -= 1
            if "text_tail" in self.repairs and 0 < remaining - n < 6 and n > 6:
                n = max(2, remaining - 6)
            self.sheet.band("text", self.y, n * leading)
            for line in body[start:start + n]:
                self.sheet.text(line, LEFT + self.sheet.inset, self.y + size + 1, self.sans, size, source=key)
                self.y += leading
            start += n
            if start < len(body):
                self.new(self.sheet.kind, continued=True)

    def table(self, title, rows, key):
        self.materials += len(rows) - 1
        # Give descriptions more space than codes without assuming fixed column names.
        sizes = [max(4, min(20, max(len(v) for v in column))) for column in zip(*rows)]
        widths = [48 + (WIDTH - 48 * len(sizes)) * size / sum(sizes) for size in sizes]
        wrapped = [[lines(c, self.sans, 10, w - 16) for c, w in zip(row, widths)] for row in rows]
        heights = [max(map(len, row)) * 15 + 13 for row in wrapped]
        full = END - TOP - heights[0] - 18 - 31 * len(lines(title, self.bold, 21, WIDTH))
        if any(height > full for height in heights[1:]):
            # Even one cell may span several pages. Stack fields without cropping them.
            for row in rows:
                self.prose("\n".join(row), key)
            return
        total, index = len(rows), 1
        while index < total:
            if self.y + heights[0] + heights[index] > END:
                self.new("材料清单")
                self.heading(title, None)
            available = END - self.y - heights[0]
            stop, used = index, 0
            while stop < total and used + heights[stop] <= available:
                used += heights[stop]
                stop += 1
            if stop == index:
                raise ValueError("table row too tall")
            if "table_tail" in self.repairs and stop < total:
                # Divide a short final spread between its two pages, keeping whole rows.
                rest = sum(heights[stop:])
                while stop > index + 1 and rest + heights[stop - 1] <= full:
                    h = heights[stop - 1]
                    if abs(used - rest - 2 * h) >= abs(used - rest):
                        break
                    used, rest, stop = used - h, rest + h, stop - 1
            for j in [0, *range(index, stop)]:
                height = heights[j]
                bg = DARK if j == 0 else (PAPER if j % 2 else "#FFFFFF")
                self.sheet.rects.append((LEFT, self.y, WIDTH, height, bg))
                self.sheet.band("row" if j else "header", self.y, height)
                x = LEFT
                for cell, w in zip(wrapped[j], widths):
                    for k, line in enumerate(cell):
                        self.sheet.text(line, x + 8, self.y + 17 + 15 * k, self.sans, 10,
                                        INK if j else "#FFFFFF", None if j == 0 and index > 1 else key)
                    x += w
                self.y += height
            self.sheet.table_rows += stop - index
            self.y += 15
            index = stop
            if index < total:
                self.new("材料清单")
                self.heading(title, None)

    def locator(self, page, has_note):
        # The right column is reserved only on this sheet. Longer notes flow on
        # in a full-width column. Room coordinates use the original top-left origin.
        sheet = self.sheet
        name = page["plan_image"]
        box = page.get("room_box")
        sheet.inset = 253
        sheet.text("区域定位" if box else "楼层平面", LEFT, self.y + 13, self.bold, 13)
        if has_note:
            sheet.text("空间说明", LEFT + sheet.inset, self.y + 13, self.bold, 13)
        self.y += 25
        _, iw, ih = self.assets[name]
        width = sheet.inset - 24
        scale = min(width / iw, (END - self.y - 4) / ih)
        w, h = iw * scale, ih * scale
        x = LEFT + (width - w) / 2
        sheet.pictures.append((name, x, self.y, w, h))
        if box:
            sheet.marker = (x + w * box["x"] / 100, self.y + h * box["y"] / 100,
                            w * box["width"] / 100, h * box["height"] / 100)

    def illustration(self, i, page, room):
        kind = {"room_render": "空间效果", "color_plan": "平面布局"}.get(page.get("purpose"), "设计图册")
        self.new(kind)
        self.heading(page["title"], ("page", i))
        note = page.get("note", "")
        reserve = 0
        if room:
            idx, section = room
            reserve += min(10, len(lines(section["content"], self.sans,
                                         self.body_size, WIDTH))) * self.leading + 46
            if section["title"] != page["title"]:
                reserve += 50
        if note:
            reserve += min(7, len(lines(note, self.sans, self.body_size, WIDTH))) * self.leading + 34
        height = min(END - self.y, max(160, END - self.y - reserve))
        if page.get("plan_image"):
            height = min(375, END - self.y - 265)
        if height < 80:
            raise ValueError("image title too large")
        _, w, h = self.assets[page["image"]]
        if not page.get("plan_image"):
            self.y += max(0, height - WIDTH * h / w) / 2
        self.picture(page["image"], height)
        self.y += 27
        if page.get("plan_image"):
            self.locator(page, note or (room and section["title"] == page["title"]))
        if note:
            self.prose(note, ("note", i))
        if room:
            if section["title"] != page["title"]:
                self.heading(section["title"], ("title", idx), 2 * self.leading)
            self.prose(section["content"], ("content", idx))

    def compose(self):
        self.cover()
        sections = list(enumerate(self.data["sections"]))
        pages = list(enumerate(self.data["pages"]))
        matches = {}
        for i, page in pages:
            if not page.get("image"):
                continue
            for idx, section in sections:
                if section["kind"] != "room_note" or idx in matches.values():
                    continue
                target = section.get("target_id")
                if (target and target == page.get("target_id")) or (
                        not target and section["title"] == page["title"]):
                    matches[i] = idx
                    break
        for idx, section in sections:
            if section["kind"] == "material_table" or idx in matches.values():
                continue
            if len(self.sheets) == 1:
                self.new("设计说明")
            else:
                self.y += 18
            self.heading(section["title"], ("title", idx), 48)
            self.prose(section["content"], ("content", idx))
        for i, page in pages:
            if page.get("image"):
                self.illustration(i, page, sections[matches[i]] if i in matches else None)
            else:
                if self.sheet.kind != "图纸索引":
                    self.new("图纸索引")
                self.sheet.bookmarks.append(page["title"])
                self.prose(page["title"], ("page", i))
                if page.get("note"):
                    self.prose(page["note"], ("note", i))
        for idx, section in sections:
            if section["kind"] != "material_table":
                continue
            self.new("材料清单")
            self.heading(section["title"], ("title", idx))
            for part in material_parts(section["content"]):
                if isinstance(part, str):
                    self.prose(part, ("content", idx))
                else:
                    self.table(section["title"], part, ("content", idx))
        return matches
