"""Read back the two private four-floor workflow exports without trusting the renderer.

Usage: python3 -B ops/audit_agent_geometry_replay.py ORIGINAL REPLAY COMPARISON.pdf
ORIGINAL contains the immutable manifest and input. REPLAY contains the revision
manifest in fixture/, continuous/ and resume/. No network or writes to the case.
"""
import hashlib
import io
import json
import sys
import zipfile
from pathlib import Path

import fitz
from PIL import Image
from pypdf import PdfReader
from pypdf.generic import IndirectObject

PAGES = (1, 2, 4, 5)
REVISIONS = {12: "D1P1R6", 18: "D1P2R6", 21: "D1P4R2", 25: "D1P4R6", 27: "D1P5R1"}

# The later room-constraint replay revises 19 rooms instead of five.
# Only this exact pair of manifests may use its larger change set.
ROOM_INPUTS = (
    "ef09c98d567384e3070664eda50ada2044688059c84b303ca5a34728c77c8b6c",
    "b8e5039333ef6ead28ab6c6c2888729bd8bfd2f48d0d8f88bc1f1d9a6bf2bc2a",
)
ROOM_REVISIONS = {
    7: "D1P1R1", 8: "D1P1R2", 9: "D1P1R3", 10: "D1P1R4", 11: "D1P1R5", 12: "D1P1R6",
    13: "D1P2R1", 14: "D1P2R2", 15: "D1P2R3", 17: "D1P2R5", 18: "D1P2R6", 19: "D1P2R7",
    20: "D1P4R1", 21: "D1P4R2", 24: "D1P4R5", 25: "D1P4R6",
    27: "D1P5R1", 28: "D1P5R2", 29: "D1P5R3",
}


def approved_rooms(before, after):
    return ROOM_REVISIONS if (sha(before), sha(after)) == ROOM_INPUTS else REVISIONS


def require(condition, message):
    if not condition:
        raise ValueError(message)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def embedded(page):
    images = []

    def visit(op, args, *_):
        if op == b"Do":
            obj = page["/Resources"]["/XObject"][args[0]]
            require(obj["/Subtype"] == "/Image", "unexpected nested PDF resource")
            images.append((int(obj["/Width"]), int(obj["/Height"]), sha(obj.get_data())))

    text = "".join(page.extract_text(visitor_operand_before=visit).split())
    require(text and "�" not in text, "missing text")
    return images, text


def check_bookmarks(doc, expected):
    numbers = [doc.get_destination_page_number(o) + 1 for o in doc.outline]
    require(numbers == expected, "missing or reordered bookmark")
    links = []
    for i, page in enumerate(doc.pages, 1):
        for annotation in page.get("/Annots", []):
            dest = annotation.get_object()["/Dest"][0]
            number = next(n for n, p in enumerate(doc.pages, 1) if p.indirect_reference == dest)
            links.append((i, number))
    return links


def image_key(path, photo):
    with Image.open(path) as im:
        rgb = im.convert("RGB")
        if photo:
            buf = io.BytesIO()
            rgb.save(buf, "JPEG", quality=90, subsampling=0, optimize=True)
            return (*im.size, sha(buf.getvalue()))
        return (*im.size, sha(rgb.tobytes()))


def check_strokes(reference, plan, page):
    # Recheck all ink directly from RGB samples without using the Go region code.
    require(plan.size == reference.size, "different canvas")
    for a, b in zip(reference.getdata(), plan.getdata()):
        if min(a) < 255 and a != b:
            raise ValueError("changed original stroke")
    verified = 0
    sx = plan.width / page.rect.width
    sy = plan.height / page.rect.height
    for x0, y0, x1, y1, word, *_ in page.get_text("words"):
        if not word.isdecimal():
            continue
        crop = (int(x0*sx), int(y0*sy), int(x1*sx+1), int(y1*sy+1))
        expected = reference.crop(crop)
        require(expected.convert("L").getextrema()[0] < 160, "text and image registration")
        require(expected.tobytes() == plan.crop(crop).tobytes(), "changed dimension label")
        verified += 1
    require(verified > 0, "no numeric source labels")
    return verified


def check_cover(revisions, text):
    marker = "空间布局及尺寸待核" if revisions is ROOM_REVISIONS else "效果图尺寸待核"
    require(marker in text, "missing review label")


