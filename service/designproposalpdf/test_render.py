#!/usr/bin/env python3
"""Unit tests for the design proposal renderer. Run with: python3 -m unittest discover -s designproposalpdf"""
import base64
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from pypdf import PdfReader

import render

HERE = Path(__file__).resolve().parent
RENDER = HERE / "render.py"


def run_render(snapshot, asset_root=""):
    with tempfile.TemporaryDirectory() as d:
        inp, out = Path(d) / "in.json", Path(d) / "out.pdf"
        inp.write_text(json.dumps(snapshot, ensure_ascii=False), encoding="utf-8")
        cmd = [sys.executable, str(RENDER), "--input", str(inp), "--output", str(out)]
        if asset_root:
            cmd += ["--asset-root", asset_root]
        proc = subprocess.run(cmd, capture_output=True, text=True)
        size = out.stat().st_size if out.exists() else 0
        return proc, size


def valid_snapshot(image_path=None):
    snap = {
        "title": "测试方案", "subtitle": "新宋式", "date": "2026 年 12 月",
        "sections": [
            {"kind": "design_note", "title": "设计说明", "content": "一段中文说明。"},
            {"kind": "concept", "title": "设计理念", "content": "另一段说明。"},
            {"kind": "material_table", "title": "材料表", "content": "| 材料 | 位置 |\n| 橡木 | 客厅 |"},
        ],
        "pages": [],
        "assets": {},
    }
    if image_path:
        snap["pages"] = [{"title": "一层平面图", "image": "plan1"}]
        snap["assets"]["plan1"] = {"path": str(image_path)}
    return snap


class ValidateTests(unittest.TestCase):
    def test_rejects_bad_snapshots(self):
        cases = [
            {},  # missing fields
            {"title": "", "sections": [], "pages": [], "assets": {}},
            dict(valid_snapshot(), sections=[{"kind": "hack", "title": "x", "content": "y"}]),
            dict(valid_snapshot(), sections=[{"kind": "design_note", "title": "", "content": "y"}]),
            dict(valid_snapshot(), sections=[{"kind": "design_note", "title": "x", "content": "y", "url": "http://evil"}]),
            dict(valid_snapshot(), pages=[{"title": "x", "image": "../secret"}]),
            dict(valid_snapshot(), assets={"../bad": {"path": "/tmp/x"}}),
        ]
        for snapshot in cases:
            with self.subTest(snapshot=snapshot):
                proc, _ = run_render(snapshot)
                self.assertNotEqual(proc.returncode, 0, "bad snapshot accepted: %s" % snapshot)

    def test_markup_is_escaped(self):
        snap = valid_snapshot()
        snap["sections"][0]["content"] = "<b>注入</b> & 文字"
        # No real asset: the renderer must still accept and escape the text.
        proc, out = run_render(snap)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertGreater(out, 0)

    def test_paragraph_text_preserves_literal_user_characters(self):
        text = "A & B < C > D\n下一行"
        snap = valid_snapshot()
        snap["sections"][0]["content"] = text
        with tempfile.TemporaryDirectory() as root:
            out = Path(root) / "result.pdf"
            render.render(snap, out, "", root)
            actual = PdfReader(out).pages[1].extract_text()
            self.assertIn(text, actual)

    def test_non_markdown_material_table_is_rendered_as_text(self):
        snap = valid_snapshot()
        snap["sections"][2]["title"] = "材料<说明>&"
        snap["sections"][2]["content"] = "客厅：<橡木> & 微水泥\n不使用 Markdown 表格"
        with tempfile.TemporaryDirectory() as d:
            out = Path(d) / "result.pdf"
            render.render(snap, out, "", d)
            self.assertIn("客厅：<橡木> & 微水泥", PdfReader(out).pages[-1].extract_text())
        proc, out = run_render(snap)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertGreater(out, 0)


class RenderTests(unittest.TestCase):
    def test_renders_pdf_from_text_sections(self):
        proc, out = run_render(valid_snapshot())
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertGreater(out, 0)
        self.assertEqual(json.loads(proc.stdout)["status"], "passed")

    def test_asset_outside_root_is_refused(self):
        with tempfile.TemporaryDirectory() as d:
            root, outside = Path(d) / "root", Path(d) / "outside.png"
            root.mkdir()
            outside.write_bytes(b"x")
            snap = valid_snapshot(outside)
            proc, _ = run_render(snap, asset_root=str(root))
            self.assertNotEqual(proc.returncode, 0, "asset outside root was accepted")

    def test_artifact_page_and_embedded_image(self):
        # 1x1 PNG, kept inline so this exercises the same file handoff as Go.
        png = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
        with tempfile.TemporaryDirectory() as d:
            image = Path(d) / "artifact.png"
            image.write_bytes(png)
            artifact = "art_" + "a" * 32
            snap = valid_snapshot(image)
            snap["pages"] = [{"title": "主人房", "image": "artifact-" + artifact,
                              "artifact_id": artifact}]
            snap["assets"] = {"artifact-" + artifact: {"path": str(image)}}
            proc, _ = run_render(snap, asset_root=d)
            self.assertEqual(proc.returncode, 0, proc.stderr)
            inp, out = Path(d) / "in.json", Path(d) / "out.pdf"
            inp.write_text(json.dumps(snap, ensure_ascii=False), encoding="utf-8")
            result = subprocess.run([sys.executable, str(RENDER), "--input", str(inp),
                                     "--output", str(out), "--asset-root", d],
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn(b"/Subtype /Image", out.read_bytes())


if __name__ == "__main__":
    unittest.main()
