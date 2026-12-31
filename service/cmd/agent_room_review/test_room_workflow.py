import copy
import math
import unittest
import tempfile
from pathlib import Path

import room_workflow as wf


class WorkflowTest(unittest.TestCase):
    def setUp(self):
        self.shot = dict(camera=dict(Eye=[1., 2., 1.55], Look=[1.5, 1., 1.50], FOV=78, OrthoWidth=0),
                         source="left", portal="opening", targets=[5], subjects=[dict(index=5, sufficient=True)],
                         background=.21, insufficient=[], landmarks=[5])
        self.floor = dict(scale=.01, links=[dict(kind="door", id="opening", rooms=["left", "right"], passage=True)])
        self.points = [dict(kind="sink", point=[142, 123], part=5, instance_ok=True, semantic_ok=True)]
        self.targets = [dict(kind="sink", point=[142, 123])]

    def test_worker_pages_must_be_the_same_frozen_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            page = root / "D2P5.png"
            page.write_bytes(b"page bytes")
            row = dict(room=dict(plan_id="D2P5", page_sha256=wf.wb.sha(page.read_bytes())))
            wf.verify_worker_pages(root, [row, row])
            for failure in ["other", "missing", "link", "ambiguous", "changed"]:
                page.unlink(missing_ok=True)
                (root / "D2P5.jpg").unlink(missing_ok=True)
                if failure == "other":
                    page.write_bytes(b"same plan, different renderer")
                elif failure == "link":
                    (root / "other").write_bytes(b"page bytes")
                    page.symlink_to(root / "other")
                elif failure in ("ambiguous", "changed"):
                    page.write_bytes(b"page bytes")
                    if failure == "ambiguous":
                        (root / "D2P5.jpg").write_bytes(b"page bytes")
                rows = [row]
                if failure == "changed":
                    rows.append(dict(room=dict(plan_id="D2P5", page_sha256="d"*64)))
                with self.assertRaises(ValueError, msg=failure):
                    wf.verify_worker_pages(root, rows)

    def test_project_oblique_view(self):
        result = wf.pose("right", self.shot, self.floor, self.points, self.targets)
        self.assertEqual(result["visible"], [0])
        self.assertEqual(result["origin"], [100, 200])
        self.assertEqual(result["facing"], "a")
        self.assertEqual(result["yaw_milli"], round(math.degrees(math.atan(.5))*1000))
        self.assertTrue(result["through_portal"])
        self.assertEqual(result["height_mm"], 1550)
        self.assertLess(result["pitch_milli"], 0)

    def test_wrong_identity_or_weak_evidence(self):
        for mode in ["unknown", "changed", "insufficient", "background", "wall", "wrong_source", "duplicate", "wrong_label"]:
            shot, floor, points = map(copy.deepcopy, (self.shot, self.floor, self.points))
            if mode == "unknown":
                points[0]["kind"] = "desk"
            elif mode == "changed":
                points[0]["point"][0] += 1
            elif mode == "insufficient":
                shot["subjects"][0]["sufficient"] = False
            elif mode == "background":
                shot["background"] = .3001
            elif mode == "wall":
                floor["links"][0]["passage"] = False
            elif mode == "wrong_source":
                shot["source"] = "x"
            elif mode == "duplicate":
                points.append(copy.deepcopy(points[0]))
            elif mode == "wrong_label":
                shot["targets"] = [8]
            with self.subTest(mode=mode), self.assertRaises(ValueError):
                wf.pose("right", shot, floor, points, self.targets)

    def test_payload_digest_ignores_spacing_but_not_replacement(self):
        self.assertEqual(wf.payload_sha([{"a": 1}]), wf.payload_sha([dict(a=1)]))
        self.assertNotEqual(wf.payload_sha([{"a": 1}]), wf.payload_sha([{"a": 2}]))

    def test_cannot_remove_or_replace_baseline(self):
        raw, plans = b'{"scope":"one"}', [{"answer": 1}]
        scope = dict(version=wf.wb.POLICY["version"], policy=wf.wb.sha(wf.wb.encode(wf.wb.POLICY)),
                     delivery=wf.wb.sha(raw), plans=wf.wb.sha(wf.wb.encode(plans)))
        wf.check_scope(raw, plans, scope)
        for new_raw, new_plans, new_scope in [(raw+b" ", plans, scope), (raw, [], scope),
                                              (raw, plans, {}), (raw, plans, dict(scope, policy="other"))]:
            with self.assertRaises(ValueError):
                wf.check_scope(new_raw, new_plans, new_scope)

    def test_landing_and_retired_archive_warning(self):
        self.floor.update(landing=[1], components=[dict(id="opening", rooms=["right"], kind="virtual")])
        self.shot.update(source="landing", review=["unresolved_edges", "upstream_view"])
        self.assertTrue(wf.pose("right", self.shot, self.floor, self.points, self.targets)["through_portal"])
        self.shot["review"].append("panel_obscured")
        with self.assertRaises(ValueError):
            wf.pose("right", self.shot, self.floor, self.points, self.targets)
