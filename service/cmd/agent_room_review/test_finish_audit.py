import copy
import tempfile
import unittest

import finish_audit as fa
import finish_control as fc


def contract():
    return dict(
        room="R", label="空间", shot="S", style="浅橡木", camera={}, required_ids=["F-1"],
        components=[
            dict(id="F-1", kind="desk", category="furniture", finish_id="desk_oak", finish="浅橡木书桌", required=True),
            dict(id="F-2", kind="cabinet", category="built_in", finish_id="cabinet_oak", finish="浅橡木柜", required=False),
        ],
        boundaries=[dict(id="OPEN-1", kind="open_boundary", rooms=["R"], box=[40, 0, 100, 60])],
        counts={k: 0 for k in fc.SALIENT} | dict(desk=1, cabinet=1),
        finish_ledger={"desk_oak": "浅橡木书桌"}, floor_finish="floor_common_oak",
        floor_description="木地板", consistency=dict(shared_component_ids=["F-2"], shared_kinds=["cabinet"]),
    )


def reply():
    return dict(
        opening_counts=[
            dict(kind="window", expected=0, observed=0, status="matched", evidence="无窗"),
            dict(kind="door", expected=0, observed=0, status="matched", evidence="无门"),
        ],
        virtual_openings=[
            dict(component_id="OPEN-1", appearance="interior", status="matched", evidence="连续室内", region=[40, 0, 100, 60])
        ],
        components=[
            dict(component_id="F-1", kind="desk", visible="yes", status="matched", finish="wood", evidence="书桌可见"),
            dict(component_id="F-2", kind="cabinet", visible="yes", status="matched", finish="wood", evidence="柜体可见"),
        ],
        violations=[], summary="通过",
    )


