from copy import deepcopy
import json
import tempfile
import unittest
from pathlib import Path

import finish_capture as capture
from harness import digest, write


def plan_item(kind="door"):
    return dict(
        component_id="C-1",
        kind=kind,
        capture_request=dict(
            type="additional_whitebox_shot",
            framing=dict(
                directions=["left", "bottom"] if kind == "door" else ["right"],
                target_fraction_current=.0057 if kind == "door" else .0013,
                target_fraction_goal=.02,
            ),
        ),
    )


def result(kind="door"):
    if kind == "door":
        return dict(
            component_id="C-1",
            camera=dict(
                Eye=[9.507507163323782, 5.822808022922636, 1.1],
                Look=[9.250039704388152, 4.856521053337912, 1.047059989030592],
                FOV=96, OrthoWidth=0),
            original_camera=dict(
                Eye=[8.918166189111748, 5.822808022922636, 1.4],
                Look=[9.626261522650186, 5.116691178044192, 1.0360297657337976],
                FOV=96, OrthoWidth=0),
            selected=dict(
                standing=True, within_lens_and_angle=True,
                target=dict(id="C-1", pixels=61894, fraction=.0895, unoccluded=1.0,
                            box=[16.8, 0, 28.3, 100], touches_frame=["top", "bottom"]),
                discriminators=[
                    dict(id="P-1", fraction=.042, unoccluded=.72, visible=True),
                    dict(id="D-2", fraction=.049, unoccluded=1.0, visible=True),
                ],
            ),
            whitebox=dict(file="whitebox.png", sha256="a" * 64),
            masks=[],
        )
    return dict(
        component_id="C-1",
        camera=dict(Eye=[8.9, 5.8, 1.16], Look=[9.9, 5.7, .8], FOV=96, OrthoWidth=0),
        original_camera=dict(Eye=[8.9, 5.0, 1.16], Look=[9.9, 4.9, .8], FOV=96, OrthoWidth=0),
        selected=dict(
            standing=True, within_lens_and_angle=True,
            target=dict(id="C-1", pixels=27230, fraction=.0393, unoccluded=1.0,
                        box=[64.8, 34, 91, 58.7], touches_frame=[]),
            discriminators=[dict(id="B-1", fraction=.14, unoccluded=1.0, visible=True)],
        ),
        whitebox=dict(file="whitebox.png", sha256="b" * 64),
        masks=[],
    )


