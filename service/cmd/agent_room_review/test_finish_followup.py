from copy import deepcopy
import json
from pathlib import Path
import tempfile
import unittest

import finish_control as fc
import finish_followup as ff
from harness import write
import whitebox as wb


def contract():
    return dict(
        room="R", label="空间", shot="S", style="浅橡木", camera=dict(
            Eye=[8.9, 5.8, 1.4], Look=[9.6, 5.1, 1.0], FOV=96, OrthoWidth=0),
        required_ids=[],
        components=[
            dict(id="D-1", kind="door", category="doorway", finish_id="door_oak",
                 finish="浅橡木门套和门框", fraction=.0057, box=[0, 82.8, 6.6, 100],
                 partial=True, touches_frame=True, occluded_fraction=0),
            dict(id="P-1", kind="partition", category="interior_partition",
                 finish_id="partition_oak", finish="浅橡木竖向格栅隔断",
                 fraction=.03, box=[0, 46, 15.9, 100], partial=True,
                 touches_frame=False, occluded_fraction=0),
            dict(id="B-1", kind="basin", category="fixture", finish_id="basin_vessel_oak",
                 finish="白色台上盆和浅橡木柜", fraction=.05,
                 box=[51, 36, 93, 100], partial=False, touches_frame=False,
                 occluded_fraction=0),
            dict(id="F-1", kind="cabinet", category="built_in", finish_id="cabinet_oak",
                 finish="天然浅橡木清漆平板柜门，细窄分缝",
                 fraction=.0013, box=[97.3, 50.4, 100, 59.4], partial=True,
                 touches_frame=True, occluded_fraction=0),
            dict(id="B-2", kind="basin", category="fixture", finish_id="basin_vessel_oak",
                 finish="白色台上盆和浅橡木柜", fraction=.16,
                 box=[46, 25, 92.4, 78], partial=False, touches_frame=False,
                 occluded_fraction=0),
            dict(id="W-1", kind="window", category="exterior_window",
                 finish_id="window_champagne", finish="细窄金属窗框",
                 fraction=.08, box=[10, 0, 34, 43], partial=True,
                 touches_frame=True, occluded_fraction=0),
        ],
        boundaries=[], counts=dict(window=1, door=2, cabinet=1, basin=2),
        finish_ledger={}, floor_finish="floor_common_oak",
        floor_description="木地板", consistency=dict(shared_component_ids=[], shared_kinds=[]),
    )


def resolution():
    return dict(
        shot="S", decision="review", image="S-result.png", image_sha256="a" * 64,
        focused=[
            dict(component_id="D-1", exact_mask=True,
                 target=dict(id="D-1", kind="door", box=[0, 82.8, 6.6, 100],
                             fraction=.0057, occluded_fraction=0, partial=True,
                             reasons=["main_audit_unknown", "frame_clipped",
                                      "tiny_visible_fragment"]),
                 reply=dict(component_id="D-1", present="unknown", fragment_match="unknown",
                            extent="cropped", evidence="连续木纹内未见到独立门套转折或厚度",
                            region=[0, 41, 35, 100])),
            dict(component_id="F-1", exact_mask=True,
                 target=dict(id="F-1", kind="cabinet", box=[97.3, 50.4, 100, 59.4],
                             fraction=.0013, occluded_fraction=0, partial=True,
                             reasons=["main_audit_unknown", "frame_clipped",
                                      "tiny_visible_fragment"]),
                 reply=dict(component_id="F-1", present="unknown", fragment_match="unknown",
                            extent="cropped", evidence="只见窄小平面，无法辨认柜门分缝和收口",
                            region=[81, 36, 100, 64])),
        ],
        result=dict(components=[
            dict(component_id="D-1", kind="door", visible="unknown", status="unknown",
                 finish="未知", evidence="仅见连续木纹"),
            dict(component_id="P-1", kind="partition", visible="yes", status="matched",
                 finish="浅橡木格栅", evidence="格栅清楚"),
            dict(component_id="B-1", kind="basin", visible="yes", status="matched",
                 finish="台上盆", evidence="可见"),
            dict(component_id="F-1", kind="cabinet", visible="unknown", status="unknown",
                 finish="未知", evidence="只见窄小平面"),
            dict(component_id="B-2", kind="basin", visible="yes", status="matched",
                 finish="台上盆", evidence="可见"),
            dict(component_id="W-1", kind="window", visible="yes", status="matched",
                 finish="金属窗框", evidence="可见"),
        ]),
    )


