"""Exercise the PDF that would be published, not only the input validator."""
import contextlib
import io
import json
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from PIL import Image
from pypdf import PdfReader

import render
from test_render import valid_snapshot


def compact(text):
    return "".join(text.split())


def materials(n):
    return "| 编号 | 材料 | 使用空间 | 复核要点 |\n|---|---|---|---|\n" + "\n".join(
        f"| M{i:03d} | 浅色木饰面 | 接待区 | 核对纹理方向 |" for i in range(1, n + 1))


class DeliveryChecks(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.out = self.root / "proposal.pdf"

    def publish(self, snapshot):
        with contextlib.redirect_stdout(io.StringIO()):
            self.report = render.render(snapshot, str(self.out), "", str(self.root))
        self.pdf = PdfReader(self.out)
        self.text = [compact(p.extract_text()) for p in self.pdf.pages]
        return "".join(self.text)

    def test_design_cover_fits_medium_titles_and_balances_long_ones(self):
        for title, count in (("云岭山居", 1), ("云岭私宅｜新宋式室内设计方案册", 1),
                             ("江南水岸庭院住宅全屋空间设计方案册", 2),
                             ("悦山公馆四层联排别墅现代中式住宅室内空间改造与陈设设计方案册", 3)):
            with self.subTest(title=title):
                self.publish(dict(valid_snapshot(), title=title))
                runs = []

                def collect(value, cm, tm, font, size):
                    if value.strip() and size >= 20:
                        runs.append((value.strip(), size))

                self.pdf.pages[0].extract_text(visitor_text=collect)
                self.assertEqual("".join(line for line, _ in runs), title)
                self.assertEqual(len(runs), count)
                self.assertTrue(all(30 <= size <= 39 for _, size in runs))
                if title == "云岭山居":
                    self.assertEqual(runs[0][1], 39)
                lengths = [len(line) for line, _ in runs]
                self.assertLessEqual(max(lengths) - min(lengths), 2)

    def test_design_cover_prefers_public_rooms_and_keeps_stable_fallback(self):
        for names, chosen in ((("储物间", "公卫", "餐厅", "一层·接待区"), 4),
                              (("卫生间", "会客厅", "客厅"), 2),
                              (("主卫", "书房"), 2), (("茶室", "次卧"), 1),
                              (("储物间", "卫生间"), 1)):
            with self.subTest(rooms=names):
                data = valid_snapshot()
                for i, name in enumerate(names, 1):
                    self.plan_and_room(i, data)
                    room = data["pages"][-1]
                    room["title"] = data["sections"][-1]["title"] = name
                    path = data["assets"][room["image"]]["path"]
                    Image.new("RGB", (240 + i, 160), "tan").save(path)
                self.publish(data)
                self.assertEqual(self.pdf.pages[0].images[0].image.width, 240 + chosen)
                self.assertEqual(self.report["images"], len(names) * 2)

    def test_all_36_rows_are_readable_and_each_part_has_its_header(self):
        data = valid_snapshot()
        data["sections"][-1]["content"] = materials(36)
        text = self.publish(data)
        for i in range(1, 37):
            self.assertEqual(text.count(f"M{i:03d}"), 1)
        counts = [p.count("核对纹理方向") for p in self.text if "核对纹理方向" in p]
        self.assertGreater(len(counts), 1)
        self.assertLessEqual(max(counts) - min(counts), 1)
        for p in self.text:
            if "核对纹理方向" in p:
                self.assertIn("编号材料使用空间复核要点", p)
        self.assertEqual(self.report["materials"], 36)
        self.assertEqual(self.report["pages"], len(self.text))

    def test_sparse_final_table_page_is_automatically_reflowed(self):
        data = valid_snapshot()
        data["sections"][-1]["content"] = materials(25)
        text = self.publish(data)
        self.assertEqual(text.count("核对纹理方向"), 25)
        self.assertGreater(self.report["attempts"], 1)
        self.assertIn("table_tail", self.report["adjustments"])
        self.assertEqual(self.report["checked_pages"], len(self.text))

    def test_long_cell_and_prose_around_table_survive(self):
        data = valid_snapshot()
        long_cell = "沿木纹连续铺设" * 48 + "收口见封样"
        data["sections"][-1]["content"] = "先看大板。\n" + materials(1) + (
            "\n| M002 | 石材 | 门厅 | " + long_cell + " |\n由业主确认后下单。")
        text = self.publish(data)
        for part in ("先看大板。", long_cell, "由业主确认后下单。", "M002"):
            self.assertIn(part, text)

    def test_heading_must_share_page_with_opening_lines(self):
        data = valid_snapshot()
        data["sections"][0]["content"] = "山水之间保留一段通向庭院的视线。" * 76
        data["sections"][1].update(title="一层庭院", content="首行专属文字" + "层次与动线。" * 110)
        self.publish(data)
        pages = [p for p in self.text if "一层庭院" in p]
        self.assertEqual(len(pages), 1)
        self.assertIn("首行专属文字", pages[0])
        self.assertIn("橡木客厅", self.text[-1])
        self.assertEqual(sum(p.count("层次与动线。") for p in self.text), 110)

    def test_missing_asset_blocks_publication_and_preserves_existing_file(self):
        data = valid_snapshot()
        data["pages"] = [{"title": "未读到的图", "image": "gone"}]
        self.out.write_bytes(b"previous-accepted-pdf")
        with self.assertRaises(ValueError):
            self.publish(data)
        self.assertEqual(self.out.read_bytes(), b"previous-accepted-pdf")

    def test_portrait_and_landscape_keep_ratio_and_complete_notes(self):
        data = valid_snapshot()
        for i, dims in enumerate(((640, 320), (300, 600))):
            name = f"room{i}"
            path = self.root / (name + ".png")
            img = Image.new("RGB", dims, "tan")
            img.paste("brown", (0, 0, 40, 90))
            img.save(path)
            data["assets"][name] = {"path": str(path)}
            data["pages"].append({"image": name, "title": "空间图" + str(i),
                                  "note": "门厅与过道" * 410 + "结束标记" + str(i)})
        text = self.publish(data)
        for i in range(2):
            self.assertIn("结束标记" + str(i), text)
        self.assertEqual(self.report["images"], 2)
        ratios = []

        def collect(op, args, cm, tm):
            if op == b"Do":
                ratios.append(cm[0] / cm[3])
        for page in self.pdf.pages[1:]:
            page.extract_text(visitor_operand_before=collect)
        self.assertEqual(len(ratios), 2)
        self.assertAlmostEqual(ratios[0], 2, places=4)
        self.assertAlmostEqual(ratios[1], 0.5, places=4)

    def test_room_note_is_matched_by_target_even_for_duplicate_room_names(self):
        data = valid_snapshot()
        for i in range(2):
            name = f"room{i}"
            path = self.root / (name + ".png")
            Image.new("RGB", (200, 180), "tan").save(path)
            data["assets"][name] = {"path": str(path)}
            data["pages"].append({"image": name, "title": "卧室", "target_id": name})
            data["sections"].insert(0, {"kind": "room_note", "title": "卧室", "target_id": name,
                                        "content": "窗帘选样" + str(i)})
        self.publish(data)
        pages = [text for page, text in zip(self.pdf.pages[1:], self.text[1:]) if page.images]
        self.assertEqual(len(pages), 2)
        for i, text in enumerate(pages):
            self.assertIn("窗帘选样" + str(i), text)
            self.assertNotIn("窗帘选样" + str(1 - i), text)

    def plan_and_room(self, floor, data):
        key = f"D{floor}P1"
        plan, room = "plan" + key, "room" + key
        for name, dims in ((plan, (200 + floor, 144)), (room, (240, 160))):
            path = self.root / (name + ".png")
            Image.new("RGB", dims, "tan").save(path)
            data["assets"][name] = {"path": str(path)}
        data["pages"].append({"image": plan, "title": f"第{floor}层彩平", "target_id": key,
                              "purpose": "color_plan"})
        data["pages"].append({"image": room, "title": "茶室", "target_id": key + "R1",
                              "purpose": "room_render", "plan_image": plan,
                              "room_box": {"x": 52, "y": 20, "width": 30, "height": 36}})
        data["sections"].append({"kind": "room_note", "title": "茶室", "target_id": key + "R1",
                                 "content": f"看向院子{floor}"})

    def test_each_room_shows_its_own_floor_and_navigation(self):
        data = valid_snapshot()
        self.plan_and_room(1, data)
        self.plan_and_room(2, data)
        data["pages"] = [data["pages"][2], data["pages"][0], data["pages"][1], data["pages"][3]]
        self.publish(data)
        self.assertEqual(self.report["images"], 4)
        for i in (1, 2):
            index = next(n for n, text in enumerate(self.text) if f"看向院子{i}" in text)
            page = self.pdf.pages[index]
            self.assertIn("区域定位", self.text[index])
            self.assertEqual(sorted(p.image.width for p in page.images), [200 + i, 240])
            dest = page["/Annots"][0].get_object()["/Dest"][0].idnum
            self.assertEqual(dest, self.pdf.pages[4 - i].indirect_reference.idnum)
            rectangles = []
            page.extract_text(visitor_operand_before=lambda op, args, *_:
                              rectangles.append(args) if op == b"re" else None)
            # A visible room box on this exact floor, independent of its display name.
            self.assertTrue(any(20 < r[2] < 90 and 20 < r[3] < 90 for r in rectangles))

    def test_unselected_floor_uses_owned_source_without_guessing_the_box(self):
        data = valid_snapshot()
        self.plan_and_room(1, data)
        del data["pages"][0]
        page = data["pages"][0]
        page["plan_image"] = "floor-D1P1"
        data["assets"]["floor-D1P1"] = data["assets"].pop("planD1P1")
        del page["room_box"]
        page["note"] = "入户交通" * 600 + "尾注"
        self.publish(data)
        index = next(n for n, t in enumerate(self.text) if "楼层平面" in t)
        self.assertEqual(len(self.pdf.pages[index].images), 2)
        self.assertNotIn("区域定位", self.text[index])
        self.assertNotIn("/Annots", self.pdf.pages[index])
        self.assertIn("尾注", "".join(self.text))
        self.assertIn("看向院子1", "".join(self.text))

    def test_mismatched_or_missing_locator_cannot_be_published(self):
        data = valid_snapshot()
        self.plan_and_room(1, data)
        self.plan_and_room(2, data)
        for name in ("planD2P1", "roomD1P1", "absent", ""):
            with self.subTest(name=name), self.assertRaises(ValueError):
                data["pages"][1]["plan_image"] = name
                self.publish(data)
        self.assertFalse(self.out.exists())

    def test_same_size_substituted_locator_is_blocked_without_an_overview(self):
        data = valid_snapshot()
        self.plan_and_room(1, data)
        del data["pages"][0]
        data["pages"][0]["plan_image"] = "floor-D1P1"
        original = data["assets"]["floor-D1P1"] = data["assets"].pop("planD1P1")
        wrong = self.root / "wrong.png"
        Image.new("RGB", (201, 144), "plum").save(wrong)
        draw = render.Canvas.drawImage

        def substitute(canvas, path, *args, **kwargs):
            if Path(path) == Path(original["path"]).resolve():
                path = str(wrong)
            return draw(canvas, path, *args, **kwargs)

        with patch.object(render.Canvas, "drawImage", substitute), self.assertRaisesRegex(
                ValueError, "picture content"):
            self.publish(data)
        self.assertFalse(self.out.exists())

    def test_only_explicit_draft_can_omit_unavailable_room_plan(self):
        data = valid_snapshot()
        self.plan_and_room(1, data)
        del data["pages"][0]
        del data["pages"][0]["plan_image"], data["pages"][0]["room_box"]
        with self.assertRaisesRegex(ValueError, "missing its floor plan"):
            self.publish(data)
        self.assertFalse(self.out.exists())
        data["draft"] = True
        data["sections"].insert(0, {"kind": "other", "title": "草稿清单", "content": "待补一层平面图"})
        self.assertIn("待补一层平面图", self.publish(data))

    def test_marker_cannot_make_a_blank_source_plan_look_valid(self):
        data = valid_snapshot()
        self.plan_and_room(1, data)
        del data["pages"][0]
        data["pages"][0]["plan_image"] = "floor-D1P1"
        data["assets"]["floor-D1P1"] = data["assets"].pop("planD1P1")
        Image.new("RGB", (201, 144), "white").save(data["assets"]["floor-D1P1"]["path"])
        with self.assertRaisesRegex(ValueError, "blank picture"):
            self.publish(data)
        self.assertFalse(self.out.exists())

    def test_incomplete_or_unreadable_candidate_cannot_be_published(self):
        data = valid_snapshot()
        with patch.object(PdfReader, "pages", new_callable=unittest.mock.PropertyMock, return_value=[]):
            with self.assertRaises(ValueError):
                self.publish(data)
        self.assertFalse(self.out.exists())

    def test_broken_first_candidate_is_rebuilt_from_the_outline(self):
        draw = render.draw
        attempts = []

        def damage_one_text_run(book, path):
            attempts.append(1)
            if len(attempts) == 1:
                with patch.object(render.Canvas, "drawString", autospec=True) as method:
                    def skip_text(canvas, x, y, text):
                        if "中文说明" not in text:
                            original(canvas, x, y, text)
                    method.side_effect = skip_text
                    draw(book, path)
            else:
                draw(book, path)

        original = render.Canvas.drawString
        with patch.object(render, "draw", side_effect=damage_one_text_run):
            text = self.publish(valid_snapshot())
        self.assertIn("一段中文说明。", text)
        self.assertEqual(len(attempts), 2)
        self.assertIn("rebuild", self.report["adjustments"])

    def test_partly_hidden_picture_triggers_one_visual_rebuild(self):
        photo = self.root / "scene.png"
        Image.new("RGB", (320, 240), "sienna").save(photo)
        original = render.Canvas.drawImage
        attempts = []

        def cover_part(canvas, path, x, y, w, h, **kwargs):
            original(canvas, path, x, y, w, h, **kwargs)
            if not attempts:
                canvas.setFillColorRGB(1, 1, 1)
                canvas.rect(x, y, w / 3, h, stroke=0, fill=1)
            attempts.append(path)

        with patch.object(render.Canvas, "drawImage", cover_part):
            self.publish(dict(valid_snapshot(photo), sections=[]))
        self.assertIn("rebuild", self.report["adjustments"])
        self.assertEqual(self.report["attempts"], 2)

    def test_room_replaced_by_same_size_and_luminance_cannot_pass(self):
        data = valid_snapshot()
        self.plan_and_room(1, data)
        room = data["assets"]["roomD1P1"]["path"]
        other = self.root / "wrong.png"
        Image.new("RGB", (240, 160), "red").save(room)
        Image.new("RGB", (240, 160), "#008200").save(other)
        original = render.Canvas.drawImage

        def swap(canvas, path, *args, **kwargs):
            original(canvas, str(other) if Path(path) == Path(room).resolve() else path, *args, **kwargs)

        with patch.object(render.Canvas, "drawImage", swap):
            with self.assertRaisesRegex(ValueError, "picture content mismatch on page"):
                self.publish(data)
        self.assertFalse(self.out.exists())

    def test_invisible_text_is_rejected_even_when_it_can_be_extracted(self):
        original = render.Canvas.drawString

        def hide_note(canvas, x, y, text):
            if "中文说明" in text:
                canvas.setFillColorRGB(1, 1, 1)
            original(canvas, x, y, text)

        self.out.write_bytes(b"previous")
        with patch.object(render.Canvas, "drawString", hide_note):
            with self.assertRaisesRegex(ValueError, "invisible text on page 2"):
                self.publish(valid_snapshot())
        self.assertEqual(self.out.read_bytes(), b"previous")

    def test_table_parser_cannot_pass_its_own_truncated_output(self):
        from layout import material_parts
        data = valid_snapshot()
        data["sections"][-1]["content"] = materials(36)
        with patch("layout.material_parts", return_value=[material_parts(materials(29))[0]]):
            with self.assertRaisesRegex(ValueError, "material content mismatch"):
                self.publish(data)
        self.assertFalse(self.out.exists())

    def test_oversize_pdf_is_reencoded_without_changing_original_images(self):
        photo = self.root / "plan.png"
        img = Image.effect_noise((540, 360), 52).convert("RGB")
        img.save(photo)
        original = photo.read_bytes()
        with patch.object(render, "MAX_PDF_BYTES", 228000):
            self.publish(valid_snapshot(photo))
        self.assertLessEqual(self.out.stat().st_size, 228000)
        self.assertIn("image_encoding", self.report["adjustments"])
        self.assertEqual(original, photo.read_bytes())

    def test_outline_links_to_real_sections_after_pagination(self):
        data = valid_snapshot()
        data["sections"][-1]["content"] = materials(36)
        self.publish(data)
        destinations = {entry.title: self.pdf.get_destination_page_number(entry)
                        for entry in self.pdf.outline}
        self.assertEqual(destinations["设计说明"], 1)
        self.assertIn("M001", self.text[destinations["材料表"]])
        self.assertIn("/Annots", self.pdf.pages[0])

    def test_real_picture_with_no_visible_content_is_blocked(self):
        blank = self.root / "blank.png"
        Image.new("RGB", (320, 162), "white").save(blank)
        with self.assertRaisesRegex(ValueError, "blank picture"):
            self.publish(valid_snapshot(blank))
        self.assertFalse(self.out.exists())

    def test_unreliable_pdf_cannot_be_delivered_if_bitmap_check_is_unavailable(self):
        with patch("preflight.subprocess.run", side_effect=FileNotFoundError):
            with self.assertRaises(FileNotFoundError):
                self.publish(valid_snapshot())
        self.assertFalse(self.out.exists())

    def test_cli_receipt_reports_measured_page_count(self):
        from test_render import run_render
        proc, _ = run_render(valid_snapshot())
        self.assertEqual(proc.returncode, 0, proc.stderr)
        receipt = json.loads(proc.stdout)
        self.assertEqual(receipt["status"], "passed")
        self.assertGreater(receipt["pages"], 1)
        self.assertEqual(receipt["checked_pages"], receipt["pages"])
        self.assertEqual(receipt["sections"], 3)
        self.assertEqual(len(receipt["sha256"]), 64)

    def test_startup_probe_requires_working_absolute_rasterizer(self):
        cmd = [sys.executable, str(Path(render.__file__).resolve()), "--check-runtime", "--pdftoppm"]
        for path in ("pdftoppm", str(self.root / "missing"), "/usr/bin/true"):
            self.assertNotEqual(subprocess.run(cmd + [path], capture_output=True).returncode, 0)
        proc = subprocess.run(cmd + [shutil.which("pdftoppm")], capture_output=True, text=True)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(proc.stdout.strip(), "ready")

    def test_paragraph_break_has_visible_spacing(self):
        data = valid_snapshot()
        data["sections"][0]["content"] = "第一行\n第二行\n\n另起一段"
        self.publish(data)
        pos = {}
        def line(value, cm, tm, font, size):
            pos[value.strip()] = tm[5]
        self.pdf.pages[1].extract_text(visitor_text=line)
        regular = pos["第一行"] - pos["第二行"]
        self.assertGreater(pos["第二行"] - pos["另起一段"], regular + 4)


if __name__ == "__main__":
    unittest.main()
