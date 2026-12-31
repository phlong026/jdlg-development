import copy
import hashlib
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

from reportlab.pdfgen import canvas

import survey_evidence as ev


class EvidenceTests(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        self.source = self.base / "sheet.pdf"
        self.section = self.base / "detail.pdf"
        for path, title in ((self.source, "PLAN"), (self.section, "SECTION")):
            doc = canvas.Canvas(str(path), pagesize=(300, 200))
            doc.drawString(30, 70, title)
            doc.line(130, 20, 130, 180)
            doc.save()
        self.sources = {"D4": self.source}
        first = dict(id="faceA", kind="unknown", rooms=["alpha"], a=[130, 180], b=[130, 20], index=0)
        second = dict(id="faceB", kind="unknown", rooms=["beta"], a=[115, 20], b=[115, 180], index=0)
        self.floor = dict(id="D4P1", size=[300, 200], rooms=["alpha", "beta"], components=[first, second], scale=.01)
        self.report = dict(floors=[self.floor], rows=[dict(id=rid, points=[], polygon=[[20, 20], [130, 20], [130, 110], [20, 110]]) for rid in self.floor["rooms"]])
        self.audit = dict(scene_sha256="a"*64, review_sha256="b"*64, rooms=[])
        for p, other in ((first, second), (second, first)):
            edge = dict(id=p["id"], a=p["a"], b=p["b"], resolved=False, opposite=other["id"],
                        question="需核对剖面", reason="unresolved")
            self.audit["rooms"].append(dict(id=p["rooms"][0], floor="D4P1", blockers=["unresolved_edges"],
                edges=[edge], page_sha256="c"*64, searches=[], questions=[edge["question"]]))
        self.item = dict(id="faceA", source_file=self.section.name, page=1,
                         source_sha256=hashlib.sha256(self.section.read_bytes()).hexdigest(),
                         structure=dict(kind="wall", height_mm=2600, thickness_mm=150, material="opaque",
                                        openings=[dict(kind="door", start_mm=180, width_mm=750, sill_mm=0, head_mm=2100)]))

    def packet(self, *items):
        result = ev.analyze(self.sources, self.report, self.audit)
        path = self.base / "supplement.json"
        path.write_text(json.dumps(dict(version="survey-supplement-v1", scope_sha256=result["scope_sha256"],
                                        items=list(items))))
        return path, hashlib.sha256(path.read_bytes()).hexdigest()

    def test_pair_has_one_request_and_no_architecture_is_guessed(self):
        before = copy.deepcopy((self.audit, self.report))
        data = ev.analyze(self.sources, self.report, self.audit)
        self.assertEqual((self.audit, self.report), before)
        self.assertEqual(data["changes"], [])
        self.assertTrue(data["diagnostic_only"])
        self.assertEqual(data["summary"]["edges"], 2)
        task, = data["requests"]
        self.assertEqual(task["components"], ["faceA", "faceB"])
        self.assertEqual(task["rooms"], ["alpha", "beta"])
        self.assertTrue(all(r["request_ids"] == ["faceA"] for r in data["rooms"]))
        self.assertEqual(data["documents"]["D4"], hashlib.sha256(self.source.read_bytes()).hexdigest())

    def test_verified_detail_describes_both_faces_but_never_approves(self):
        path, sha = self.packet(self.item)
        result = ev.analyze(self.sources, self.report, self.audit, path, sha)
        update, = result["changes"]
        self.assertEqual(update["structure"], self.item["structure"])
        self.assertEqual(update["components"], ["faceA", "faceB"])
        self.assertTrue(update["requires_recheck"])
        self.assertEqual(result["summary"]["pending"], 0)
        self.assertTrue(all(r["blockers"] == ["unresolved_edges"] for r in result["rooms"]))

    def test_missing_mismatched_stale_and_duplicated_proof_is_rejected(self):
        path, sha = self.packet(self.item)
        for pair in ((path, None), (None, sha), (path, "0"*64)):
            with self.assertRaises(ValueError):
                ev.analyze(self.sources, self.report, self.audit, *pair)
        self.audit["scene_sha256"] = "d"*64
        with self.assertRaises(ValueError):
            ev.analyze(self.sources, self.report, self.audit, path, sha)
        self.audit["scene_sha256"] = "a"*64
        for items in ((self.item, self.item), (dict(self.item, id="faceB"),),
                      (dict(self.item, source_file="../detail.pdf"),), (dict(self.item, page=2),),
                      (dict(self.item, source_sha256="0"*64),), (dict(self.item, approved=True),)):
            with self.assertRaises(ValueError):
                ev.analyze(self.sources, self.report, self.audit, *self.packet(*items))
        path, sha = self.packet(self.item)
        self.section.write_bytes(self.source.read_bytes())
        with self.assertRaises(ValueError):
            ev.analyze(self.sources, self.report, self.audit, path, sha)

    def test_invalid_dimensions_ambiguous_openings_and_free_text_fail_closed(self):
        opening = self.item["structure"]["openings"][0]
        for change in (dict(height_mm=True), dict(thickness_mm=-5), dict(material="mostly glass"),
                       dict(height_mm=1500), dict(openings=[dict(opening, width_mm=1500)]),
                       dict(openings=[opening, opening]), dict(openings=[dict(opening, sill_mm=1)]),
                       dict(kind="window", openings=[]), dict(kind="guard")):
            item = dict(self.item, structure=dict(self.item["structure"], **change))
            with self.subTest(change=change), self.assertRaises(ValueError):
                ev.analyze(self.sources, self.report, self.audit, *self.packet(item))

    def test_misbound_page_and_edge_do_not_silently_attach(self):
        for key, value in (("id", "D4P9"), ("size", [200, 300])):
            floor = dict(self.floor, **{key: value})
            with self.assertRaises(ValueError):
                ev.analyze(self.sources, dict(self.report, floors=[floor]), self.audit)
        self.audit["rooms"][1]["edges"][0]["opposite"] = None
        with self.assertRaises(ValueError):
            ev.analyze(self.sources, self.report, self.audit)
        self.audit["rooms"][0]["edges"][0]["a"] = [130, 170]
        with self.assertRaises(ValueError):
            ev.analyze(self.sources, self.report, self.audit)

    def test_parallel_runs_union_without_double_counting_or_inventing_height(self):
        segments = [(130, 0, 110, "WALL"), (130, 0, 110, "WALL"), (130, 110, 180, "WALL"),
                    (140, 0, 70, "WALL"), (140, 80, 180, "WALL"), (178, 20, 180, "WALL")]
        result = ev.line_evidence(segments, 130, (20, 180), .01)
        self.assertTrue(result["wall_layer"])
        self.assertEqual(result["tracks"][0]["coverage"], 1)
        self.assertEqual(result["tracks"][1]["coverage"], .9375)
        self.assertEqual(len(result["tracks"]), 2)
        self.assertNotIn("height_mm", result)
        segments = [(130, 0, 100, "WALL"), (130, 100, 181, "0"), (145, 0, 181, "WALL")]
        self.assertFalse(ev.line_evidence(segments, 130, (20, 180), .01)["wall_layer"])

    def test_camera_request_names_occluder_and_only_actually_hidden_targets(self):
        self.floor["components"].extend([
            dict(id="obstacle", kind="partition", a=[20, 20], b=[60, 20], rooms=["alpha"], index=3),
            dict(id="fixture", kind="sink", a=[15, 10], b=[20, 14], rooms=["alpha"], index=7)])
        probe = dict(insufficient=[7], blockers={"7": {"3": 80}, "8": {"3": 30}})
        room = self.audit["rooms"][0]
        room.update(searches=[dict(measured=[probe])], evidence=dict(continuous_dividers=[]))
        room["blockers"].append("camera_coverage")
        result = ev.analyze(self.sources, self.report, self.audit)
        item, = [q for q in result["requests"] if q["kind"] == "partition"]
        self.assertEqual(item["components"], ["obstacle"])
        self.assertEqual(item["blocked_targets"], ["fixture"])
        self.assertEqual(result["summary"]["dividers"], 1)

    def test_equipment_request_does_not_become_a_wall(self):
        self.report["rows"][0]["points"] = [dict(kind="washer", component="WM", point=[100, 65])]
        self.floor["components"].append(dict(id="WM", kind="washer", a=[90, 45], b=[110, 85],
                                              rooms=["alpha"], index=12))
        self.audit["rooms"][0]["blockers"].append("detail_only")
        result = ev.analyze(self.sources, self.report, self.audit)
        support, = [q for q in result["requests"] if q["kind"] == "installation"]
        self.assertEqual(support["components"], ["WM"])
        invalid = dict(self.item, id=support["id"])
        with self.assertRaises(ValueError):
            ev.analyze(self.sources, self.report, self.audit, *self.packet(invalid))
        proof = dict(invalid, structure=dict(kind="installation", support="slab",
                                             clearance_mm=80, drain=[98, 67], access_mm=850))
        output = ev.analyze(self.sources, self.report, self.audit, *self.packet(proof))
        self.assertEqual(output["changes"][0]["structure"], proof["structure"])
        self.assertEqual(output["summary"]["pending"], 1)

    def test_shared_faces_require_compatible_thickness(self):
        item = dict(self.item, structure=dict(self.item["structure"], thickness_mm=600))
        with self.assertRaises(ValueError):
            ev.analyze(self.sources, self.report, self.audit, *self.packet(item))

    def test_installation_drain_cannot_be_in_another_room(self):
        self.report["rows"][0].update(points=[dict(kind="washer", component="WM", point=[100, 65])],
                                      polygon=[[20, 20], [130, 20], [130, 110], [20, 110]])
        self.floor["components"].append(dict(id="WM", kind="washer", a=[90, 45], b=[110, 85],
                                              rooms=["alpha"], index=12))
        self.audit["rooms"][0]["blockers"].append("detail_only")
        item = dict(self.item, id="alpha-installation",
                    structure=dict(kind="installation", support="slab",
                                   clearance_mm=80, drain=[250, 67], access_mm=850))
        with self.assertRaises(ValueError):
            ev.analyze(self.sources, self.report, self.audit, *self.packet(item))

    def test_detail_on_another_page_of_the_same_document_is_allowed(self):
        doc = canvas.Canvas(str(self.source), pagesize=(300, 200))
        doc.drawString(30, 70, "PLAN")
        doc.showPage()
        doc.drawString(30, 70, "SECTION")
        doc.save()
        item = dict(self.item, source_file=self.source.name, page=2,
                    source_sha256=hashlib.sha256(self.source.read_bytes()).hexdigest())
        result = ev.analyze(self.sources, self.report, self.audit, *self.packet(item))
        self.assertEqual(len(result["changes"]), 1)
        with self.assertRaises(ValueError):
            ev.analyze(self.sources, self.report, self.audit, *self.packet(dict(item, page=1)))

    def test_page_only_fallback_explicitly_retains_uncertainty(self):
        from unittest.mock import patch
        with patch.dict("sys.modules", {"fitz": None}):
            result = ev.analyze(self.sources, self.report, self.audit)
        self.assertEqual(result["summary"]["wall_layer_edges"], 0)
        self.assertEqual(result["summary"]["pending"], 1)
        self.assertEqual(result["requests"][0]["segments"][0]["method"], "page_only")

    def test_absent_components_hold_only_the_room(self):
        self.floor["components"] = []
        for room in self.audit["rooms"]:
            room.update(blockers=["search_limit"], edges=[], questions=["请拆分目标"])
        data = ev.analyze(self.sources, self.report, self.audit)
        self.assertEqual(data["summary"]["rooms"], 2)
        self.assertEqual(data["requests"], [])

    def test_continuous_divider_request_excludes_unrelated_fixtures(self):
        self.floor["components"].extend([
            dict(id="screen", kind="partition", a=[25, 20], b=[31, 150], rooms=["alpha"], index=3),
            dict(id="distant", kind="partition", a=[90, 20], b=[97, 150], rooms=["alpha"], index=5)])
        room = self.audit["rooms"][0]
        room.update(evidence=dict(continuous_dividers=[["continuous", 28, 20, 28, 150]]))
        room["blockers"].append("camera_coverage")
        result = ev.analyze(self.sources, self.report, self.audit)
        self.assertEqual([q["id"] for q in result["requests"] if q["kind"] == "partition"], ["screen"])

    def test_corner_post_cannot_be_inferred_from_a_window_width(self):
        self.audit["rooms"][0]["edges"][0]["reason"] = "possible_corner"
        window = dict(self.item, structure=dict(kind="window", material="glass", height_mm=2600, thickness_mm=150,
                          openings=[dict(kind="window", start_mm=40, width_mm=1450, sill_mm=750, head_mm=2200)]))
        with self.assertRaises(ValueError):
            ev.analyze(self.sources, self.report, self.audit, *self.packet(window))
        window["structure"]["corner_post_mm"] = 0
        change, = ev.analyze(self.sources, self.report, self.audit, *self.packet(window))["changes"]
        self.assertEqual(change["structure"]["corner_post_mm"], 0)

    def test_diagonal_preserves_metric_length_without_projecting_wall_layers(self):
        edge = dict(id="screen", kind="partition", a=[100, 100], b=[300, 300])
        page = dict(method="pdf_vectors", dimensions=[], lines=[[(200, 100, 300, "WALL")], []])
        line = ev._segment(edge, dict(size=[400, 400], scale=.01), page)
        self.assertEqual(line["length_mm"], 2828)
        self.assertFalse(line["wall_layer"])
        self.assertEqual(line["tracks"], [])
        self.assertEqual(ev._segment(dict(edge, back="a"), dict(size=[400, 400], scale=.01), page)["length_mm"], 2000)

    def test_occluders_from_original_views_and_searches_keep_room_identity(self):
        self.floor["components"].extend([
            dict(id="screen", kind="partition", a=[20, 20], b=[60, 20], rooms=["alpha"], index=2),
            dict(id="foreign", kind="partition", a=[50, 20], b=[75, 20], rooms=["beta"], index=8),
            dict(id="window", kind="window", a=[18, 20], b=[30, 20], rooms=["alpha"], index=5),
            dict(id="basin", kind="basin", a=[16, 10], b=[18, 19], rooms=["alpha"], index=6),
            dict(id="other", kind="basin", a=[18, 12], b=[22, 16], rooms=["beta"], index=7)])
        room = self.audit["rooms"][0]
        room.update(views=[dict(insufficient=[5], blockers={"5": {"2": 800}})],
                    evidence=dict(continuous_dividers=[]))
        room["blockers"].append("camera_coverage")
        def inspect(expected):
            result = ev.analyze(self.sources, self.report, self.audit)
            item, = [q for q in result["requests"] if q["kind"] == "partition"]
            self.assertEqual(item["rooms"], ["alpha"])
            self.assertEqual(item["blocked_targets"], expected)
        inspect(["window"])
        room["searches"] = [dict(measured=[dict(insufficient=[5, 6, 7],
                                               blockers={"5": {"2": 10, "8": 15}, "6": {"2": 30}, "7": {"2": 70}})])]
        inspect(["basin", "window"])
