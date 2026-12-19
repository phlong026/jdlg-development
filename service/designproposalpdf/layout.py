"""Measure the booklet before drawing so pagination never depends on clipping."""
from dataclasses import dataclass, field
from functools import lru_cache
from math import ceil

from reportlab.lib.pagesizes import A4
from reportlab.pdfbase.pdfmetrics import stringWidth

W, H = A4
LEFT, TOP, END = 44, 78, H - 70
WIDTH = W - 2 * LEFT
INK, MUTED, BRONZE = "#252D29", "#5A625D", "#936231"
PAPER, HAIRLINE, DARK = "#F6F4EE", "#DCD8CE", "#30483F"
MAX_SHEETS = 256
REPORT_STYLES = {
    "work_report": ("工作汇报", "#70492E"),
    "market_analysis": ("市场分析", "#275951"),
    "business_plan": ("商业计划书", "#344C6B"),
    "general_report": ("综合报告", "#6D5131"),
}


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
                if char in "，。；：？！、）》」】,.;:!?%％" or para[i - 1] in "（《「【(":
                    if i > start + 1 and advance(para[i - 1], font, size) + cw <= limit:
                        end -= 1
                # Move the number with its decimal point, unit or closing punctuation.
                # A value wider than a column still wraps to avoid overflowing it.
                if para[end].isdigit() or para[end] in ".%％":
                    number = end
                    while number > start and (para[number - 1].isdigit() or para[number - 1] == "."):
                        number -= 1
                    if number > start:
                        end = number
                result.append(para[start:end].strip())
                used = stringWidth(para[end:i], font, size)
                start = end
            used += cw
        result.append(para[start:].strip())
    return [line for line in result if line]


def cover_room_priority(page):
    """Prefer a public room, retaining the original order within each group."""
    name = page["title"].rsplit("·", 1)[-1].replace(" ", "")
    if any(word in name for word in ("储物", "储藏", "杂物", "设备间", "洗衣", "卫生间",
                                     "洗手间", "浴室", "主卫", "次卫", "公卫", "私卫", "客卫")):
        return 2
    if any(word in name for word in ("客厅", "会客", "接待", "起居", "客餐厅", "家庭厅")):
        return 0
    return 1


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


