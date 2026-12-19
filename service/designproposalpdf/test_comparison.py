"""Exercise paired plans through pagination, actual PDF streams and raster checks."""
import copy
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from PIL import Image
from pypdf import PdfReader

import render
from test_quality import compact


class ComparisonTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.out = self.root / "comparison.pdf"

    def sample(self, count=4):
        data = {"title": "山居私宅", "subtitle": "分层户型图", "date": "2026 年 12 月",
                "comparison": True, "sections": [], "pages": [], "assets": {}}
        for i in range(1, count + 1):
            target = f"D1P{i}"
            artifact = f"art_{i:032x}"
            page = {"title": f"第{i}层平面", "purpose": "color_plan", "target_id": target,
                    "artifact_id": artifact, "image": "artifact-" + artifact,
                    "plan_image": "floor-" + target}
            for key in ("plan_image", "image"):
                name = page[key]
                path = self.root / (name + ".png")
                # Floors with identical dimensions must still keep their own content.
                size = (240, 400) if i == 3 else (500, 310)
                image = Image.new("RGB", size, "white" if key == "plan_image" else "tan")
                image.paste("brown", (10, 10, 25 + i * 2, 90))
                image.save(path)
                data["assets"][name] = {"path": str(path)}
            data["pages"].append(page)
        return data

    def publish(self, data):
        return render.render(data, self.out, "", self.root)

    def test_one_complete_pair_per_sheet_cover_links_and_counted_results(self):
        data = self.sample()
        receipt = self.publish(data)
        self.assertEqual((receipt["pages"], receipt["checked_pages"], receipt["images"],
                          receipt["sections"], receipt["materials"]), (5, 5, 4, 0, 0))
        pdf = PdfReader(self.out)
        self.assertEqual([pdf.get_destination_page_number(d) for d in pdf.outline], list(range(5)))
        self.assertEqual([a.get_object()["/Dest"][0] for a in pdf.pages[0]["/Annots"]],
                         [p.indirect_reference for p in pdf.pages[1:]])
        for i, (source, page) in enumerate(zip(data["pages"], pdf.pages[1:]), 2):
            images = []
            def visit(op, args, transform, _):
                if op == b"Do":
                    obj = page["/Resources"]["/XObject"][args[0]]
                    images.append((obj.get_data(), *transform))
            text = compact(page.extract_text(visitor_operand_before=visit))
            self.assertIn(source["title"], text)
            self.assertIn("原始平面图", text)
            self.assertIn("彩色平面图", text)
            self.assertIn(f"{i:02d}/05", text)
            self.assertEqual(len(images), 2)
            for key, (pixels, w, _, _, h, x, y) in zip(("plan_image", "image"), images):
                with Image.open(data["assets"][source[key]]["path"]) as original:
                    self.assertEqual(pixels, original.tobytes())
                    self.assertAlmostEqual(w / h, original.width / original.height, places=4)
                self.assertGreaterEqual(x, 43.9)
                self.assertGreaterEqual(y, 69.9)
                self.assertLessEqual(x + w, render.W - 43.9)
                self.assertLess(y + h, render.H - 100)
            a, b = images
            self.assertTrue(a[5] + a[1] < b[5] or b[6] + b[4] < a[6])

    def test_many_pairs_keep_clickable_directory_and_full_title(self):
        data = self.sample(13)
        data["pages"][-1]["title"] = "顶层与露台 " * 16 + "终稿"
        self.publish(data)
        pdf = PdfReader(self.out)
        self.assertEqual(len(pdf.pages[0]["/Annots"]), 13)
        self.assertIn(compact(data["pages"][-1]["title"]), compact(pdf.pages[-1].extract_text()))
        self.assertEqual(len(pdf.pages[-1].images), 2)

    def test_invalid_comparisons_preserve_the_previous_file(self):
        source = self.sample(2)
        self.out.write_bytes(b"accepted")
        for change in (
                lambda s: s.update(comparison="true"),
                lambda s: s.update(draft=True),
                lambda s: s.update(sections=[dict(kind="other", title="说明", content="无关内容")]),
                lambda s: s["pages"].pop(),
                lambda s: s["pages"].append(s["pages"][0]),
                lambda s: s["pages"][0].update(purpose="room_render"),
                lambda s: s["pages"][0].pop("plan_image"),
                lambda s: s["pages"][0].update(plan_image="floor-D1P2"),
                lambda s: s["pages"][0].update(target_id="D1P1R2", plan_image="floor-D1P1R2"),
                lambda s: s["pages"][0].update(image="floor-D1P1"),
                lambda s: s["pages"][0].update(artifact_id=s["pages"][1]["artifact_id"],
                                                image=s["pages"][1]["image"]),
                lambda s: s["assets"].pop("floor-D1P1"),
                lambda s: s["assets"].update({"floor-D1P2": s["assets"]["floor-D1P1"]}),
        ):
            case = copy.deepcopy(source)
            change(case)
            with self.subTest(line=change.__code__.co_firstlineno), self.assertRaises(ValueError):
                self.publish(case)
            self.assertEqual(self.out.read_bytes(), b"accepted")

    def test_identical_pixels_with_different_encoding_are_not_a_rendering(self):
        data = self.sample(1)
        page = data["pages"][0]
        with Image.open(data["assets"][page["plan_image"]]["path"]) as original:
            original.convert("RGBA").save(data["assets"][page["image"]]["path"], compress_level=1)
        with self.assertRaisesRegex(ValueError, "identical"):
            self.publish(data)

    def test_saved_stream_cannot_substitute_a_different_same_size_floor(self):
        data = self.sample(2)
        first, second = [str(Path(data["assets"][p["plan_image"]]["path"]).resolve())
                         for p in data["pages"]]
        draw = render.Canvas.drawImage
        def substitute(canvas, path, *args, **kwargs):
            return draw(canvas, first if path == second else path, *args, **kwargs)
        with patch.object(render.Canvas, "drawImage", substitute), self.assertRaisesRegex(
                ValueError, "picture content"):
            self.publish(data)
        self.assertFalse(self.out.exists())
