import unittest

import finish_audit as audit
import finish_control as control
import finish_followup as followup
import finish_resolve as resolve
from test_finish_audit import contract, reply


METRICS = dict(after=.92, after_lift=.65, aspect_changed=False)


def raw_surface(parts, clipped=False):
    return dict(parts=parts, neighbors={"wall": 11}, near_clipped=clipped,
                in_frame=.24 if clipped else 1.)


def make_contract(kind, parts, near=False, required=False):
    item = dict(id="C", index=7, kind=kind, rooms=["next"], back="d")
    design = dict(all_components=[item, dict(id="wall", index=9, kind="wall", rooms=["A"])],
                  components={}, wet=False, bedroom=False,
                  floor_finish="floor_common_oak", floor_description="地板")
    row = dict(id="A", label="空间")
    shot = dict(camera={}, quality=dict(targets=[dict(index=7)] if required else []))
    obs = dict(id="C", index=7, kind=kind, fraction=.004, pixels=sum(parts.values()),
               box=[0, 82, 6, 100], surface=raw_surface(parts, near))
    return control._build_contract(row, shot, dict(visible=[obs], boundaries=[]), design, "a", 1)


class SurfaceTests(unittest.TestCase):
    def test_single_jamb_never_certifies_a_count_even_when_the_model_counts_it(self):
        c, r = contract(), reply()
        c["components"].extend(make_contract("door", {"jamb_a": 92})["components"])
        c["counts"].update(door=1)
        c["identifiable_counts"] = dict(c["counts"], door=0)
        r["opening_counts"][1].update(expected=1, observed=1)
        r["components"].append(dict(component_id="C", kind="door", status="matched",
                                    visible="yes", finish="", evidence="单侧"))
        result = audit._validate_reply(r, c)
        for checked in (result, resolve._apply(c, result, {})):
            decision, _, gate = audit._blocking(c, checked, METRICS)
            self.assertEqual(decision, "review")
            self.assertEqual(gate["limited_openings"], ["C"])
            self.assertTrue(gate["view_compatible"])
            plan = followup.build_plan(dict(id="s"), c, dict(shot="s", decision=decision, result=checked))
            self.assertEqual(plan["summary"]["capture_requests"], 1)
            self.assertIsNone(plan["items"][0]["redraw_option"])
        result["components"][-1].update(visible="unknown", status="unknown")
        self.assertEqual(audit._blocking(c, result, METRICS)[0], "review")
        result["opening_counts"][1].update(observed=2, status="conflict")
        self.assertEqual(audit._blocking(c, result, METRICS)[0], "correct")

    def test_preview_blocks_when_subject_reprojection_or_surface_fails(self):
        from finish_surface import reprojected
        scene = [dict(index=11,pixels=649,scope="identifiable")]
        self.assertTrue(reprojected(dict(index=11,pixels=650),scene))
        self.assertFalse(reprojected(dict(index=11,pixels=652),scene))
        self.assertFalse(reprojected(dict(index=11,pixels=650),[dict(scene[0],scope="fragment")]))

    def test_cross_view_only_borrows_an_owners_connected_room(self):
        import finish_capture
        floor = dict(links=[dict(kind="door",passage=True,rooms=["a","b"]),
                            dict(kind="virtual",passage=False,rooms=["a","c"]),
                            dict(kind="window",passage=True,rooms=["a","d"]),
                            dict(kind="door",passage=True,rooms=["a","e"])])
        self.assertEqual(finish_capture.capture_rooms(floor, "a", ["b","c","d"]),["a","b"])

    def test_blank_openings_and_only_fragments_do_not_invent_a_count(self):
        c, r = contract(), reply()
        r["opening_counts"][1].update(status="unknown", observed=-1)
        self.assertEqual(resolve._apply(c, r, {})["opening_counts"][1]["status"], "unknown")
        from test_finish_resolve import contract as original, base_result, focused
        d = original()
        d["components"][0]["scope"] = "fragment"
        fixed = resolve._apply(d, base_result(), {"D-1": focused()})
        self.assertEqual(fixed["opening_counts"][1]["status"], "unknown")
        self.assertEqual(next(x for x in resolve._count_rows(d, fixed) if x["kind"] == "door")["confirmed"], 1)
        with self.assertRaises(ValueError):
            resolve._validate_focused(focused(match="no"), dict(id="D-1"))

    def test_unobservable_or_conflicting_subject_never_verified(self):
        import finish_surface
        c, r = contract(), reply()
        c["components"][0].update(scope="unobservable", fraction=0, box=None)
        self.assertEqual(audit._blocking(c, r, METRICS)[0], "review")
        self.assertEqual(finish_surface.merge_views([("s",c,r)])["F-1"]["status"], "unknown")
        res = dict(shot="s", decision="review", result=r)
        self.assertEqual(followup.build_plan({"id":"s"},c,res)["summary"]["capture_requests"],1)
        r["violations"].append(dict(code="missing_component",component_id="F-1",evidence="无"))
        self.assertEqual(audit._blocking(contract(),r,METRICS)[2]["subjects"]["matched"],0)
        self.assertEqual(finish_surface.merge_views([("s",contract(),r)])["F-1"]["status"], "conflict")

    def test_failed_structure_cannot_clear_an_explicit_conflict(self):
        c, r = contract(), reply()
        r["components"][0].update(status="conflict",visible="no")
        audit.force_structural_unknown(c,r,"F-1",dict(reasons=["test"]))
        self.assertEqual(r["components"][0]["status"],"conflict")

    def test_supplement_must_reveal_the_requested_part(self):
        from test_finish_capture import plan_item, result
        import finish_capture
        item, data = plan_item(), result()
        item["capture_request"]["required_surface"] = "opening"
        target = data["selected"]["target"]
        target["surface"] = raw_surface({"jamb_a": target["pixels"]})
        self.assertFalse(finish_capture.review_capture(item, data)["sufficient"])
        target["surface"] = raw_surface({"jamb_a": target["pixels"] - 100, "header": 100})
        self.assertTrue(finish_capture.review_capture(item, data)["sufficient"])
        target["surface"]["near_clipped"] = True
        self.assertFalse(finish_capture.review_capture(item, data)["sufficient"])

    def test_merge_uses_physical_id_without_borrowing_another_views_result(self):
        from finish_surface import merge_views
        partial = make_contract("door", {"jamb_b": 120}, near=True)
        complete = make_contract("door", {"jamb_b": 80, "header": 60})
        r = dict(components=[dict(component_id="C", visible="yes", status="matched")])
        shots = [("v1",partial,r)]
        self.assertEqual(merge_views(shots)["C"]["status"], "unknown")
        shots.append(("v2",complete,r))
        item = merge_views(shots)["C"]
        self.assertEqual(item["fragments"], ["v1"])
        self.assertEqual(item["confirmed"], ["v2"])
        shots.append(("v3",complete,dict(components=[dict(component_id="C", visible="no", status="conflict")])))
        self.assertEqual(merge_views(shots)["C"]["status"], "conflict")

    def test_side_only_has_no_front_instruction_or_original_redraw(self):
        c = make_contract("cabinet", {"side": 125})
        it = c["components"][0]
        self.assertEqual(it["scope"], "fragment")
        self.assertEqual(it["rooms"], ["next"])
        self.assertNotIn("细窄分缝", control._contract_text(c))
        self.assertEqual(c["counts"]["cabinet"], 1)
        self.assertEqual(c["identifiable_counts"]["cabinet"], 0)
        data = dict(shot="test", decision="pass", result=dict(components=[
            dict(component_id="C", visible="unknown", status="unknown")]))
        plan = followup.build_plan(dict(id="test"), c, data)
        self.assertIsNone(plan["items"][0]["redraw_option"])
        self.assertEqual(plan["items"][0]["capture_request"]["discriminator_ids"], ["wall"])
        self.assertNotIn("optional_authorized_local_redraw", plan["items"][0]["recommended_sequence"])
        self.assertEqual(plan["items"][0]["capture_request"]["planner_inputs"]["context_ids"], ["wall"])

    def test_only_true_surface_contacts_count_even_when_boxes_overlap(self):
        c = make_contract("door", {"jamb_a": 175}, near=True)
        it = c["components"][0]
        c["components"].append(dict(id="decor", box=it["box"], kind="partition"))
        self.assertEqual([x["id"] for x in resolve._nearby(c, it)], ["wall"])
        self.assertEqual(it["scope"], "fragment")
        self.assertEqual(c["identifiable_counts"]["door"], 0)
        self.assertEqual(c["counts"]["door"], 1)
        self.assertEqual(make_contract("door", {"jamb_b": 91, "header": 97})
                         ["identifiable_counts"]["door"], 1)
        self.assertEqual(make_contract("cabinet", {"front": 43, "side": 95})
                         ["identifiable_counts"]["cabinet"], 1)

    def test_required_subject_cannot_be_hidden_by_low_unknown_ratio(self):
        c, r = contract(), reply()
        r["components"][0].update(status="unknown", visible="unknown")
        decision, _, gate = audit._blocking(c, r, METRICS)
        self.assertEqual(decision, "review")
        self.assertEqual(gate["subjects"]["unresolved"], ["F-1"])
        self.assertFalse(gate["subjects"]["pass"])

    def test_fragment_unknown_never_certifies_inventory_or_wipes_conflict(self):
        c, r = contract(), reply()
        d = make_contract("door", {"jamb_a": 62}, near=True)
        c["components"].extend(d["components"])
        c["counts"].update(door=1)
        c["identifiable_counts"] = dict(c["counts"], door=0)
        r["components"].append(dict(component_id="C", kind="door", status="unknown",
                                    visible="unknown", finish="", evidence="单侧"))
        r["opening_counts"][1].update(expected=1, observed=-1, status="unknown")
        decision, _, gate = audit._blocking(c, r, METRICS)
        self.assertTrue(gate["subjects"]["pass"])
        self.assertTrue(gate["view_compatible"])
        self.assertFalse(gate["full_evidence"])
        self.assertEqual(decision, "review")
        r["opening_counts"][1].update(observed=2, status="conflict")
        decision, _, gate = audit._blocking(c, r, METRICS)
        self.assertEqual(decision, "correct")
        self.assertFalse(gate["view_compatible"])

    def test_count_cannot_certify_missing_or_contradictory_observation(self):
        c, r = contract(), reply()
        c["components"].extend(make_contract("door", {"jamb_a": 42, "jamb_b": 45})["components"])
        c["counts"].update(door=1)
        r["opening_counts"][1].update(observed=1, status="matched")
        r = audit._validate_reply(r, c)
        self.assertEqual(audit._blocking(c, r, METRICS)[0], "review")
        r["components"][2]["status"] = "conflict"
        r["components"][2]["visible"] = "no"
        r = resolve._apply(c, r, {"C": dict(present="confirmed", evidence="木纹", extent="cropped")})
        self.assertEqual(r["components"][2]["status"], "conflict")

    def test_irrelevant_and_conflicting_evidence_do_not_count_as_full_confirmation(self):
        c = make_contract("door", {"jamb_b": 62}, near=True, required=True)
        self.assertTrue(c["components"][0]["required"])
        self.assertEqual(c["components"][0]["scope"], "fragment")
        r = dict(components=[dict(component_id="C", kind="door", visible="yes", status="matched")],
                 violations=[], virtual_openings=[], opening_counts=[])
        self.assertEqual(audit._blocking(c, r, METRICS)[0], "review")
        self.assertEqual(control._clean_components([dict(id="A",back="c")])[0]["back"], "c")
