import copy
import unittest
from unittest.mock import patch

import survey_model as sm


class SurveyModelTests(unittest.TestCase):
    def setUp(self):
        self.floor = dict(id="D3P6", page="D3P6.png", size=[600, 400], rooms=["a"], scale=.01,
                          components=[dict(id="edge", index=0, kind="unknown", rooms=["a"],
                                           a=[40, 40], b=[200, 40])])
        self.row = dict(id="a", page="D3P6.png", label="休息室", size=[600, 400], scale=.01,
                        polygon=[[40, 40], [200, 40], [200, 300], [40, 300]],
                        cuts=[["unknown", 40, 40, 200, 40]], furniture=[["table", 70, 140, 170, 240, "m"]],
                        construction=dict(edits=[]), repairs=[])
        self.observation = dict(id="a", plan_id="D3P6", page_sha256="s", camera=dict(
            polygon=self.row["polygon"], blockers=[[[100, 41], [100, 70]]]))
        self.item = dict(kind="envelope", id="edge", floor="D3P6", rooms=["a"], components=["edge"],
                         segments=[dict(id="edge", a=[40, 40], b=[200, 40])], requires_recheck=True,
                         structure=dict(kind="wall", material="opaque", height_mm=2700,
                                        thickness_mm=160, openings=[]))

    def test_uses_bound_facts_not_cached_placement(self):
        self.row["adjusted_polygon"] = [[700, 100]]
        space = sm._space(self.floor, self.row, self.observation, "s")
        plan = space["plan"]
        self.assertEqual(plan["outline"], self.row["polygon"])
        self.assertEqual(plan["blockers"], self.observation["camera"]["blockers"])
        self.assertEqual(plan["furniture"][0], dict(kind="table", a=[70, 140], b=[170, 240], back="m"))
        with self.assertRaises(ValueError):
            sm._space(self.floor, self.row, self.observation, "other")
        with self.assertRaises(ValueError):
            sm._space(self.floor, dict(self.row, scale=.02), self.observation, "s")
        with self.assertRaises(ValueError):
            sm._space(self.floor, dict(self.row, cuts=[["door", 12, 14, 600, 23]]), self.observation, "s")

    def test_unpaired_landing_observations_fail_closed(self):
        with self.assertRaises(ValueError):
            sm._landings(dict(supplements={"common": "s"}), [], {}, None)

    def test_unbound_components_not_accepted_as_measurements(self):
        for change in (dict(floor="D3P7"), dict(rooms=["b"]), dict(requires_recheck=False),
                       dict(segments=[dict(id="edge", a=[41, 40], b=[200, 40])])):
            with self.assertRaises(ValueError):
                sm._supplement(copy.deepcopy(self.floor), b"", [dict(self.item, **change)])
        with self.assertRaises(ValueError):
            sm._supplement(copy.deepcopy(self.floor), b"", [self.item, self.item])

    def test_known_opaque_wall_becomes_a_real_obstacle(self):
        original = b"g floor_4\nv 1 0 0\nv 0 0 0\nv 0 1 0\nf 1 2 3\n"
        changed, status = sm._supplement(self.floor, original, [self.item])
        self.assertEqual(status["applied"], ["edge"])
        self.assertIn(b"g wall_5", changed)
        self.assertIn(b"2.700000", changed)
        self.assertIn(b"-0.240000", changed)
        self.assertEqual(changed.count(b"\nf "), 13)
        self.assertEqual(self.floor["components"][0]["depth_m"], .16)

    def test_no_guess_for_glass_or_unverified_corner(self):
        for facts in (dict(material="glass"), dict(corner_post_mm=100)):
            item = dict(self.item, structure=dict(self.item["structure"], **facts))
            raw, status = sm._supplement(self.floor, b"same", [item])
            self.assertEqual(raw, b"same")
            self.assertEqual(self.floor["components"][0]["kind"], "unknown")
            self.assertEqual(status["applied"], [])
            self.assertTrue(status["held"])

    def test_tampered_mesh_cannot_be_used_for_a_new_camera(self):
        with patch.object(sm, "_call") as call:
            with self.assertRaises(ValueError):
                sm.measure(self.floor, dict(source_sha256="changed"), b"other", "a", [3], {}, None)
            call.assert_not_called()

    def test_gap_replaces_only_the_original_divider(self):
        part = self.floor["components"][0]
        part.update(kind="partition", index=2)
        item = dict(self.item, kind="partition", structure=dict(
            self.item["structure"], kind="partition",
            openings=[dict(kind="gap", start_mm=300, width_mm=900, sill_mm=0, head_mm=2300)]))
        original = (b"g floor_1\nv 1 0 0\nv 0 0 0\nv 0 1 0\nf 1 2 3\n"
                    b"g partition_2\nv 100 0 0\nv 101 0 0\nv 101 1 0\nf 4 5 6\n"
                    b"g table_3\nv 2 4 0\nv 2 3 0\nv 2 3 1\nf 7 8 9\n")
        changed, status = sm._supplement(self.floor, original, [item])
        self.assertEqual(status["applied"], ["edge"])
        self.assertEqual(changed.count(b"g partition_2"), 1)
        self.assertEqual(changed.count(b"\nf "), 38)
        self.assertNotIn(b"v 100 ", changed)
        self.assertIn(b"2.300000", changed)
        vertices = [s for s in changed.splitlines() if s.startswith(b"v ")]
        table = changed.partition(b"g table_3\n")[2].partition(b"\ng ")[0]
        face = next(s for s in table.splitlines() if s.startswith(b"f "))
        self.assertEqual([vertices[int(i)-1] for i in face.split()[1:]], [b"v 2 4 0", b"v 2 3 0", b"v 2 3 1"])

    def test_no_prior_view_or_decision_is_needed_to_assemble_a_new_space(self):
        del self.row["repairs"], self.row["construction"]
        del self.floor["components"]
        response = dict(floor=dict(rooms=["a"], cells=[], components=[], owners=[]), obj="", decisions=[])
        with patch.object(sm, "_call", return_value=response) as call, patch.object(sm.floorbox, "check_export"):
            sm._assemble(self.floor, {"a": self.row}, {"a": self.observation}, "s", {}, "tool")
            self.assertEqual(call.call_args.args[2]["changes"], [])

    def test_supplement_cannot_seal_a_measured_doorway(self):
        self.floor["components"].append(dict(id="door", kind="door", rooms=["b"], index=3,
                                            a=[160, 30], b=[70, 30], depth_m=.10))
        raw, status = sm._supplement(self.floor, b"same", [self.item])
        self.assertEqual(raw, b"same")
        self.assertEqual(status["applied"], [])
        self.assertEqual(status["held"][0]["reason"], "opening_conflict")

    def test_unmodeled_diagonal_does_not_become_an_axis_aligned_wall(self):
        part = self.floor["components"][0]
        for kind in ("partition", "unknown"):
            p = dict(part, kind=kind, a=[100, 100], b=[300, 300], index=2 if kind == "partition" else 0)
            floor = dict(self.floor, components=[p])
            original = copy.deepcopy(floor)
            item = dict(self.item, kind="partition" if p["index"] else "envelope",
                        segments=[dict(id="edge", a=p["a"], b=p["b"])],
                        structure=dict(self.item["structure"], kind="partition" if p["index"] else "wall", thickness_mm=100))
            mesh = b"g partition_2\nv 1 -1 0\nv 3 -3 0\nv 3 -3 2\nf 1 2 3\n"
            result, status = sm._supplement(floor, mesh, [item])
            self.assertEqual(result, mesh)
            self.assertEqual(status["applied"], [])
            self.assertTrue(status["held"])
            self.assertEqual(floor, original)

    def test_proposed_wall_must_preserve_virtual_passage_room_and_side_clearance(self):
        part = dict(self.floor["components"][0], a=[130, 180], b=[130, 20])
        other = dict(id="adjacent", kind="virtual", rooms=["b"], index=0, a=[115, 20], b=[115, 180])
        item = dict(self.item, segments=[dict(id=part["id"], a=part["a"], b=part["b"])],
                    structure=dict(self.item["structure"], thickness_mm=1000))
        cell = dict(rooms=[1], fitted=[], polygon=[[10, 20], [115, 20], [115, 180], [10, 180]])
        for extra in (dict(components=[part, other]),
                      dict(cells=[cell], owners=[1]),
                      dict(landing=[cell["polygon"]]),
                      dict(components=[part, dict(other, a=[35, 80], b=[100, 80])]),
                      dict(components=[part, dict(other, kind="column", a=[90, 110], b=[97, 133],
                                                  index=3, back="m")])):
            floor = dict(self.floor, rooms=["a", "b"], components=[part])
            floor.update(extra)
            original = copy.deepcopy(floor)
            raw, status = sm._supplement(floor, b"same", [item])
            self.assertEqual(raw, b"same")
            self.assertEqual(status["applied"], [])
            self.assertTrue(status["held"])
            self.assertEqual(floor, original)
        good = dict(item, structure=dict(item["structure"], thickness_mm=110))
        floor = dict(self.floor, rooms=["a", "b"], components=[part, other], cells=[cell], owners=[1])
        _, status = sm._supplement(floor, b"same", [good])
        self.assertEqual(status["applied"], ["edge"])

    def test_cannot_exchange_outer_wall_and_internal_partition(self):
        for task,role,kind in (("envelope","unknown","partition"),("partition","partition","wall")):
            p = dict(self.floor["components"][0],kind=role,index=int(role=="partition"))
            floor = dict(self.floor,components=[p])
            item = dict(self.item,kind=task,structure=dict(self.item["structure"],kind=kind))
            data,state = sm._supplement(floor, b"same", [item])
            self.assertEqual(state["applied"],[])
            self.assertTrue(state["held"])
            self.assertEqual(data,b"same")

    def test_square_partition_footprint_has_no_verified_long_axis(self):
        part = dict(kind="partition", a=[100,100], b=[110,110], index=2, back="m")
        self.assertIsNone(sm._solid(part,dict(self.item["structure"],kind="partition",thickness_mm=100),.01))
