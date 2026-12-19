"""Check the published general report and its separation from design booklets."""
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from pypdf import PdfReader

import render
from layout import Book, END, lines
from test_render import valid_snapshot


def report_snapshot(report_type="work_report"):
    return {
        "report_type": report_type, "title": "门店回访进展", "subtitle": "售后服务组",
        "date": "2026 年 12 月 12 日", "pages": [], "assets": {},
        "sections": [
            {"kind": "summary", "title": "本周结论", "content": "回访了十二位老客户，三位需要再次联系。"},
            {"kind": "table", "title": "回访明细",
             "content": "| 门店 | 回访数 |\n| :--- | ---: |\n| 南店 | 8 |\n| 北店 | 4 |"},
            {"kind": "body", "title": "后续安排", "content": "周一联系三位客户，确认送达时间。"},
        ],
    }


class ReportTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.path = Path(temp.name) / "report.pdf"

    def publish(self, snapshot):
        self.receipt = render.render(snapshot, self.path, "", self.path.parent)
        self.pdf = PdfReader(self.path, strict=True)
        self.pages = ["".join(page.extract_text().split()) for page in self.pdf.pages]
        return "".join(self.pages)

    def test_report_runtime_probe_exercises_the_rasterizer_separately(self):
        cmd = [sys.executable, "-B", render.__file__, "--check-report-runtime", "--pdftoppm"]
        proc = subprocess.run(cmd + [shutil.which("pdftoppm")], capture_output=True, text=True)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(proc.stdout, "ready\n")
        for path in ("/usr/bin/true", str(self.path.parent / "missing")):
            proc = subprocess.run(cmd + [path], capture_output=True, text=True)
            self.assertNotEqual(proc.returncode, 0)
            self.assertEqual(proc.stdout, "")

    def test_short_report_opens_with_findings_and_has_no_design_cover(self):
        data = report_snapshot()
        text = self.publish(data)
        self.assertEqual(len(self.pages), 1)
        for part in ("工作汇报", "甲第AI助手", "售后服务组", "2026年12月12日", "三位需要再次联系", "南店8北店4"):
            self.assertIn(part, text)
        self.assertLess(text.index("本周结论"), text.index("回访明细"))
        self.assertLess(text.index("回访明细"), text.index("后续安排"))
        self.assertEqual([e.title for e in self.pdf.outline],
                         [data["title"]] + [s["title"] for s in data["sections"]])
        self.assertEqual(self.receipt["images"], 0)
        self.assertEqual(self.receipt["materials"], 2)
        self.assertEqual(self.receipt["sections"], 3)
        self.assertEqual(self.receipt["checked_pages"], 1)

    def test_report_types_have_their_own_running_titles(self):
        for kind, label in (("market_analysis", "市场分析"), ("business_plan", "商业计划书"),
                            ("general_report", "综合报告")):
            with self.subTest(kind=kind):
                data = report_snapshot(kind)
                del data["subtitle"], data["date"]
                text = self.publish(data)
                self.assertIn(label, text)
                for wrong in ("室内设计", "材料清单", "设计说明", "设计方案", "DESIGN"):
                    self.assertNotIn(wrong, text)

    def test_table_repeats_heading_and_columns_and_preserves_following_body(self):
        data = report_snapshot()
        data["sections"][0]["content"] = "回访后当天整理客户需求。" * 50
        data["sections"][1]["content"] = "项目编号 | 记录\n---|---\n" + "\n".join(
            f"R{i:03d} | 已回访" for i in range(43))
        text = self.publish(data)
        self.assertGreater(len(self.pages), 2)
        self.assertNotIn("材料清单", text)
        for page in self.pages:
            if "已回访" in page or "回访明细" in page:
                for field in ("回访明细", "项目编号记录", "已回访"):
                    self.assertIn(field, page)
        self.assertEqual(sum(p.count("回访后当天整理客户需求。") for p in self.pages), 50)
        for i in range(43):
            self.assertEqual(text.count(f"R{i:03d}"), 1)
        self.assertLess(text.index("R042"), text.index("后续安排"))
        self.assertEqual(self.receipt["materials"], 43)
        self.assertEqual(self.receipt["checked_pages"], len(self.pages))

    def test_short_table_moves_with_its_heading_instead_of_stranding_one_row(self):
        data = report_snapshot()
        book = Book(data, render.register_fonts(""), {}, set())
        first = book.new(book.report)
        book.y = END - 124
        book.table("下周安排", [["门店", "人数"], ["南店", "8"], ["北店", "4"], ["东店", "6"]], ("content", 1))
        self.assertEqual(first.table_rows, 0)
        self.assertEqual(book.sheets[1].table_rows, 3)
        self.assertIn("下周安排", book.sheets[1].bookmarks)

    def test_percentages_are_readable_at_the_end_of_a_line(self):
        font = render.register_fonts("")[-1]
        for width in range(45, 70):
            wrapped = lines("回访率提升至37.5%，下周继续。", font, 11, width)
            self.assertTrue(any("37.5%" in line for line in wrapped), wrapped)
            self.assertFalse(any(line.startswith("，") for line in wrapped), wrapped)

    def test_long_report_keeps_the_end_and_anchors_sections_to_body_text(self):
        data = report_snapshot("business_plan")
        data["title"] = "社区服务与客户经营计划" * 7
        data["sections"].pop(1)
        data["sections"][1]["content"] = "跟进记录。\n" * 70 + "最后一行收录。"
        data["sections"].append({"kind": "body", "title": "复核安排", "content": "复核当周台账。"})
        text = self.publish(data)
        self.assertGreater(len(self.pages), 2)
        self.assertIn("最后一行收录。", text)
        self.assertEqual(text.count("跟进记录。"), 70)
        i = self.pdf.get_destination_page_number(self.pdf.outline[-1])
        self.assertIn("复核安排复核当周台账。", self.pages[i])

    def test_two_line_spill_is_recovered_without_dropping_table_rows(self):
        data = report_snapshot()
        data["sections"].insert(1, {"kind": "body", "title": "进展", "content": "当日已回访。"})
        data["sections"][2]["content"] = "门店|人数\n---|---\n" + "甲店|4\n" * 5
        data["sections"][3]["content"] = "周四查看结果。\n" * 8
        text = self.publish(data)
        self.assertIn("text_tail", self.receipt["adjustments"])
        self.assertEqual(len(self.pages), 1)
        self.assertEqual(text.count("周四查看结果。"), 8)
        self.assertEqual(text.count("甲店4"), 5)

    def test_one_line_conclusion_fits_with_preceding_table(self):
        data = report_snapshot()
        data["sections"].insert(1, {"kind": "body", "title": "进展", "content": "回访记录。\n" * 11})
        data["sections"][2]["content"] = "门店|人数\n---|---\n" + "甲店|4\n" * 4
        text = self.publish(data)
        self.assertEqual(len(self.pages), 1)
        self.assertIn("后续安排周一联系三位客户", text)

    def test_wrong_or_incomplete_contract_never_overwrites_a_published_pdf(self):
        data = report_snapshot()
        summary, table, body = data["sections"]
        bad = [
            {"report_type": "unrecognized"}, {"report_type": None}, {"report_type": ""},
            {"sections": [body, summary]}, {"sections": [summary, summary, body]},
            {"sections": [summary, table]}, {"sections": [summary] + [body] * 12},
            {"sections": [summary, dict(body, target_id="D1P1")]},
            {"sections": valid_snapshot()["sections"]},
            {"sections": [summary, dict(table, content="没有表格"), body]},
            {"sections": [summary, dict(table, content="A|B\n1|2"), body]},
            {"sections": [summary, dict(table, content="A|B\n---|---\n1|2|3"), body]},
            {"pages": [{"title": "一层平面图"}]}, {"assets": {"a": {"path": str(__file__)}}},
        ]
        self.path.write_bytes(b"keep")
        for override in bad:
            with self.subTest(override=override), self.assertRaises(ValueError):
                self.publish(dict(data, **override))
            self.assertEqual(self.path.read_bytes(), b"keep")
        del data["report_type"]
        with self.assertRaises(ValueError):
            render.validate(data)


if __name__ == "__main__":
    unittest.main()