def inspect(original, root, comparison):
    fixture = root / "fixture"
    original_manifest = (original / "manifest.json").read_bytes()
    current_manifest = (fixture / "manifest.json").read_bytes()
    revisions = approved_rooms(original_manifest, current_manifest)
    prior, revision = json.loads(original_manifest), json.loads(current_manifest)
    require(prior["pages"] == revision["pages"] and prior["prompt"] == revision["prompt"], "source scope changed")
    require(prior["sections"].keys() == revision["sections"].keys() and len(revision["sections"]) == 26, "sections")
    require(prior["sections"]["材料表"] == revision["sections"]["材料表"], "material list changed")
    require((original / "input.pdf").read_bytes() == (fixture / "input.pdf").read_bytes(), "original PDF changed")
    require(len(prior["targets"]) == len(revision["targets"]) == 27, "incomplete quote")
    require(len({row["sha256"] for row in revision["targets"]}) == 27, "repeated asset")
    pair = PdfReader(comparison, strict=True)
    require(len(pair.pages) == 5, "comparison pages")
    require(check_bookmarks(pair, list(range(1, 6))) == [(1, i) for i in range(2, 6)], "comparison links")
    numbers, keys, old, destinations = [], [], set(), []
    with fitz.open(original / "input.pdf") as raw:
        require(len(raw) == 5, "expected five original pages")
        for j, (before, after) in enumerate(zip(prior["targets"], revision["targets"]), 3):
            code = after["id"]
            require(code == before["id"] and before["label"] == after["label"], "changed target")
            png = f"{code}.png"
            require(sha((original / png).read_bytes()) == before["sha256"], "old asset drift")
            require(sha((fixture / png).read_bytes()) == after["sha256"], "new asset drift")
            changed = before["sha256"] != after["sha256"]
            require(changed == (j < 7 or revisions.get(j) == code), f"unapproved change {j}")
            if changed:
                old.add(image_key(original / png, True))
                old.add(image_key(original / png, False))
            keys.append(image_key(fixture / png, j >= 7))
            if j < 7:
                n = PAGES[j-3]
                require(code == f"D1P{n}", "wrong floor choice")
                sheet = pair.pages[j-2]
                sources = sheet["/Resources"]["/XObject"]
                drawn, _ = embedded(sheet)
                require(len(drawn) == len(sources) == 2, "pair resource count")
                pixels = {sha(o.get_object().get_data()): o.get_object().get_data() for o in sources.values()}
                a, b = [Image.frombytes("RGB", (w, h), pixels[d]) for w, h, d in drawn]
                x = check_strokes(a, b, raw[n-1])
                with Image.open(fixture / png) as second:
                    y = check_strokes(a, second.convert("RGB"), raw[n-1])
                require(x == y, "label count")
                numbers.append(x)
            else:
                destinations.append((j, 3 + PAGES.index(int(code.split("R")[0][3:]))))

    results, rendered = {}, []
    for scenario in ("continuous", "resume"):
        folder = root / scenario
        path = folder / "booklet.pdf"
        doc = PdfReader(path, strict=True)
        require(len(doc.pages) == 30, "booklet page count")
        links = check_bookmarks(doc, [1, 2, *range(2, 31)])
        require(links == [(1, 2), (1, 3), (1, 7), (1, 30)] + destinations, "booklet links")
        for j, page in enumerate(doc.pages, 1):
            images, text = embedded(page)
            expected = []
            if j == 1:
                check_cover(revisions, text)
                expected = [keys[12-3]]
            if 3 <= j <= 29:
                expected = [keys[j-3]]
                if j >= 7:
                    expected.append(keys[destinations[j-7][1]-3])
                    if revisions is ROOM_REVISIONS:
                        require("区域定位" in text, f"missing room locator {j}")
            require(images == expected, f"wrong image or overlay {j}")
        # Detect remnants even if an old XObject is no longer drawn.
        all_objects = set()
        for generation, entries in doc.xref.items():
            for index in entries:
                if not index:
                    continue
                obj = doc.get_object(IndirectObject(index, generation, doc))
                if isinstance(obj, dict) and obj.get("/Subtype") == "/Image":
                    all_objects.add((int(obj["/Width"]), int(obj["/Height"]), sha(obj.get_data())))
        require(all_objects == set(keys) and not old.intersection(all_objects), "hidden old images")
        receipt = json.loads((folder / "receipt.json").read_bytes())
        if revisions is ROOM_REVISIONS:
            rooms = receipt["room_replay"]["items"]
            require(len(rooms) == 23 and {r["id"] for r in rooms} == {t["id"] for t in revision["targets"][4:]},
                    "incomplete room review")
            require(all(r["room_check"] == "review" and r["room_notes"] for r in rooms), "unverified room")
        require(receipt["render"]["checked_pages"] == 30 and receipt["render"]["materials"] == 14, "preflight")
        require(receipt["render"]["sha256"] == sha(path.read_bytes()), "wrong document receipt")
        with zipfile.ZipFile(folder / "deliverables.zip") as archive:
            names = archive.namelist()
            require(len(set(names)) == len(names) == 28 and names == receipt["package"], "archive")
            for name, target in zip(names, revision["targets"]):
                require(sha(archive.read(name)) == target["sha256"], "archive drawing")
            require(archive.read(names[-1]) == path.read_bytes(), "archive PDF")
        with fitz.open(path) as view:
            rendered.append([sha(p.get_pixmap(matrix=fitz.Matrix(1.5, 1.5)).samples) for p in view])
        results[scenario] = dict(pages=30, bookmarks=31, links=len(links), matched_images=len(keys),
                                 old_images=0, archive_entries=28, pdf_sha256=sha(path.read_bytes()))
    require(rendered[0] == rendered[1], "resume output differs")
    return dict(comparison=dict(pages=5, bookmarks=5, links=4, source_pages=PAGES, pdf_sha256=sha(comparison.read_bytes())),
                registered_numbers_per_workflow=numbers, identical_pages=30, revised_rooms=revisions, **results)


if __name__ == "__main__":
    if len(sys.argv) != 4:
        raise SystemExit(__doc__)
    print(json.dumps(inspect(*map(Path, sys.argv[1:])), ensure_ascii=False, indent=2))
