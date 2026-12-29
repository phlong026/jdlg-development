#!/usr/bin/env python3
"""Behaviour tests for atomic proposal page rendering and resumable assembly."""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from PIL import Image, ImageDraw
from pypdf import PdfReader

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import page_book


PAGE_BOOK = HERE / "page_book.py"


class PageBookTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.output = self.root / "pages"
        self.output.mkdir()
        self.input = self.root / "snapshot.json"
        self.plan = self._image("plan.png", "#F4EEE2", "PLAN")
        self.room = self._image("room.png", "#91653E", "ROOM")
        self.data = {
            "title": "四层私宅设计方案", "subtitle": "新宋式", "date": "2026.12",
            "sections": [
                {"kind": "design_note", "title": "设计说明", "content": "设计说明。"},
                {"kind": "concept", "title": "设计理念", "content": "设计理念。"},
                {"kind": "room_note", "title": "一层·接待区", "target_id": "D1P1R1",
                 "content": "接待区保留长桌，并与入口形成连续视线。"},
                {"kind": "material_table", "title": "材料表",
                 "content": "| 材料 | 使用位置 |\n| --- | --- |\n| 木饰面 | 接待区 |"},
            ],
            "pages": [
                {"title": "一层彩色平面图", "image": "floor", "purpose": "color_plan",
                 "target_id": "D1P1"},
                {"title": "一层·接待区", "image": "room", "purpose": "room_render",
                 "target_id": "D1P1R1", "plan_image": "floor",
                 "room_box": {"x": 20, "y": 30, "width": 35, "height": 25}},
            ],
            "assets": {"floor": {"path": str(self.plan)}, "room": {"path": str(self.room)}},
        }
        self._save()

    def _image(self, name, color, text):
        path = self.root / name
        image = Image.new("RGB", (1200, 800), color)
        draw = ImageDraw.Draw(image)
        draw.rectangle((80, 80, 1120, 720), outline="#252D29", width=12)
        draw.text((540, 390), text, fill="#252D29")
        image.save(path)
        return path

    def _save(self):
        self.input.write_text(json.dumps(self.data, ensure_ascii=False), encoding="utf-8")

    def invoke(self, action, page=None):
        command = [sys.executable, str(PAGE_BOOK), action, "--input", str(self.input),
                   "--asset-root", str(self.root), "--output-dir", str(self.output),
                   "--pdftoppm", shutil.which("pdftoppm")]
        if os.environ.get("JDLG_TEST_FONT_DIR"):
            command += ["--font-dir", os.environ["JDLG_TEST_FONT_DIR"]]
        if page is not None:
            command += ["--page", str(page)]
        return subprocess.run(command, text=True, capture_output=True)

    def test_renders_each_contract_page_then_assembles_checked_book(self):
        self.assertEqual(page_book.contract_starts(page_book.page_contract(self.data)),
                         {"设计说明": 2, "平面布局": 3, "空间效果": 4, "材料清单": 5})
        for number in range(1, 6):
            result = self.invoke("page", number)
            self.assertEqual(result.returncode, 0, result.stderr)
            receipt = json.loads(result.stdout)
            self.assertEqual((receipt["page"], receipt["total"]), (number, 5))
            self.assertEqual(receipt["checks"], ["文本完整", "布局无溢出", "图片完整", "像素可见"])
            self.assertEqual(len(PdfReader(self.output / f"page-{number}.pdf").pages), 1)
            with Image.open(self.output / f"page-{number}.png") as preview:
                self.assertEqual(preview.width, 1100)

        result = self.invoke("finish")
        self.assertEqual(result.returncode, 0, result.stderr)
        receipt = json.loads(result.stdout)
        self.assertEqual(receipt["total"], 5)
        pdf = PdfReader(self.output / "booklet.pdf", strict=True)
        self.assertEqual(len(pdf.pages), 5)
        self.assertEqual([item.title for item in pdf.outline],
                         ["四层私宅设计方案", "设计说明", "一层彩色平面图", "一层·接待区", "材料表"])
        self.assertIn("接待区保留长桌", pdf.pages[3].extract_text())
        self.assertTrue(pdf.pages[0].get("/Annots"), "cover page should navigate into the booklet")
        self.assertTrue(pdf.pages[3].get("/Annots"), "room page should link to its floor plan")
        cover_destination = pdf.pages[0]["/Annots"][0].get_object()["/Dest"][0]
        room_destination = pdf.pages[3]["/Annots"][0].get_object()["/Dest"][0]
        self.assertEqual(cover_destination, pdf.pages[1].indirect_reference)
        self.assertEqual(room_destination, pdf.pages[2].indirect_reference)

    def test_rebuilt_pages_and_assembly_match_across_fresh_processes_and_paths(self):
        def build():
            for number in range(1, 6):
                result = self.invoke("page", number)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertFalse(json.loads(result.stdout)["cached"])
            result = self.invoke("finish")
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(json.loads(result.stdout)["checked_pages"], 5)

        build()
        first = self.output
        self.output = self.root / "rebuilt"
        for name, item in self.data["assets"].items():
            target = self.root / (name + "-relocated.png")
            shutil.copyfile(item["path"], target)
            item["path"] = str(target)
        self._save()
        build()
        for name in ["booklet.pdf", *(f"page-{i}.{ext}" for i in range(1, 6)
                                     for ext in ("pdf", "png", "json"))]:
            with self.subTest(file=name):
                self.assertTrue((first / name).read_bytes() == (self.output / name).read_bytes())

        # Even a pixel-neutral change must fail the original checkpoint hash.
        page = self.output / "page-4.pdf"
        page.write_bytes(page.read_bytes() + b"\n")
        rejected = self.invoke("finish")
        self.assertNotEqual(rejected.returncode, 0)
        self.assertIn("missing checked page 4", rejected.stderr)
        self.assertTrue((first / "booklet.pdf").read_bytes() == (self.output / "booklet.pdf").read_bytes())
        repair = self.invoke("page", 4)
        self.assertEqual(repair.returncode, 0, repair.stderr)
        self.assertFalse(json.loads(repair.stdout)["cached"])
        self.assertTrue(page.read_bytes() == (first / page.name).read_bytes())

    def test_finish_stops_at_missing_page_and_page_resume_is_content_addressed(self):
        first = self.invoke("page", 1)
        self.assertEqual(first.returncode, 0, first.stderr)
        self.assertFalse(json.loads(first.stdout)["cached"])
        again = self.invoke("page", 1)
        self.assertEqual(again.returncode, 0, again.stderr)
        self.assertTrue(json.loads(again.stdout)["cached"])
        failed = self.invoke("finish")
        self.assertNotEqual(failed.returncode, 0)
        self.assertIn("missing checked page 2", failed.stderr)

        # A page-local edit leaves the cover checkpoint valid.
        self.data["sections"][2]["content"] += " 局部灯光已调整。"
        self._save()
        cover = self.invoke("page", 1)
        self.assertEqual(cover.returncode, 0, cover.stderr)
        self.assertTrue(json.loads(cover.stdout)["cached"])

    def test_minor_description_spill_is_reflowed_without_losing_any_line(self):
        lines = [f"第 {i} 行，保留完整文字。" for i in range(1, 28)]
        self.data["sections"][0]["content"] = "\n".join(lines)
        self._save()
        result = self.invoke("page", 2)
        self.assertEqual(result.returncode, 0, result.stderr)
        receipt = json.loads((self.output / "page-2.json").read_text())
        self.assertEqual(receipt["attempts"], 3)
        self.assertEqual(receipt["adjustments"], ["overflow", "text_tail"])
        pdf = PdfReader(self.output / "page-2.pdf", strict=True)
        self.assertEqual(len(pdf.pages), 1)
        text = page_book.compact(pdf.pages[0].extract_text())
        self.assertIn(page_book.compact("".join(lines)), text)
        self.assertIn("设计理念。", text)

    def test_unfittable_description_is_blocked_without_publishing_or_truncating(self):
        self.data["sections"][0]["content"] = "保留整段文字。\n" * 56
        self._save()
        original = self.input.read_bytes()
        result = self.invoke("page", 2)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("exceeds fixed page", result.stderr)
        self.assertEqual(self.input.read_bytes(), original)
        self.assertEqual(list(self.output.glob("page-2.*")), [])

    def test_fixed_outline_rejects_content_that_would_silently_disappear(self):
        unmatched = json.loads(json.dumps(self.data))
        unmatched["sections"][2]["target_id"] = "D1P1R9"
        with self.assertRaisesRegex(ValueError, "unmatched room notes"):
            page_book.page_contract(unmatched)
        missing_image = json.loads(json.dumps(self.data))
        del missing_image["pages"][0]["image"]
        with self.assertRaisesRegex(ValueError, "every design page image"):
            page_book.page_contract(missing_image)


if __name__ == "__main__":
    unittest.main()
