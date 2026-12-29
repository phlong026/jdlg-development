"""Opt-in QA of annotated lower dimension rows in the original comparison fixture.

Requires the private inputs used by TestComparisonReplayFourFloors. No OCR or
drawing-provider dependency is introduced into the server or renderer.
"""
import os
import unittest


class DimensionRegression(unittest.TestCase):
    def test_segment_change_cannot_be_hidden_by_the_correct_total(self):
        expected = [3900, 120, 1960, 120, 5500, 11600]
        self.assertEqual(compare(expected, expected), "match")
        self.assertEqual(compare(expected, [3900, 120, 1980, 120, 5500, 11600]), "mismatch")
        self.assertEqual(compare(expected, [3900, 120, 1980, 120, 5480, 11600]), "mismatch")
        self.assertEqual(compare(expected, [3900, 120, None, 120, 5500, 11600]), "review")
        self.assertEqual(compare(expected, expected[1:]), "review")
        self.assertEqual(compare([300, 400, 710], [300, 400, 710]), "review")

    def test_original_delivery_has_a_confirmed_twenty_millimetre_conflict(self):
        if not os.environ.get("JDLG_COMPARISON_ZIP"):
            self.skipTest("private original comparison archive required")
        rows = audit()
        self.assertEqual([row["status"] for row in rows], ["match", "mismatch", "match", "match"])
        self.assertEqual(rows[1]["differences_mm"], {3: 20})
        self.assertEqual(rows[1]["sum_error_mm"], 20)


def compare(original, rendered):
    if (len(original) < 3 or len(original) != len(rendered)
            or any(type(n) is not int or n <= 0 for n in original + rendered)
            or sum(original[:-1]) != original[-1]):
        return "review"
    if original != rendered or sum(rendered[:-1]) != rendered[-1]:
        return "mismatch"
    return "match"


# Word centres in the annotated bottom band (60, 1260, 1988, 1460) of these
# specific 2048x1536 exports. Coordinates are test annotations, not design data.
LABELS = {
    1: ([540, 766, 1188], 65, 966, 116),
    2: ([501, 714, 818, 929, 1227], 91, 923, 143),
    4: ([490, 702, 808, 913, 1203], 55, 900, 103),
    5: ([496, 697, 802, 907, 1185], 57, 884, 106),
}


def source_values(page):
    lines = {}

    def visit(text, ctm, tm, *_):
        # The original CAD export uses unrotated horizontal dimension strings.
        value = text.strip()
        x, y = ctm[0] * tm[4] + ctm[4], ctm[3] * tm[5] + ctm[5]
        if value.isdecimal() and tm[0] > 0 and tm[1] == 0 and 0 < y < 900:
            lines.setdefault(round(y), []).append((x, int(value)))

    page.extract_text(visitor_text=visit)
    if len(lines) != 2 or len(lines[min(lines)]) != 1:
        return []
    return [n for y in sorted(lines, reverse=True) for _, n in sorted(lines[y])]


def label_value(band, x, y):
    import io
    import subprocess
    from PIL import ImageOps

    clip = band.crop((x - 45, y - 14, x + 45, y + 14)).convert("L")
    bounds = clip.point(lambda pixel: 255 if pixel < 128 else 0).getbbox()
    if not bounds:
        return None
    clip = clip.crop(bounds)
    readings = []
    # Compare line mode and word mode, never choose an OCR answer to match the original.
    for scale, mode in ((2, "7"), (3, "8")):
        image = ImageOps.expand(clip.resize((clip.width * scale, clip.height * scale)), 20, 255)
        buf = io.BytesIO()
        image.save(buf, format="PNG")
        result = subprocess.run(["tesseract", "stdin", "stdout", "-l", "eng", "--psm", mode,
                                 "-c", "tessedit_char_whitelist=0123456789"],
                                input=buf.getvalue(), capture_output=True, timeout=6, check=True)
        readings.append(result.stdout.decode().strip())
    a, b = readings
    return int(a) if a == b and a.isdecimal() else None


def audit():
    import zipfile
    from pathlib import Path
    from PIL import Image
    from pypdf import PdfReader

    source = PdfReader(Path(os.environ["JDLG_REPLAY_FIXTURE"]) / "input.pdf")
    if len(source.pages) != 5:
        raise ValueError("expected the annotated five-page input")
    rows = []
    with zipfile.ZipFile(os.environ["JDLG_COMPARISON_ZIP"]) as archive:
        for floor, (page, (xs, y, tx, ty)) in zip("一二三四", LABELS.items()):
            original = source_values(source.pages[page - 1])
            key = f"工作流一-逐层对照/D1P{page}-{floor}层彩平.png"
            with archive.open(key) as f, Image.open(f) as image:
                if image.size != (2048, 1536):
                    raise ValueError("annotation no longer fits the image")
                band = image.crop((60, 1260, 1988, 1460))
            rendered = [label_value(band, x, y) for x in xs] + [label_value(band, tx, ty)]
            status = compare(original, rendered)
            row = dict(source_page=page, status=status, labels=len(rendered))
            if status != "review":
                row["differences_mm"] = {i: b - a for i, (a, b) in enumerate(zip(original, rendered), 1) if a != b}
                row["sum_error_mm"] = sum(rendered[:-1]) - rendered[-1]
            rows.append(row)
    return rows


if __name__ == "__main__":
    import json
    import sys

    if sys.argv[1:] == ["--audit"]:
        results = audit()
        print(json.dumps(results))
        sys.exit(int(any(row["status"] != "match" for row in results)))
    unittest.main()
