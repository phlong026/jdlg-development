import copy
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from harness import digest, write
import finish_audit as fa
import finish_resolve as fr


def contract():
    return dict(
        room="R", label="空间", shot="S", style="浅橡木", camera={}, required_ids=[],
        components=[
            dict(id="D-1", kind="door", category="doorway", finish_id="door_oak", finish="木门框",
                 fraction=.0057, box=[0, 82, 6.5, 100], partial=True, touches_frame=True,
                 occluded_fraction=0),
            dict(id="D-2", kind="door", category="doorway", finish_id="door_oak", finish="木门框",
                 fraction=.038, box=[0, 0, 45, 100], partial=True, touches_frame=True,
                 occluded_fraction=0),
            dict(id="W-1", kind="window", category="exterior_window", finish_id="window_champagne",
                 finish="金属窗", fraction=.08, box=[10, 0, 34, 43], partial=True, touches_frame=True,
                 occluded_fraction=0),
            dict(id="F-1", kind="cabinet", category="built_in", finish_id="cabinet_oak",
                 finish="橡木柜", fraction=.0013, box=[97, 50, 100, 60], partial=True, touches_frame=True,
                 occluded_fraction=0),
        ],
        boundaries=[],
        counts=dict(window=1, door=2, cabinet=1),
        finish_ledger={}, floor_finish="floor_common_oak", floor_description="木地板",
        consistency=dict(shared_component_ids=[], shared_kinds=[]),
    )


def base_result():
    return dict(
        opening_counts=[
            dict(kind="window", expected=1, observed=1, status="matched", evidence="外窗吻合"),
            dict(kind="door", expected=2, observed=-1, status="unknown", evidence="近景门框裁切"),
        ],
        virtual_openings=[],
        components=[
            dict(component_id="D-1", kind="door", visible="unknown", status="unknown",
                 finish="未知", evidence="仅见少量木饰面"),
            dict(component_id="D-2", kind="door", visible="yes", status="matched",
                 finish="木门框", evidence="可见开放门洞"),
            dict(component_id="W-1", kind="window", visible="yes", status="matched",
                 finish="金属窗", evidence="窗框可见"),
            dict(component_id="F-1", kind="cabinet", visible="unknown", status="unknown",
                 finish="未知", evidence="右边缘极小面积"),
        ],
        violations=[], summary="待核",
    )


def focused(present="confirmed", extent="cropped", match="yes"):
    return dict(component_id="D-1", present=present, fragment_match=match, extent=extent,
                evidence="洋红框内木门框下段与白模延伸方向一致", region=[0, 60, 40, 100])