def report_rows(text):
    """A report table is one complete Markdown table. Never publish malformed rows as prose."""
    source = [line.strip() for line in text.splitlines() if line.strip()]
    parts = material_parts(text)
    if len(parts) != 1 or not isinstance(parts[0], list) or len(parts[0]) + 1 != len(source):
        raise ValueError("report table requires header, separator and data")
    rows = parts[0]
    separator = source[1].removeprefix("|").removesuffix("|").split("|")
    if len(separator) != len(rows[0]) or not all(rows[0]):
        raise ValueError("invalid report table header")
    return rows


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
        self.report, self.accent = REPORT_STYLES.get(data.get("report_type"), ("", BRONZE))
        self.compact_report = bool(self.report) and "text_tail" in repairs
        self.heading_style = (17, 25, 9) if self.report else (21, 31, 18)
        if self.compact_report:
            self.heading_style = (17, 23, 6)
        elif self.report and "expand_text" in repairs:
            self.body_size, self.leading = 12, 23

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
        comparison = self.data.get("comparison")
        page = self.new("户型对照" if comparison else "设计方案")
        page.bookmarks.append(self.data["title"])
        margin = LEFT
        page.rects.append((margin, 106, 34, 2.5, BRONZE))
        page.text("平 面 图 渲 染 对 照" if comparison else "室 内 设 计 方 案",
                  margin, 137, self.sans, 10, BRONZE)
        self.y = 164
        for field, size, face, color in (("title", 39, self.bold, INK),
                                         ("subtitle", 13, self.sans, MUTED)):
            if not self.data.get(field):
                continue
            text = self.data[field]
            while size > 12 and len(lines(text, face, size, WIDTH)) > 3:
                size -= 2
            rows = lines(text, face, size, WIDTH)
            if field == "title" and not comparison and len(rows) > 1 and len(text.splitlines()) == 1:
                # Keep the title prominent. If a single line would need small
                # type, balance the measured width over the existing lines.
                units = stringWidth(text.expandtabs(2), face, 1)
                fit = int(WIDTH / units)
                if fit >= 30:
                    size = min(size, fit)
                    rows = lines(text, face, size, WIDTH)
                else:
                    width = min(WIDTH, ceil(units / len(rows)) * size)
                    balanced = lines(text, face, size, width)
                    if len(balanced) == len(rows):
                        rows = balanced
            for line in rows:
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
            rooms = (p for p in pictures if p.get("purpose") == "room_render")
            hero = pictures[0] if comparison else min(rooms, key=cover_room_priority, default=pictures[0])
            self.y += 20
            available = (self.comparison_index() if comparison else END - 48) - self.y
            if available < 110:
                raise ValueError("cover title too large")
            _, w, h = self.assets[hero["image"]]
            self.y += max(0, available - (W - 2 * margin) * h / w) / 2
            self.picture(hero["image"], available)
        else:
            page.rects.append((margin, END - 8, WIDTH, 1, BRONZE))

    def comparison_index(self):
        """All selected plans fit in a linked grid. Full titles also appear as bookmarks."""
        pages = self.data["pages"]
        columns = min(4, len(pages))
        slot = WIDTH / columns
        y = END - 21 * ((len(pages) + columns - 1) // columns)
        self.sheet.rects.append((LEFT, y - 10, WIDTH, .6, HAIRLINE))
        for i, page in enumerate(pages):
            row, column = divmod(i, columns)
            x, top = LEFT + column * slot, y + row * 21
            label = lines(page["title"], self.sans, 10, slot - 39)
            self.sheet.text(f"{i + 2:02d}", x, top + 14, self.serif, 12, BRONZE)
            self.sheet.text(label[0] + ("…" if len(label) > 1 else ""),
                            x + 22, top + 14, self.sans, 10)
            self.sheet.links.append((i + 2, x, top, slot, 21))
        return y - 29

    def comparison(self, i, page):
        sheet = self.new("分层对照")
        self.heading(page["title"], ("page", i))
        panels = [(page["plan_image"], "原始平面图"), (page["image"], "彩色平面图")]
        gap, caption = 18, 27
        height = END - self.y
        if height < 200:
            raise ValueError("comparison title too large")
        # Give two portrait drawings adjacent columns; floor plans of the usual
        # landscape proportions get a full-width row each. Never crop to fit.
        side = all(self.assets[name][1] < self.assets[name][2] for name, _ in panels)
        width = (WIDTH - gap) / 2 if side else WIDTH
        panel_height = height if side else (height - gap) / 2
        if side:
            panel_height = min(panel_height, caption + max(
                width * self.assets[name][2] / self.assets[name][1] for name, _ in panels))
            self.y += (height - panel_height) / 2
        for j, (name, label) in enumerate(panels):
            x = LEFT + j * (width + gap) if side else LEFT
            top = self.y if side else self.y + j * (panel_height + gap)
            sheet.rects.append((x, top, 2.5, 13, MUTED if j == 0 else BRONZE))
            sheet.text(label, x + 10, top + 11, self.bold, 12, INK if j == 0 else BRONZE)
            _, iw, ih = self.assets[name]
            scale = min(width / iw, (panel_height - caption) / ih)
            w, h = iw * scale, ih * scale
            sheet.pictures.append((name, x + (width - w) / 2,
                                   top + caption + (panel_height - caption - h) / 2, w, h))
        sheet.band("pair", self.y, panel_height if side else height)

    def measure_heading(self, title, indent):
        size, step, gap = self.heading_style
        title_lines = lines(title, self.bold, size, WIDTH - indent)
        return title_lines, len(title_lines) * step + gap

    def heading(self, title, key, reserve=0):
        numbered = self.sheet.kind == "设计说明" or bool(self.report)
        indent = 38 if numbered else self.sheet.inset
        size, step, gap = self.heading_style
        title_lines, height = self.measure_heading(title, indent)
        if self.y + height + reserve > END:
            self.new(self.sheet.kind)
            indent = 38 if numbered else 0
            title_lines, height = self.measure_heading(title, indent)
        self.sheet.band("heading", self.y, height)
        if key is not None:
            self.sheet.bookmarks.append(title)
        if numbered:
            if key is not None:
                self.number += 1
            self.sheet.text(f"{self.number:02d}", LEFT, self.y + size, self.serif, 13, self.accent)
        for line in title_lines:
            self.sheet.text(line, LEFT + indent, self.y + size + 1, self.bold, size, source=key)
            self.y += step
        self.y += gap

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
        padding = 10 if self.compact_report else 13
        heights = [max(map(len, row)) * 15 + padding for row in wrapped]
        _, heading = self.measure_heading(title, 38 if self.report else 0)
        full = END - TOP - heights[0] - heading
        stacked = any(height > full for height in heights[1:])
        if self.report:
            # Keep small comparisons together. A long table can start on the
            # current page and repeat its column labels on subsequent pages.
            reserve = 2 * self.leading if stacked else heights[0] + heights[1]
            if not stacked and sum(heights) <= (END - TOP) / 3:
                reserve = sum(heights)
            self.heading(title, ("title", key[1]), reserve)
        if stacked:
            # Even one cell may span several pages. Stack fields without cropping them.
            for row in rows:
                self.prose("\n".join(row), key)
            return
        total, index = len(rows), 1
        while index < total:
            if self.y + heights[0] + heights[index] > END:
                self.new(self.sheet.kind)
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
                bg = (self.accent if self.report else DARK) if j == 0 else (PAPER if j % 2 else "#FFFFFF")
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
            self.y += 8 if self.compact_report else 15
            index = stop
            if index < total:
                self.new(self.sheet.kind)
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

    def compose_report(self):
        """Start with the actual findings. A short report fits on a single sheet."""
        page = self.new(self.report)
        page.bookmarks.append(self.data["title"])
        page.rects.append((LEFT, self.y, 34, 2.5, self.accent))
        self.y += 14
        for field, size, face, color in (("title", 28, self.bold, INK),
                                         ("subtitle", 12, self.sans, MUTED),
                                         ("date", 10, self.sans, MUTED)):
            text = self.data.get(field, "")
            if text:
                for line in lines(text, face, size, WIDTH):
                    page.text(line, LEFT, self.y + size, face, size, color, field)
                    self.y += size * 1.4
                self.y += 5
        self.y += 12
        summary = self.data["sections"][0]
        title = lines(summary["title"], self.bold, 14, WIDTH - 36)
        body = lines(summary["content"], self.sans, 11.5, WIDTH - 36)
        height = len(title) * 21 + len(body) * 20 + 33
        if self.y + height <= END:
            page.band("summary", self.y, height)
            page.bookmarks.append(summary["title"])
            page.rects.extend([(LEFT, self.y, WIDTH, height, PAPER),
                               (LEFT, self.y, 3, height, self.accent)])
            self.y += 13
            for line in title:
                page.text(line, LEFT + 18, self.y + 14, self.bold, 14, self.accent, ("title", 0))
                self.y += 21
            self.y += 6
            for line in body:
                page.text(line, LEFT + 18, self.y + 12, self.sans, 11.5, INK, ("content", 0))
                self.y += 20
            self.y += 14
        else:
            # A long summary reflows like a chapter rather than being cut to fit a box.
            self.heading(summary["title"], ("title", 0), 2 * self.leading)
            self.prose(summary["content"], ("content", 0))
        for idx, section in enumerate(self.data["sections"][1:], 1):
            self.y += 8 if self.compact_report else 14
            if section["kind"] == "table":
                self.table(section["title"], report_rows(section["content"]), ("content", idx))
            else:
                # A short conclusion can fit on the previous sheet after reflow.
                # If it still spills, move the whole paragraph with its heading.
                reserve = 2
                if self.compact_report:
                    reserve = min(8, len(lines(section["content"], self.sans, self.body_size, WIDTH)))
                self.heading(section["title"], ("title", idx), reserve * self.leading)
                self.prose(section["content"], ("content", idx))

    def compose(self):
        if self.report:
            self.compose_report()
            return {}
        self.cover()
        sections = list(enumerate(self.data["sections"]))
        pages = list(enumerate(self.data["pages"]))
        if self.data.get("comparison"):
            for i, page in pages:
                self.comparison(i, page)
            return {}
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
