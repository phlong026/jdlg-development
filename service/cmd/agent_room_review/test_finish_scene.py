from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from PIL import Image

import finish_scene as scene
import finish_studio as studio
from harness import digest, write


class SceneTests(unittest.TestCase):
    def test_partitions_first_exposed_after_rotation_are_checked(self):
        decisions = [dict(blocker="s", fixtures=["f"], action="review")]
        self.assertTrue(scene.unresolved_screen(decisions, set(), {"s"}))
        self.assertTrue(scene.unresolved_screen(decisions, {"f"}, set()))
        self.assertFalse(scene.unresolved_screen(decisions, set(), {"a"}))
        decisions[0]["action"] = "panel_edge"
        self.assertFalse(scene.unresolved_screen(decisions, {"s"}, {"f"}))

    def test_archive_cannot_clear_an_unresolved_floor_boundary(self):
        self.assertEqual(scene.upstream_review(dict(planned=True, joint_ok=True, unresolved_edges=["edge"])),
                         ["unresolved_edges"])
        self.assertEqual(scene.upstream_review(dict(planned=False, joint_ok=True, unresolved_edges=[])),
                         ["upstream_view"])

    def test_freeze_detects_page_replacement_and_marks_legacy_sources(self):
        self.assertEqual(scene.sheet_binding({"f":{}}, {}, {"f.png":"one"}), "legacy_manifest")
        batch = dict(plan_pages={"f": "one"})
        self.assertEqual(scene.sheet_binding({"f":{}}, batch, {"f.png":"one"}), "frozen_pages")
        with self.assertRaisesRegex(ValueError, "floor plan changed"):
            scene.sheet_binding({"f":{}}, batch, {"f.png":"two"})

    def test_desk_chair_does_not_turn_into_a_dining_chair(self):
        components = [dict(kind="chair",id="c",index=1,rooms=["space"]),
                      dict(kind="desk",id="d",index=2,rooms=["space"])]
        c = scene._shot_contract(dict(required_ids=[]), {1:dict(parts={"other": 10000}, near_clipped=False)},
                                 dict(components=components), {}, Image.new("I", (100,100), 1), [])
        self.assertNotIn("餐椅", c["components"][0]["finish"])

    def test_final_visible_area_and_framing_are_independent_of_decor(self):
        def evaluate(n, isolated, framed=1, near=False):
            view = dict(subjects=[dict(index=2, before=n, visible=n)])
            surfaces = {2: dict(parts={"other": n}, in_frame=framed, near_clipped=near,
                                isolated_pixels=isolated)}
            scene.assess_subjects(view, surfaces, {2: 3000}, {2: "chair"}, 10000)
            return view
        self.assertTrue(evaluate(1,1)["insufficient"])
        self.assertTrue(evaluate(1000,2000)["insufficient"])
        self.assertTrue(evaluate(900,1000,.87)["insufficient"])
        self.assertTrue(evaluate(900,1000,near=True)["insufficient"])
        self.assertFalse(evaluate(900,1000)["insufficient"])
        self.assertEqual(evaluate(900,1000)["subjects"][0]["original"], 3000)

    def test_a_mixed_batch_is_held_before_any_receipt_is_created(self):
        with patch.object(studio, "jobs", return_value={"first": (dict(scene_ready=True), {}),
                                                       "other": (dict(scene_ready=False), {})}), \
                patch("codex_image.generate") as gen:
            with self.assertRaisesRegex(ValueError, "scene needs review"):
                studio.dispatch(Path("empty"), "unused", "first")
            gen.assert_not_called()

    def test_current_pose_name_and_newly_visible_window_drive_prompt(self):
        im = Image.new("I", (100,100), 4)
        im.paste(5,(0,0,40,50))
        components = [dict(kind="bench",id="b",index=4,rooms=["one"]),
                      dict(kind="window",id="w",index=5,rooms=["one"])]
        surfaces = {4: dict(parts=dict(other=8000),near_clipped=False),
                    5: dict(parts=dict(jamb_a=2000),near_clipped=False)}
        old = dict(required_ids=[],label="房间",style="暖白",camera=dict(Eye=[0,0,1.5],FOV=78))
        contract = scene._shot_contract(old, surfaces, dict(components=components),
                                        {4: dict(asset="ottoman")}, im, [])
        text = studio.prompt(contract)
        self.assertIn("脚凳",text)
        self.assertNotIn("长凳",text)
        self.assertNotIn("本镜无外窗",text)
        self.assertNotIn("龙头",text)

    def test_scene_visibility_follows_the_camera_not_the_owner_room(self):
        spec = [dict(kind="diffuser", host=1, index=7, center=[.1, .3, 1], size=[.1, .1, .2])]
        support = Image.new("I", (100, 80), 1)
        views = []
        for x in [12, 75]:
            frame = support.copy()
            frame.paste(7, (x, 5, x+8, 19))
            stats = scene.visibility(support, frame, spec, [1])
            self.assertEqual(stats["subjects"][0]["visible"], 7888)
            item, = stats["decorations"]
            self.assertEqual(item["pixels"], 112)
            self.assertEqual(item["box"][0], x)
            views.append(item)
        self.assertEqual(views[0]["index"], views[1]["index"])
        self.assertFalse(scene.visibility(support, support, spec, [1])["decorations"])
        self.assertTrue(scene.visibility(support, Image.new("I", (100, 80), 7), spec, [1])["lost"])
        with self.assertRaises(ValueError):
            scene.visibility(support, Image.new("I", support.size, 88), spec, [1])

    def test_prompt_only_names_visible_furnishings_and_has_no_generic_additions(self):
        c = dict(camera=dict(Eye=[0,0,1.5], FOV=78), style="浅木", label="空间",
                 components=[dict(kind="chair", scope="identifiable", box=[1,2,4,5], finish="圆弧椅")])
        self.assertIn("只允许少量",studio.prompt(c))
        c["decorations"] = [dict(kind="diffuser",box=[40,30,45,65],index=70,host=21)]
        prompt = studio.prompt(c)
        self.assertIn("香薰",prompt)
        self.assertNotIn("只允许少量",prompt)
        self.assertIn("40",prompt)
        c["decorations"] = []
        self.assertNotIn("香薰",studio.prompt(c))

    def test_scene_shares_a_sealed_floor_schedule_and_rejects_an_unreviewed_view(self):
        with tempfile.TemporaryDirectory() as root:
            folder = Path(root)
            row = dict(id="R-V1-J1", camera=dict(FOV=60), whitebox_sha256="white", scene_ready=False,
                       source_whitebox_sha256="source", contract_sha256="contract", job_sha256="job", passes={})
            jobs = {row["id"]: (row, {"contract_sha256":"contract"})}
            support = folder/(row["id"]+"__scene_support.png")
            support.write_bytes(b"registered")
            view = dict(row, ready=False, review=["upstream_view"], support=scene._record(support))
            report = folder/"scene.json"
            source = dict(review_sha256="report", prepared_sha256="prepared", tool_sha256="tool")
            write(report,dict(version=scene.VERSION,views=[view],**source))
            batch = dict(scene_sha256=digest(report), rows=[row],**source)
            scene.check_schedule(folder, batch, jobs)
            row["scene_ready"] = True
            with self.assertRaisesRegex(ValueError, "changed scene view"):
                scene.check_schedule(folder, batch, jobs)
            row["scene_ready"] = False
            support.write_bytes(b"changed")
            with self.assertRaisesRegex(ValueError, "changed scene view"):
                scene.check_schedule(folder, batch, jobs)
            report.write_bytes(b"{}")
            with self.assertRaisesRegex(ValueError, "scene report changed"):
                scene.check_schedule(folder, batch, jobs)

    def test_historical_controls_stay_protected_and_mixed_inputs_stop_before_render(self):
        with tempfile.TemporaryDirectory() as root, patch("codex_image.generate") as gen:
            folder = Path(root)
            write(folder/"report.json", dict(version="joint-v1"))
            with self.assertRaises(ValueError):
                scene.build(folder, "wrong", folder/"s", folder/"m", folder/"nested")
            with self.assertRaises(ValueError):
                scene.build(folder, "wrong", folder/"s", folder/"m", folder.parent/"unused-scene")
            gen.assert_not_called()
