import copy
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from reportlab.pdfgen import canvas

from harness import parse
import survey_intake as intake
import whitebox as wb


class IntakeTests(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.dest = self.root / "draft"
        self.pdf = self.root / "plans.pdf"
        page = canvas.Canvas(str(self.pdf), pagesize=(600, 400))
        page.drawString(30, 150, "OTHER")
        page.showPage()
        page.drawString(55, 38, "5400")
        page.drawString(130, 200, "Office")
        page.showPage()
        page.save()
        self.docs = {"D2": (self.pdf, wb.sha(self.pdf.read_bytes()))}

    def test_pdf_only_keeps_selected_page_and_never_claims_a_room(self):
        with patch.object(intake.model, "build", side_effect=AssertionError("cannot build without survey")):
            result = intake.prepare(self.docs, ["D2P2"], self.dest)
        report = parse((self.dest / "intake.json").read_bytes())
        self.assertEqual(report["summary"], result)
        self.assertEqual(result["rooms"], 0)
        self.assertEqual(report["status"], "awaiting_readings")
        self.assertTrue(report["diagnostic_only"])
        self.assertEqual([p.name for p in self.dest.iterdir()], ["intake.json"])
        sheet, = report["pages"]
        self.assertEqual(sheet["id"], "D2P2")
        self.assertEqual([d["text"] for d in sheet["dimensions"]], ["5400"])
        self.assertEqual([d["text"] for d in sheet["label_candidates"]], ["Office"])
        self.assertTrue(sheet["questions"])

    def test_unpinned_changed_or_wrong_pages_never_publish(self):
        for docs, pages in ((self.docs, []), (self.docs, ["D2P2"]*2), (self.docs, ["D02P2"]),
                            (self.docs, ["D2P3"]), (self.docs, ["D1P1"]),
                            ({"D2": (self.pdf, "0"*64)}, ["D2P1"])):
            with self.subTest(pages=pages), self.assertRaises(ValueError):
                intake.prepare(docs, pages, self.dest)
            self.assertFalse(self.dest.exists())

    def test_scanned_or_empty_sheet_asks_for_manual_measurement(self):
        page = canvas.Canvas(str(self.pdf), pagesize=(320, 480))
        page.showPage()
        page.save()
        self.docs["D2"] = (self.pdf, wb.sha(self.pdf.read_bytes()))
        intake.prepare(self.docs, ["D2P1"], self.dest)
        sheet = parse((self.dest / "intake.json").read_bytes())["pages"][0]
        self.assertFalse(sheet["dimensions"])
        self.assertFalse(sheet["walls"])
        self.assertFalse(sheet["opening_candidates"])
        self.assertTrue(sheet["questions"])

    def test_openings_need_a_layer_or_matching_double_face_gap(self):
        walls = [(100, 10, 120, "WALL"), (100, 150, 300, "A-WALL"),
                 (110, 10, 120, "WALL"), (110, 150, 300, "WALL")]
        hints = intake.vector_candidates([walls, [(200, 30, 80, "WINDOW"), (300, 125, 140, "DOOR")]], 500)
        self.assertEqual(len(hints["walls"]), 4)
        self.assertEqual(sorted(e["kind"] for e in hints["opening_candidates"]), ["door", "wall_gap", "window"])
        self.assertFalse(intake.vector_candidates([walls[:3], []], 500)["opening_candidates"])
        self.assertFalse(intake.vector_candidates([[*walls[:2], *walls[:2]], []], 500)["opening_candidates"])

    def test_only_one_explicit_worker_profile_can_build_a_draft(self):
        paired = (self.pdf, self.pdf, self.root, self.pdf, "0"*64)
        for options in ({}, dict(worker_pages=self.root, worker_tool=self.pdf, poppler_replay=True),
                        dict(worker_pages=self.root, poppler_replay=True, geometry_tool=self.pdf, review_tool=self.pdf)):
            with self.subTest(options=options), self.assertRaises(ValueError):
                intake.prepare(self.docs, ["D2P2"], self.dest, paired=paired, **options)
            self.assertFalse(self.dest.exists())

    def test_raw_readings_build_unapproved_geometry_and_surface_disagreements(self):
        box = [[10, 20], [300, 20], [300, 190], [10, 190]]
        obs = dict(id="A", plan_id="D2P2", page_sha256="a"*64,
                   camera=dict(polygon=box, targets=[dict(kind="door", point=[10, 85])]))
        payload = dict(payload=[obs])
        trace = dict(A=dict(cuts=[["door", 10, 75, 10, 95]], furniture=[]))
        verify = dict(A=dict(polygon=box, openings=[], points=[[10, 85]]))
        size, scales = {"D2P2.png": [600, 400]}, {"D2P2.png": .01}
        inputs = dict(trace=(trace, scales, size), survey=(verify, scales, size))
        old = copy.deepcopy((inputs, payload))
        report, surveys = intake.measurements(inputs, payload, {"A": "Office"})
        self.assertEqual(old, (inputs, payload))
        self.assertEqual(report["floors"][0]["rooms"], ["A"])
        self.assertEqual(surveys, {"D2P2": dict(size=[600, 400], sha256="a"*64)})
        self.assertEqual(report["rows"][0]["outline_iou"], 1)
        self.assertIn("opening_mismatch", report["rows"][0]["issues"])
        inputs["survey"] = verify, {"D2P2.png": .018}, size
        with self.assertRaises(ValueError):
            intake.measurements(inputs, payload, {"A": "Office"})

    def test_existing_output_is_never_replaced(self):
        self.dest.mkdir()
        keep = self.dest/"intake.json"
        keep.write_text("existing")
        with self.assertRaises(ValueError):
            intake.prepare(self.docs, ["D2P2"], self.dest)
        self.assertEqual(keep.read_text(), "existing")

    def test_unsorted_rooms_and_missing_or_displaced_measurements_never_disappear(self):
        box = [[10, 20], [300, 20], [300, 190], [10, 190]]
        points = {"B": [None], "A": [[10, 145]]}
        payload = dict(payload=[dict(id=rid, plan_id="D2P2", page_sha256="a"*64,
                     camera=dict(polygon=box, targets=[dict(kind="door", point=[10, 85])])) for rid in points])
        trace = {rid: dict(cuts=[], furniture=[]) for rid in points}
        verify = {rid: dict(polygon=box, openings=[], points=pts) for rid, pts in points.items()}
        size, scales = {"D2P2.png": [600, 400]}, {"D2P2.png": .01}
        inputs = dict(trace=(trace, scales, size), survey=(verify, scales, size))
        report, _ = intake.measurements(inputs, payload, {"A": "Office", "B": "Hall"})
        self.assertEqual(report["floors"][0]["rooms"], ["A", "B"])
        self.assertTrue(all("anchor_mismatch" in r["issues"] for r in report["rows"]))
        payload["payload"][0]["camera"]["targets"] = []
        report, _ = intake.measurements(inputs, payload, {"A": "Office", "B": "Hall"})
        self.assertIn("missing_targets", wb.index(report["rows"])["B"]["issues"])

    def test_canonical_target_list_can_include_a_shared_opening(self):
        polygon = [[10, 20], [300, 20], [300, 190], [10, 190]]
        target = dict(kind="door", point=[10, 85])
        payload = dict(payload=[dict(id="A", plan_id="D2P2", page_sha256="a"*64,
                                     camera=dict(polygon=polygon, targets=[]))])
        plans = [dict(room=dict(id="A", control=dict(views=[dict(camera=dict(targets=[target]))])))]
        size, scales = {"D2P2.png": [600, 400]}, {"D2P2.png": .01}
        inputs = dict(trace=(dict(A=dict(cuts=[], furniture=[])), scales, size),
                      survey=(dict(A=dict(polygon=polygon, openings=[], points=[[10, 86]])), scales, size))
        report, _ = intake.measurements(inputs, payload, {"A": "Room"}, plans)
        row, = report["rows"]
        self.assertEqual(row["targets"], [target])
        self.assertFalse(row["issues"])
        intake.bind_points(report, {"D2P2": (dict(components=[]), {}, b"")})
        self.assertIn("unbound_subject", row["issues"])
