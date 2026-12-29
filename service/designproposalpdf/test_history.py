"""Historical failures injected into real PDF streams, using only synthetic assets."""
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from PIL import Image
from pypdf import PdfReader

import render
from test_render import valid_snapshot


def make_plan(root, counts):
    data = valid_snapshot()
    rooms = []
    for floor, count in enumerate(counts, 1):
        key = f"D1P{floor}"
        data["pages"].append(dict(title=f"{floor}层彩平", purpose="color_plan",
                                  target_id=key, image=key))
        for i in range(1, count + 1):
            room = f"{key}R{i}"
            title = f"{floor}层空间{i}"
            rooms.append(dict(title=title, purpose="room_render", target_id=room,
                              image=room, plan_image=key,
                              room_box=dict(x=10, y=15, width=24, height=30)))
            data["sections"].append(dict(kind="room_note", target_id=room,
                                         title=title, content=f"空间编号{room}。"))
    data["pages"].extend(rooms)
    for i, page in enumerate(data["pages"]):
        path = root / (page["image"] + ".png")
        Image.new("RGB", (160, 120), (70, 96 + i, 128)).save(path)
        data["assets"][page["image"]] = {"path": str(path)}
    return data


class RevisionHistoryTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        tmp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(tmp.cleanup)
        cls.root = Path(tmp.name)
        # Same page structure as the four-floor incident, no customer material.
        cls.data = make_plan(cls.root, (6, 7, 7, 3))
        cls.accepted = cls.root / "accepted.pdf"
        cls.receipt = render.render(cls.data, cls.accepted, "", cls.root)

    def test_original_has_both_navigation_paths_and_one_image_per_role(self):
        pdf = PdfReader(self.accepted, strict=True)
        self.assertEqual(self.receipt["checked_pages"], 30)
        self.assertEqual(len(pdf.pages), 30)
        self.assertEqual(len(pdf.outline), 31)
        self.assertEqual(len(pdf.pages[0]["/Annots"]), 4)
        for page, source in zip(pdf.pages[6:29], self.data["pages"][4:]):
            self.assertEqual(len(page.images), 2)
            links = page["/Annots"]
            self.assertEqual(len(links), 1)
            floor = int(source["plan_image"][-1])
            self.assertEqual(links[0].get_object()["/Dest"][0], pdf.pages[floor + 1].indirect_reference)

    def test_four_floor_pdf_is_repeatable_and_an_image_change_still_changes_it(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            data = make_plan(root, (6, 7, 7, 3))
            output = root / "new.pdf"
            report = render.render(data, output, "", root)
            self.assertEqual(report["sha256"], self.receipt["sha256"])
            self.assertTrue(output.read_bytes() == self.accepted.read_bytes())

            Image.new("RGB", (160, 120), "tomato").save(root / "D1P4R1.png")
            changed = render.render(data, output, "", root)
            self.assertNotEqual(changed["sha256"], report["sha256"])
            self.assertNotEqual(output.read_bytes(), self.accepted.read_bytes())

    def assert_blocked(self, method, damaged, reason):
        # Keep a valid published PDF in place, even after the automatic rebuild.
        published = self.root / "published.pdf"
        original = self.accepted.read_bytes()
        published.write_bytes(original)
        with patch.object(render.Canvas, method, damaged), patch.object(render, "draw", wraps=render.draw) as draw:
            with self.assertRaisesRegex(ValueError, reason):
                render.render(self.data, published, "", self.root)
        self.assertEqual(draw.call_count, 2)
        self.assertEqual(published.read_bytes(), original)

    def test_page_links_cannot_replace_missing_reader_bookmarks(self):
        # Page-by-page copying can keep all 27 links but lose the entire outline.
        self.assert_blocked("addOutlineEntry", lambda *args: None, "PDF outline mismatch")

    def test_opaque_redraw_over_old_room_is_not_a_replacement(self):
        draw = render.Canvas.drawImage
        old = self.root / "old.png"
        Image.new("RGB", (160, 120), "tomato").save(old)

        def overlay(canvas, path, *args, **kwargs):
            if Path(path).stem in {"D1P3R2", "D1P3R6", "D1P4R1"}:
                draw(canvas, str(old), *args, **kwargs)
            return draw(canvas, path, *args, **kwargs)

        self.assert_blocked("drawImage", overlay, "missing PDF picture")

    def test_wrong_floor_jump_is_rejected_even_with_correct_locator(self):
        link = render.Canvas.linkRect

        def redirect(canvas, text, destination, *args, **kwargs):
            if canvas.getPageNumber() == 21:
                destination = "page-3"
            return link(canvas, text, destination, *args, **kwargs)

        self.assert_blocked("linkRect", redirect, "incorrect PDF navigation")

    def test_displaced_room_marker_cannot_pass_with_correct_floor_picture(self):
        rect = render.Canvas.rect

        def shift(canvas, x, y, w, h, **kwargs):
            if canvas.getPageNumber() == 25 and kwargs.get("stroke"):
                x += 5
            return rect(canvas, x, y, w, h, **kwargs)

        self.assert_blocked("rect", shift, "missing or displaced room marker")

    def test_missing_single_character_in_room_note_blocks_revision(self):
        draw = render.Canvas.drawString

        def truncate(canvas, x, y, text):
            return draw(canvas, x, y, text.replace("空间编号D1P4R1", "空间编号D1P4R"))

        self.assert_blocked("drawString", truncate, "PDF text mismatch on page 27")

class GeometryEncodingTests(unittest.TestCase):
    def test_oversized_book_preserves_every_plan_pixel(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            snapshot = make_plan(root, (1,))
            assets = render.load_assets(snapshot, root)
            files = render.encode_for_pdf(assets, root, {"D1P1"})
            self.assertEqual(files["D1P1"], assets["D1P1"])
            self.assertTrue(files["D1P1R1"][0].endswith(".jpg"))


if __name__ == "__main__":
    unittest.main()