class FinishCapture(unittest.TestCase):
    def test_door_capture_accepts_size_gain_and_resolved_bad_edge(self):
        review = capture.review_capture(plan_item("door"), result("door"))
        self.assertEqual(review["status"], "geometry_evidence_ready")
        self.assertTrue(review["sufficient"])
        checks = {row["name"]: row for row in review["checks"]}
        self.assertTrue(checks["target_size"]["pass"])
        self.assertTrue(checks["bad_edge_improvement"]["pass"])
        self.assertEqual(checks["bad_edge_improvement"]["resolved"], ["left"])
        self.assertEqual(review["original_effect_evidence"]["status"], "unchanged_unknown")
        self.assertEqual(review["execution"]["effect_imagegen_calls"], 0)

    def test_partial_directional_gain_is_reported_without_claiming_safe_area(self):
        item = plan_item("door")
        item["capture_request"]["framing"]["require_unclipped"] = True
        review = capture.review_capture(item, result("door"))
        self.assertTrue(review["sufficient"])
        self.assertFalse(review["framing"]["safe_area_met"])
        self.assertEqual(review["framing"]["residual_touches"], ["top", "bottom"])
        self.assertEqual(review["framing"]["policy"], "directional_gain_and_visible_boundaries")
        self.assertIn("不视为完全重构图通过", review["framing"]["note"])

    def test_cabinet_capture_removes_original_right_edge(self):
        review = capture.review_capture(plan_item("cabinet"), result("cabinet"))
        self.assertEqual(review["status"], "geometry_evidence_ready")
        checks = {row["name"]: row for row in review["checks"]}
        self.assertEqual(checks["bad_edge_improvement"]["resolved"], ["right"])

    def test_missing_discriminator_or_occluded_target_needs_replan(self):
        data = deepcopy(result("cabinet"))
        data["selected"]["target"]["unoccluded"] = .4
        data["selected"]["discriminators"][0].update(fraction=.001, visible=False)
        review = capture.review_capture(plan_item("cabinet"), data)
        self.assertEqual(review["status"], "needs_replan")
        self.assertFalse(review["sufficient"])
        self.assertFalse(any(row["name"] == "discriminators" and row["pass"] for row in review["checks"]))
        self.assertEqual(review["original_effect_evidence"]["status"], "unchanged_unknown")

    def test_without_bad_edges_requires_substantial_size_improvement(self):
        item = plan_item("cabinet")
        item["capture_request"]["framing"]["directions"] = []
        item["capture_request"]["framing"]["target_fraction_current"] = .015
        item["capture_request"]["framing"]["minimum_frame_scale"] = 1.5
        data = result("cabinet")
        data["selected"]["target"]["fraction"] = .021
        review = capture.review_capture(item, data)
        checks = {row["name"]: row for row in review["checks"]}
        self.assertFalse(checks["bad_edge_improvement"]["pass"])
        self.assertEqual(review["status"], "needs_replan")

    def test_original_camera_is_not_accepted_as_supplementary_solution(self):
        data = result("cabinet")
        data["camera"] = deepcopy(data["original_camera"])
        review = capture.review_capture(plan_item("cabinet"), data)
        checks = {row["name"]: row for row in review["checks"]}
        self.assertFalse(checks["camera_changed"]["pass"])
        self.assertEqual(review["status"], "needs_replan")

    def test_cross_room_subject_keeps_original_standing_room_and_physical_indices(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            report = dict(floors=[dict(
                id="F1", rooms=["R1", "R2"], obj="F1-floor.obj", scale=.01,
                components=[dict(id="C-1", index=84), dict(id="B-1", index=61)])])
            write(root/"report.json", report)
            (root/"F1-floor.obj").write_bytes(b"obj")
            camera = dict(Eye=[8.9, 5.0, 1.16], Look=[9.9, 4.9, .8], FOV=96)
            contract = dict(shot="R2-V1-J1", room="R2", camera=camera)
            item = dict(
                component_id="C-1",
                capture_request=dict(
                    type="additional_whitebox_shot",
                    subject_ids=["C-1"],
                    discriminator_ids=["B-1"],
                    framing=dict(directions=["right"], target_fraction_current=.0013,
                                 target_fraction_goal=.02),
                    planner_inputs=dict(room="R2", camera=camera, target_ids=["C-1"]),
                ))
            batch = dict(review_sha256=digest(root/"report.json"))
            request = capture.build_capture_request(
                item, contract, batch, root/"report.json", root/"F1-floor.obj")
            self.assertEqual(request["original_room"], "R2")
            self.assertEqual(request["standing_rooms"], ["R2"])
            self.assertEqual(request["target"], dict(id="C-1", index=84))
            self.assertEqual(request["discriminators"], [dict(id="B-1", index=61)])
            self.assertEqual(request["floor"], "F1")

    def test_already_large_target_can_request_same_area_with_new_evidence(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            write(root/"report.json", dict(floors=[dict(
                id="F1", rooms=["R1"], obj="F1-floor.obj", scale=.01,
                components=[dict(id="C-1", index=84)])]))
            (root/"F1-floor.obj").write_bytes(b"obj")
            camera = dict(Eye=[8.9, 5.0, 1.16], Look=[9.9, 4.9, .8], FOV=96)
            contract = dict(shot="R1", room="R1", camera=camera)
            item = dict(
                component_id="C-1",
                capture_request=dict(
                    type="additional_whitebox_shot", subject_ids=["C-1"],
                    discriminator_ids=[],
                    framing=dict(directions=[], target_fraction_current=.08,
                                 target_fraction_goal=.08, minimum_frame_scale=1.0),
                    planner_inputs=dict(room="R1", camera=camera, target_ids=["C-1"])))
            request = capture.build_capture_request(
                item, contract, dict(review_sha256=digest(root/"report.json")),
                root/"report.json", root/"F1-floor.obj")
            self.assertEqual(request["minimum_frame_scale"], 1.0)

    def test_zero_initial_area_review_is_finite_and_uses_goal(self):
        item = plan_item("cabinet")
        item["capture_request"]["framing"].update(
            directions=[], target_fraction_current=0, target_fraction_goal=.02,
            minimum_frame_scale=1.0)
        data = result("cabinet")
        data["selected"]["target"]["fraction"] = .03
        review = capture.review_capture(item, data)
        checks = {row["name"]: row for row in review["checks"]}
        self.assertTrue(checks["bad_edge_improvement"]["pass"])
        self.assertIsNone(checks["bad_edge_improvement"]["linear_scale"])
        json.dumps(review, allow_nan=False)

    def test_capture_artifacts_are_hash_and_size_checked(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            raw = (b"\x89PNG\r\n\x1a\n" + b"\x00\x00\x00\rIHDR" +
                   (960).to_bytes(4, "big") + (720).to_bytes(4, "big"))
            (out/"whitebox.png").write_bytes(raw)
            (out/"evidence.png").write_bytes(raw)
            (out/"masks").mkdir()
            for name in ("C-1", "B-1"):
                (out/"masks"/(name+".png")).write_bytes(raw)
            item = plan_item("cabinet")
            item["capture_request"]["discriminator_ids"] = ["B-1"]
            camera = result("cabinet")["camera"]
            original = result("cabinet")["original_camera"]
            request_raw = json.dumps(dict(
                id="test", floor="F1", report_sha256="a" * 64, obj_sha256="b" * 64,
                original_room="R2", original_camera=original,
                standing_rooms=["R2"],
                target=dict(id="C-1", index=10),
                discriminators=[dict(id="B-1", index=11)],
            ), separators=(",", ":")).encode()
            capture_result = dict(
                version="whitebox-capture-v1", id="test", component_id="C-1",
                floor="F1", report_sha256="a" * 64, obj_sha256="b" * 64,
                original_room="R2", original_camera=original,
                request_sha256=digest_bytes(request_raw), effect_imagegen_calls=0,
                viewing_room="R2", camera=camera,
                selected=dict(
                    viewing_room="R2", camera=camera,
                    target=dict(id="C-1", index=10),
                    discriminators=[dict(id="B-1", index=11)],
                ),
                whitebox=dict(file="whitebox.png", sha256=digest_bytes(raw)),
                evidence=dict(file="evidence.png", sha256=digest_bytes(raw)),
                masks=[dict(id="C-1", file="masks/C-1.png", sha256=digest_bytes(raw)),
                       dict(id="B-1", file="masks/B-1.png", sha256=digest_bytes(raw))],
            )
            capture.validate_capture(capture_result, item, request_raw, out)
            (out/"evidence.png").write_bytes(raw+b"changed")
            with self.assertRaises(ValueError):
                capture.validate_capture(capture_result, item, request_raw, out)


def digest_bytes(raw):
    import hashlib
    return hashlib.sha256(raw).hexdigest()


if __name__ == "__main__":
    unittest.main()
