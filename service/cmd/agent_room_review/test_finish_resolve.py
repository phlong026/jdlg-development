import copy
import unittest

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


if __name__ == "__main__":
    unittest.main()
