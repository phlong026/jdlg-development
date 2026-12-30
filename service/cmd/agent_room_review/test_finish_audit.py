import copy
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from harness import digest, write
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

    def test_local_audit_never_issues_final_acceptance(self):
        for matched in (False, True):
            with self.subTest(matched=matched), tempfile.TemporaryDirectory() as tmp:
                folder = Path(tmp)
                shot = "S-V1-J1"
                c = contract()
                (folder/"contracts").mkdir()
                write(folder/"contracts"/(shot+".json"), c)
                contract_sha = digest(folder/"contracts"/(shot+".json"))
                (folder/(shot+".png")).write_bytes(b"whitebox")
                image_name = shot+"-local-corrected.png"
                (folder/image_name).write_bytes(b"local image")
                row = dict(id=shot, contract_sha256=contract_sha,
                           whitebox_sha256=digest(folder/(shot+".png")))
                write(folder/(shot+"-local-correction.json"), dict(
                    version="local-supplemental-correction-v1", shot=shot,
                    component_id="F-1", output_file=image_name,
                    output_sha256=digest(folder/image_name)))
                result = reply()
                if not matched:
                    next(row for row in result["components"]
                         if row["component_id"] == "F-1").update(
                             visible="unknown", status="unknown")
                with patch.object(fa.fc, "jobs", return_value=[(row, {})]), \
                        patch.object(fa, "_vision", return_value=result), \
                        patch.object(fa, "projection_check", return_value=dict(
                            samples=1, after=.9, after_lift=.6, aspect_changed=False)), \
                        patch.object(fa, "_blocking", return_value=("pass", [], dict())):
                    fa.audit_shot(
                        folder, "digest", shot, "/tmp/projection",
                        image=folder/image_name, label="local-corrected")
                self.assertTrue((folder/(shot+"-local-corrected-audit.json")).is_file())
                self.assertFalse((folder/(shot+"-local-corrected-resolved-accepted.json")).exists())

    def test_local_corrected_image_cannot_be_relabeled_as_ordinary_audit(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            shot = "S-V1-J1"
            c = contract()
            (folder/"contracts").mkdir()
            write(folder/"contracts"/(shot+".json"), c)
            (folder/(shot+".png")).write_bytes(b"whitebox")
            image_name = shot+"-local-corrected.png"
            (folder/image_name).write_bytes(b"local image")
            row = dict(id=shot, contract_sha256=digest(folder/"contracts"/(shot+".json")),
                       whitebox_sha256=digest(folder/(shot+".png")))
            write(folder/(shot+"-local-correction.json"), dict(
                version="local-supplemental-correction-v1", shot=shot,
                component_id="F-1", output_file=image_name,
                output_sha256=digest(folder/image_name)))
            with patch.object(fa.fc, "jobs", return_value=[(row, {})]), \
                    patch.object(fa, "_vision", return_value=reply()) as vision, \
                    patch.object(fa, "projection_check", return_value=dict(
                        samples=1, after=.9, after_lift=.6, aspect_changed=False)), \
                    patch.object(fa, "_blocking", return_value=("pass", [], dict())):
                with self.assertRaisesRegex(ValueError, "local corrected image requires"):
                    fa.audit_shot(
                        folder, "digest", shot, "/tmp/projection",
                        image=folder/image_name, label="corrected")
            vision.assert_not_called()
            self.assertFalse((folder/(shot+"-accepted.json")).exists())

    def test_other_shot_local_corrected_image_cannot_be_relabeled_as_ordinary_audit(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            shot = "S-V1-J1"
            (folder/"contracts").mkdir()
            write(folder/"contracts"/(shot+".json"), contract())
            (folder/(shot+".png")).write_bytes(b"whitebox")
            foreign = "S-V2-J2-local-corrected.png"
            (folder/foreign).write_bytes(b"another shot local image")
            row = dict(id=shot, contract_sha256=digest(folder/"contracts"/(shot+".json")),
                       whitebox_sha256=digest(folder/(shot+".png")))
            with patch.object(fa.fc, "jobs", return_value=[(row, {})]), \
                    patch.object(fa, "_vision", return_value=reply()) as vision, \
                    patch.object(fa, "projection_check", return_value=dict(
                        samples=1, after=.9, after_lift=.6, aspect_changed=False)), \
                    patch.object(fa, "_blocking", return_value=("pass", [], dict())):
                with self.assertRaisesRegex(ValueError, "local corrected image requires"):
                    fa.audit_shot(
                        folder, "digest", shot, "/tmp/projection",
                        image=folder/foreign, label="corrected")
            vision.assert_not_called()
            self.assertFalse((folder/(shot+"-accepted.json")).exists())

    def test_case_variant_local_corrected_image_cannot_be_relabeled_as_ordinary_audit(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            shot = "S-V1-J1"
            (folder/"contracts").mkdir()
            write(folder/"contracts"/(shot+".json"), contract())
            (folder/(shot+".png")).write_bytes(b"whitebox")
            variant = shot+"-LOCAL-CORRECTED.png"
            (folder/variant).write_bytes(b"case variant local image")
            row = dict(id=shot, contract_sha256=digest(folder/"contracts"/(shot+".json")),
                       whitebox_sha256=digest(folder/(shot+".png")))
            with patch.object(fa.fc, "jobs", return_value=[(row, {})]), \
                    patch.object(fa, "_vision", return_value=reply()) as vision, \
                    patch.object(fa, "projection_check", return_value=dict(
                        samples=1, after=.9, after_lift=.6, aspect_changed=False)), \
                    patch.object(fa, "_blocking", return_value=("pass", [], dict())):
                with self.assertRaisesRegex(ValueError, "local corrected image requires"):
                    fa.audit_shot(
                        folder, "digest", shot, "/tmp/projection",
                        image=folder/variant, label="corrected")
            vision.assert_not_called()
            self.assertFalse((folder/(shot+"-accepted.json")).exists())

    def test_local_audit_rejects_an_unbound_image_before_vision(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            shot = "S-V1-J1"
            (folder/"contracts").mkdir()
            write(folder/"contracts"/(shot+".json"), contract())
            (folder/(shot+".png")).write_bytes(b"whitebox")
            (folder/(shot+"-result.png")).write_bytes(b"original")
            local_name = shot+"-local-corrected.png"
            (folder/local_name).write_bytes(b"local")
            row = dict(id=shot, contract_sha256=digest(folder/"contracts"/(shot+".json")),
                       whitebox_sha256=digest(folder/(shot+".png")))
            write(folder/(shot+"-local-correction.json"), dict(
                version="local-supplemental-correction-v1", shot=shot,
                component_id="F-1", output_file=local_name,
                output_sha256=digest(folder/local_name)))
            with patch.object(fa.fc, "jobs", return_value=[(row, {})]), \
                    patch.object(fa, "_vision") as vision:
                with self.assertRaises(ValueError):
                    fa.audit_shot(
                        folder, "digest", shot, "/tmp/projection",
                        image=folder/(shot+"-result.png"), label="local-corrected")
            vision.assert_not_called()

    def test_deterministic_gate_vetoes_visual_confirmation_for_local_target(self):
        for structural_pass in (False, True):
            with self.subTest(structural_pass=structural_pass), \
                    tempfile.TemporaryDirectory() as tmp:
                folder = Path(tmp)
                shot = "S-V1-J1"
                c = contract()
                (folder/"contracts").mkdir()
                write(folder/"contracts"/(shot+".json"), c)
                (folder/(shot+".png")).write_bytes(b"whitebox")
                image_name = shot+"-local-corrected.png"
                (folder/image_name).write_bytes(b"local image")
                row = dict(id=shot, contract_sha256=digest(
                    folder/"contracts"/(shot+".json")),
                    whitebox_sha256=digest(folder/(shot+".png")))
                write(folder/(shot+"-local-correction.json"), dict(
                    version="local-supplemental-correction-v2", shot=shot,
                    component_id="F-1", output_file=image_name,
                    output_sha256=digest(folder/image_name)))
                structural = dict(
                    version="local-structural-check-v1",
                    **{"pass": structural_pass},
                    reasons=[] if structural_pass else [
                        "new_structural_edge_support"])
                with patch.object(fa.fc, "jobs", return_value=[(row, {})]), \
                        patch.object(
                            fa.local_correct, "evaluate_structural_gate",
                            return_value=structural), \
                        patch.object(fa, "_vision", return_value=reply()), \
                        patch.object(fa, "projection_check", return_value=dict(
                            samples=1, after=.9, after_lift=.6,
                            aspect_changed=False)), \
                        patch.object(fa, "_blocking",
                                     return_value=("pass", [], dict())):
                    audit = fa.audit_shot(
                        folder, "digest", shot, "/tmp/projection",
                        image=folder/image_name, label="local-corrected")
                target = next(row for row in audit["result"]["components"]
                              if row["component_id"] == "F-1")
                self.assertEqual(
                    audit["gate"]["deterministic_structural_check"],
                    structural_pass)
                self.assertEqual(audit["decision"],
                                 "pass" if structural_pass else "review")
                self.assertEqual(target["status"],
                                 "matched" if structural_pass else "unknown")
                self.assertEqual(audit["structural_check"], structural)
                self.assertFalse(
                    (folder/(shot+"-local-corrected-resolved-accepted.json")).exists())


if __name__ == "__main__":
    unittest.main()