class FinishAudit(unittest.TestCase):


    def test_opening_expectation_uses_component_inventory_when_counts_lack_it(self):
        c = contract()
        c["components"].append(dict(id="D-1", kind="door", category="doorway",
                                    finish_id="door_oak", finish="木门", required=False))
        r = reply()
        r["opening_counts"][1].update(observed=1, status="matched", evidence="一处门洞")
        result = fa._validate_reply(r, c)
        self.assertEqual(result["opening_counts"][1]["expected"], 1)
        self.assertEqual(result["opening_counts"][1]["status"], "matched")

    def test_model_status_is_normalized_from_observed_values(self):
        c = contract()
        r = reply()
        r["opening_counts"][0].update(observed=1, status="matched", evidence="右侧多出窗")
        r["virtual_openings"][0].update(appearance="window", status="matched", evidence="被画成窗")
        result = fa._validate_reply(r, c)
        self.assertEqual(result["opening_counts"][0]["status"], "conflict")
        self.assertEqual(result["virtual_openings"][0]["status"], "conflict")


    def test_vision_resolves_images_before_changing_directory(self):
        from pathlib import Path
        from unittest.mock import patch
        captured = {}
        def run(cmd, **kwargs):
            captured["cmd"] = cmd
            raise RuntimeError("stop")
        with tempfile.TemporaryDirectory() as tmp, patch.object(fa.subprocess, "run", side_effect=run):
            try:
                fa._vision(Path(tmp), "relative/white.png", "relative/image.png", contract())
            except RuntimeError:
                pass
        inputs = [captured["cmd"][i+1] for i, x in enumerate(captured["cmd"]) if x == "-i"]
        self.assertEqual(len(inputs), 2)
        self.assertTrue(all(Path(x).is_absolute() for x in inputs))

    def test_missing_coverage_becomes_unknown_not_silent_pass(self):
        c = contract()
        r = reply()
        r["components"] = r["components"][:1]
        r["virtual_openings"] = []
        result = fa._validate_reply(r, c)
        self.assertEqual(len(result["components"]), 2)
        self.assertEqual(result["components"][1]["status"], "unknown")
        self.assertEqual(result["virtual_openings"][0]["status"], "unknown")
        decision, _, gate = fa._blocking(c, result, dict(after=.9, after_lift=.6, aspect_changed=False))
        self.assertEqual(decision, "review")
        self.assertGreater(gate["unknown_ratio"], .5)

    def test_phantom_window_and_extra_bed_are_blocking(self):
        c = contract()
        r = reply()
        r["opening_counts"][0].update(observed=1, status="conflict", evidence="右侧被画成树景窗")
        r["virtual_openings"][0].update(appearance="window", status="conflict", evidence="开放边界被画成窗")
        r["violations"] = [
            dict(code="extra_component", component_id="bed", evidence="左侧多出床角", correction="移除床角", region=[0, 40, 15, 100]),
        ]
        result = fa._validate_reply(r, c)
        decision, violations, _ = fa._blocking(c, result, dict(after=.9, after_lift=.6, aspect_changed=False))
        self.assertEqual(decision, "correct")
        self.assertEqual({v["code"] for v in violations if v["blocking"]},
                         {"extra_component", "phantom_opening", "misclassified_boundary"})

    def test_shared_finish_mismatch_blocks_but_cosmetic_note_does_not(self):
        c = contract()
        r = reply()
        r["violations"] = [dict(code="finish_mismatch", component_id="F-2", evidence="柜体变深色",
                                correction="恢复浅橡木", region=[0, 0, 20, 80])]
        result = fa._validate_reply(r, c)
        decision, violations, _ = fa._blocking(c, result, dict(after=.9, after_lift=.6, aspect_changed=False))
        self.assertEqual(decision, "correct")
        self.assertTrue(violations[0]["blocking"])
        r2 = reply()
        r2["violations"] = [dict(code="finish_mismatch", component_id="F-1", evidence="桌面明暗略深",
                                 correction="无", region=[0, 0, 20, 80])]
        c2 = copy.deepcopy(c)
        c2["consistency"] = dict(shared_component_ids=[], shared_kinds=[])
        c2["components"].append(dict(id="F-3", kind="chair", category="furniture", finish_id="chair_oak_linen",
                                     finish="浅橡木椅", required=False))
        r2["components"].append(dict(component_id="F-3", kind="chair", visible="yes", status="matched",
                                     finish="wood", evidence="椅子可见"))
        r2["violations"][0]["component_id"] = "F-3"
        result2 = fa._validate_reply(r2, c2)
        decision2, violations2, _ = fa._blocking(c2, result2, dict(after=.9, after_lift=.6, aspect_changed=False))
        self.assertEqual(decision2, "review")
        self.assertFalse(violations2[0]["blocking"])


    def test_architectural_finish_change_blocks_even_in_single_shot(self):
        c = contract()
        c["components"].append(dict(id="P-1", kind="partition", category="solid_envelope",
                                    finish_id="partition_ivory", finish="暖象牙白隔墙", required=False))
        r = reply()
        r["components"].append(dict(component_id="P-1", kind="partition", visible="yes", status="conflict",
                                    finish="wood", evidence="整面隔墙画成木饰面高柜"))
        r["violations"] = [dict(code="finish_mismatch", component_id="P-1", evidence="隔墙被画成木饰面高柜",
                                correction="恢复暖象牙白哑光隔墙", region=[8, 18, 32, 75])]
        result = fa._validate_reply(r, c)
        decision, violations, _ = fa._blocking(c, result, dict(after=.9, after_lift=.6, aspect_changed=False))
        self.assertEqual(decision, "correct")
        self.assertTrue(violations[0]["blocking"])

    def test_projection_gate_can_trigger_correction(self):
        c = contract()
        result = fa._validate_reply(reply(), c)
        decision, violations, gate = fa._blocking(c, result, dict(after=.51, after_chance=.20, after_lift=.31,
                                                                  aspect_changed=False))
        self.assertEqual(decision, "correct")
        self.assertTrue(any(v["code"] == "projection_drift" and v["blocking"] for v in violations))
        self.assertFalse(gate["projection_ok"])


if __name__ == "__main__":
    unittest.main()