class FinishResolve(unittest.TestCase):
    def test_targets_only_unresolved_projected_components(self):
        rows = fr._targets(contract(), base_result())
        self.assertEqual([row["id"] for row in rows], ["D-1", "F-1"])
        self.assertIn("frame_clipped", rows[0]["reasons"])
        self.assertIn("tiny_visible_fragment", rows[0]["reasons"])

    def test_matched_tiny_cropped_opening_is_rechecked_by_geometry_risk(self):
        c = contract()
        base = base_result()
        next(x for x in c["components"] if x["id"] == "D-2")["fraction"] = .009
        rows = fr._targets(c, base)
        target = next(row for row in rows if row["id"] == "D-2")
        self.assertIn("matched_tiny_cropped_opening_needs_geometry_check", target["reasons"])

    def test_matched_heavily_occluded_component_is_rechecked(self):
        c = contract()
        base = base_result()
        next(x for x in c["components"] if x["id"] == "F-1").update(occluded_fraction=.82)
        next(x for x in base["components"] if x["component_id"] == "F-1").update(visible="yes", status="matched")
        rows = fr._targets(c, base)
        target = next(row for row in rows if row["id"] == "F-1")
        self.assertIn("matched_heavy_occlusion_needs_geometry_check", target["reasons"])

    def test_confirmed_fragment_resolves_two_door_count(self):
        c = contract()
        result = fr._apply(c, base_result(), {"D-1": focused()})
        door = next(row for row in result["opening_counts"] if row["kind"] == "door")
        self.assertEqual((door["observed"], door["status"]), (2, "matched"))
        self.assertEqual(result["components"][0]["visible"], "yes")
        self.assertEqual(result["components"][0]["status"], "matched")
        counts = {row["kind"]: row for row in fr._count_rows(c, result)}
        self.assertEqual(counts["door"]["confirmed"], 2)
        self.assertEqual(counts["door"]["status"], "matched")
        decision, _, _ = fa._blocking(c, result, dict(after=.9, after_lift=.6, aspect_changed=False))
        self.assertEqual(decision, "pass")

    def test_unknown_fragment_keeps_review_and_does_not_invent_count(self):
        c = contract()
        result = fr._apply(c, base_result(), {"D-1": focused(present="unknown", extent="cropped", match="unknown")})
        door = next(row for row in result["opening_counts"] if row["kind"] == "door")
        self.assertEqual((door["observed"], door["status"]), (-1, "unknown"))
        decision, _, _ = fa._blocking(c, result, dict(after=.9, after_lift=.6, aspect_changed=False))
        self.assertEqual(decision, "review")

    def test_contradicted_fragment_becomes_conflict_and_explains_missing_unit(self):
        c = contract()
        result = fr._apply(c, base_result(), {"D-1": focused(present="contradicted", extent="cropped", match="no")})
        door = next(row for row in result["opening_counts"] if row["kind"] == "door")
        self.assertEqual((door["observed"], door["status"]), (1, "conflict"))
        decision, violations, _ = fa._blocking(c, result, dict(after=.9, after_lift=.6, aspect_changed=False))
        self.assertEqual(decision, "correct")
        self.assertTrue(any(row["blocking"] for row in violations))

    def test_existing_opening_conflict_is_not_downgraded(self):
        c = contract()
        result = fr._apply(c, base_result(), {"D-1": focused()})
        result["opening_counts"][0].update(observed=2, status="conflict")
        updated = fr._apply(c, result, {"D-1": focused()})
        self.assertEqual(updated["opening_counts"][0]["status"], "conflict")

    def test_focused_reply_must_answer_requested_component(self):
        with self.assertRaises(ValueError):
            fr._validate_focused(dict(focused(), component_id="OTHER"),
                                 dict(id="D-1"))

    def test_base_audit_uses_declared_local_corrected_image(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            shot = "S-V1-J1"
            name = shot+"-local-corrected.png"
            (folder/name).write_bytes(b"verified local image bytes")
            contract_sha, whitebox_sha = "a"*64, "b"*64
            write(folder/(shot+"-local-correction.json"), dict(
                version="local-supplemental-correction-v1", shot=shot,
                component_id="D-1", output_file=name,
                output_sha256=digest(folder/name),
                contract_sha256=contract_sha,
                source_whitebox_sha256=whitebox_sha))
            write(folder/(shot+"-local-corrected-audit.json"), dict(
                version="finish-audit-v1", shot=shot, label="local-corrected",
                contract_sha256=contract_sha, whitebox_sha256=whitebox_sha,
                image=name, image_sha256=digest(folder/name)))
            audit, image, base_name, scope = fr._base_audit(folder, shot)
            self.assertEqual(audit["image"], name)
            self.assertEqual(image, folder/name)
            self.assertEqual(base_name, shot+"-local-corrected-audit.json")
            self.assertEqual(scope, "local-corrected")

    def test_local_correction_audit_requires_dedicated_label_and_name(self):
        for problem in ("wrong_label", "plain_audit", "foreign_output"):
            with self.subTest(problem=problem), tempfile.TemporaryDirectory() as tmp:
                folder = Path(tmp)
                shot = "S-V1-J1"
                name = shot+"-local-corrected.png"
                (folder/name).write_bytes(b"verified local image bytes")
                contract_sha, whitebox_sha = "a"*64, "b"*64
                write(folder/(shot+"-local-correction.json"), dict(
                    version="local-supplemental-correction-v1", shot=shot,
                    component_id="D-1",
                    output_file="other.png" if problem == "foreign_output" else name,
                    output_sha256=digest(folder/name),
                    contract_sha256=contract_sha,
                    source_whitebox_sha256=whitebox_sha))
                audit = dict(
                    version="finish-audit-v1", shot=shot,
                    label="corrected" if problem == "wrong_label" else "initial",
                    contract_sha256=contract_sha, whitebox_sha256=whitebox_sha,
                    image=name, image_sha256=digest(folder/name))
                audit_name = (shot+"-audit.json" if problem == "plain_audit"
                              else shot+"-local-corrected-audit.json")
                write(folder/audit_name, audit)
                with self.assertRaises(ValueError):
                    fr._base_audit(folder, shot)

    def test_standard_audit_rejects_case_variant_local_corrected_image(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            shot = "S-V1-J1"
            image_name = shot+"-LOCAL-CORRECTED.png"
            (folder/image_name).write_bytes(b"case variant local image")
            write(folder/(shot+"-audit.json"), dict(
                version="finish-audit-v1", shot=shot, label="initial",
                image=image_name, image_sha256=digest(folder/image_name)))
            with self.assertRaises(ValueError):
                fr._base_audit(folder, shot)

    def test_local_review_uses_separate_records_and_accepts_only_confirmed_target(self):
        for confirmed in (False, True):
            with self.subTest(confirmed=confirmed), tempfile.TemporaryDirectory() as tmp:
                folder = Path(tmp)
                shot = "S-V1-J1"
                c = contract()
                (folder/"contracts").mkdir()
                write(folder/"contracts"/(shot+".json"), c)
                contract_sha = digest(folder/"contracts"/(shot+".json"))
                (folder/(shot+".png")).write_bytes(b"whitebox")
                whitebox_sha = digest(folder/(shot+".png"))
                row = dict(id=shot, contract_sha256=contract_sha, whitebox_sha256=whitebox_sha)
                output = shot+"-local-corrected.png"
                (folder/output).write_bytes(b"local image")
                write(folder/(shot+"-local-correction.json"), dict(
                    version="local-supplemental-correction-v2", shot=shot,
                    component_id="D-1", output_file=output,
                    output_sha256=digest(folder/output),
                    contract_sha256=contract_sha,
                    source_whitebox_sha256=whitebox_sha))
                result = base_result()
                if confirmed:
                    next(item for item in result["components"] if item["component_id"]=="D-1").update(
                        visible="yes", status="matched")
                write(folder/(shot+"-local-corrected-audit.json"), dict(
                    version="finish-audit-v1", shot=shot, label="local-corrected",
                    contract_sha256=contract_sha, whitebox_sha256=whitebox_sha,
                    image=output, image_sha256=digest(folder/output),
                    projection=dict(samples=1, after=.9, after_lift=.6, aspect_changed=False),
                    result=result, violations=[], gate=dict(blocking=0), decision="pass"))
                with patch.object(fr.fc, "jobs", return_value=[(row, {})]), \
                        patch.object(fr.subprocess, "run", return_value=type(
                            "Done", (), {"returncode": 0, "stdout": b"{}", "stderr": b""})()), \
                        patch.object(fr, "_focused_vision", return_value=focused(
                            present="confirmed" if confirmed else "unknown",
                            match="yes" if confirmed else "unknown")), \
                        patch.object(
                            fr.local_correct, "evaluate_structural_gate",
                            return_value={"version": "local-structural-check-v1",
                                          "pass": True, "reasons": []}), \
                        patch.object(fr.fa, "_blocking", return_value=("pass", [], dict())):
                    resolution = fr.resolve(
                        folder, "digest", shot, "/tmp/projection", crop_tool=Path(__file__))
                self.assertEqual(resolution["review_scope"], "local-corrected")
                self.assertTrue((folder/(shot+"-local-corrected-resolved-audit.json")).is_file())
                self.assertTrue((folder/(shot+"-local-corrected-followup-plan.json")).is_file())
                self.assertFalse((folder/(shot+"-resolved-audit.json")).exists())
                self.assertEqual(
                    (folder/(shot+"-local-corrected-resolved-accepted.json")).is_file(), confirmed)

    def test_failed_deterministic_gate_vetoes_confirmed_local_focus(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            shot = "S-V1-J1"
            c = contract()
            (folder/"contracts").mkdir()
            write(folder/"contracts"/(shot+".json"), c)
            contract_sha = digest(folder/"contracts"/(shot+".json"))
            (folder/(shot+".png")).write_bytes(b"whitebox")
            whitebox_sha = digest(folder/(shot+".png"))
            row = dict(id=shot, contract_sha256=contract_sha,
                       whitebox_sha256=whitebox_sha)
            output = shot+"-local-corrected.png"
            (folder/output).write_bytes(b"local image")
            write(folder/(shot+"-local-correction.json"), dict(
                version="local-supplemental-correction-v2", shot=shot,
                component_id="D-1", output_file=output,
                output_sha256=digest(folder/output),
                contract_sha256=contract_sha,
                source_whitebox_sha256=whitebox_sha))
            write(folder/(shot+"-local-corrected-audit.json"), dict(
                version="finish-audit-v1", shot=shot, label="local-corrected",
                contract_sha256=contract_sha, whitebox_sha256=whitebox_sha,
                image=output, image_sha256=digest(folder/output),
                projection=dict(samples=1, after=.9, after_lift=.6,
                                aspect_changed=False),
                result=base_result(), violations=[], gate=dict(blocking=0),
                decision="review"))
            failed_gate = dict(
                version="local-structural-check-v1",
                **{"pass": False},
                reasons=["new_structural_edge_support"])
            with patch.object(fr.fc, "jobs", return_value=[(row, {})]), \
                    patch.object(fr.subprocess, "run", return_value=type(
                        "Done", (), {"returncode": 0, "stdout": b"{}",
                                     "stderr": b""})()), \
                    patch.object(fr, "_focused_vision", return_value=focused()), \
                    patch.object(
                        fr.local_correct, "evaluate_structural_gate",
                        return_value=failed_gate), \
                    patch.object(fr.fa, "_blocking",
                                 return_value=("pass", [], dict())):
                resolution = fr.resolve(
                    folder, "digest", shot, "/tmp/projection",
                    crop_tool=Path(__file__))
            target = next(row for row in resolution["result"]["components"]
                          if row["component_id"] == "D-1")
            self.assertEqual((target["visible"], target["status"]),
                             ("unknown", "unknown"))
            self.assertFalse(resolution["gate"]["deterministic_structural_check"])
            self.assertEqual(resolution["decision"], "review")
            self.assertFalse(
                (folder/(shot+"-local-corrected-resolved-accepted.json")).is_file())


if __name__ == "__main__":
    unittest.main()