class FinishFollowup(unittest.TestCase):
    def test_unknown_components_get_active_capture_and_blocked_redraw_options(self):
        plan = ff.build_plan(
            dict(id="S"), contract(), resolution(),
            masks={"D-1": "masks/S__D-1.png", "F-1": "masks/S__F-1.png"},
            mask_hashes={"D-1": "1" * 64, "F-1": "2" * 64})
        self.assertEqual(plan["version"], "evidence-followup-v1")
        self.assertEqual([row["component_id"] for row in plan["items"]], ["D-1", "F-1"])
        self.assertEqual(plan["execution"],
                         dict(performed=False, imagegen_calls=0, whitebox_render_calls=0))
        self.assertEqual(plan["summary"], dict(
            unresolved_components=2, capture_requests=2, redraw_options=2,
            automatic_actions=0))

        door = plan["items"][0]
        capture = door["capture_request"]
        self.assertEqual(capture["type"], "additional_whitebox_shot")
        self.assertEqual(capture["status"], "proposed_not_rendered")
        self.assertEqual(capture["framing"]["directions"], ["left", "bottom"])
        self.assertAlmostEqual(capture["framing"]["target_fraction_goal"], .02)
        self.assertGreater(capture["framing"]["minimum_frame_scale"], 1.8)
        self.assertIn("P-1", capture["discriminator_ids"])
        self.assertNotIn("B-1", capture["discriminator_ids"])
        self.assertTrue(capture["active"])
        self.assertEqual(door["redraw_option"]["status"],
                         "blocked_until_capture_confirms_geometry")
        self.assertIn("D-1", door["redraw_option"]["instruction"])
        self.assertIn("P-1", door["redraw_option"]["instruction"])
        self.assertEqual(door["redraw_option"]["mask"], "masks/S__D-1.png")
        self.assertEqual(door["redraw_option"]["mask_sha256"], "1" * 64)

    def test_edge_cabinet_capture_moves_inward_and_redraw_stays_within_frame(self):
        step = ff.build_plan(
            dict(id="S"), contract(), resolution(),
            masks={"F-1": "masks/S__F-1.png"})["items"][1]
        capture = step["capture_request"]
        self.assertEqual(capture["framing"]["directions"], ["right"])
        self.assertGreater(capture["framing"]["minimum_frame_scale"], 3.5)
        self.assertIn("B-2", capture["discriminator_ids"])
        redraw = step["redraw_option"]
        self.assertEqual(redraw["region"], [85.3, 38.4, 100, 71.4])
        self.assertIn("画内可见", redraw["instruction"])
        self.assertIn("不得延伸到画外", redraw["instruction"])
        self.assertTrue(any("confirmed" in item for item in redraw["acceptance_checks"]))

    def test_confirmed_components_do_not_create_followup_work(self):
        data = deepcopy(resolution())
        data["focused"] = [data["focused"][0]]
        data["focused"][0]["reply"]["present"] = "confirmed"
        data["result"]["components"][0].update(visible="yes", status="matched")
        data["decision"] = "pass"
        plan = ff.build_plan(dict(id="S"), contract(), data)
        self.assertEqual([row["component_id"] for row in plan["items"]], ["F-1"])

    def test_component_without_crop_requests_source_evidence_without_redraw(self):
        c = contract()
        c["components"].append(dict(
            id="F-9", kind="cabinet", category="built_in", finish_id="cabinet_oak",
            finish="浅橡木柜", fraction=0, box=None, required=True, partial=True,
            touches_frame=False, occluded_fraction=0))
        data = resolution()
        data["focused"] = [row for row in data["focused"] if row["component_id"] != "F-1"]
        data["result"]["components"][3].update(component_id="F-9", visible="unknown", status="unknown")
        plan = ff.build_plan(dict(id="S"), c, data)
        step = next(row for row in plan["items"] if row["component_id"] == "F-9")
        self.assertEqual(step["capture_request"]["type"], "source_or_geometry_evidence_check")
        self.assertIsNone(step["redraw_option"])

    def test_plan_is_deterministic(self):
        one = ff.build_plan(dict(id="S"), contract(), resolution())
        two = ff.build_plan(dict(id="S"), contract(), resolution())
        self.assertEqual(one, two)

    def test_large_unconfirmed_target_does_not_request_shrinking(self):
        c = contract()
        c["components"][3]["fraction"] = .08
        step = ff.build_plan(dict(id="S"), c, resolution())["items"][1]
        self.assertEqual(step["capture_request"]["framing"]["target_fraction_goal"], .08)
        self.assertEqual(step["capture_request"]["framing"]["minimum_frame_scale"], 1.0)

    def test_redraw_without_exact_mask_uses_projection_scope(self):
        redraw = ff.build_plan(dict(id="S"), contract(), resolution())["items"][1]["redraw_option"]
        self.assertIsNone(redraw["mask"])
        self.assertIn("白模投影区域", redraw["instruction"])
        self.assertTrue(any("同一白模投影区域" in item for item in redraw["acceptance_checks"]))

    def test_followup_command_uses_hashed_saved_evidence_without_rendering(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            shot = "S-V1-J1"
            c = contract()
            r = resolution()
            (folder/"contracts").mkdir()
            write(folder/"contracts"/(shot+".json"), c)
            contract_sha = wb.sha((folder/"contracts"/(shot+".json")).read_bytes())
            (folder/(shot+".png")).write_bytes(b"frozen whitebox")
            whitebox_sha = wb.sha((folder/(shot+".png")).read_bytes())
            job = dict(id=shot, whitebox=shot+".png", whitebox_sha256=whitebox_sha,
                       contract_sha256=contract_sha)
            write(folder/(shot+".json"), job)
            (folder/(shot+"-result.png")).write_bytes(b"frozen final image")
            (folder/(shot+"-audit.json")).write_bytes(b"frozen base audit")
            r.update(contract_sha256=contract_sha,
                     shot=shot,
                     whitebox_sha256=whitebox_sha,
                     image_sha256=wb.sha((folder/(shot+"-result.png")).read_bytes()),
                     image=shot+"-result.png", base_audit=shot+"-audit.json",
                     base_audit_sha256=wb.sha((folder/(shot+"-audit.json")).read_bytes()))
            write(folder/(shot+"-resolved-audit.json"), r)
            row = dict(id=shot, room="S", job_sha256=wb.sha((folder/(shot+".json")).read_bytes()),
                       whitebox_sha256=r["whitebox_sha256"], contract_sha256=contract_sha)
            write(folder/"batch.json", dict(version="finish-control-v1", count=1, rows=[row]))
            digest = wb.sha((folder/"batch.json").read_bytes())

            plan = fc.followup_plan(folder, digest, shot)

            self.assertEqual(plan["execution"],
                             dict(performed=False, imagegen_calls=0, whitebox_render_calls=0))
            self.assertEqual(plan["resolved_audit_sha256"],
                             wb.sha((folder/(shot+"-resolved-audit.json")).read_bytes()))
            self.assertEqual(json.loads((folder/(shot+"-followup-plan.json")).read_text()), plan)
            with self.assertRaises(ValueError):
                fc.followup_plan(folder, digest, shot)


if __name__ == "__main__":
    unittest.main()
