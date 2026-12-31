import unittest
from copy import deepcopy
from PIL import Image, ImageDraw

import finish_studio
import scene_layout as layout


class SceneLayoutTests(unittest.TestCase):
    def setUp(self):
        self.plan = Image.new("L", (260, 260), 255)
        self.pen = ImageDraw.Draw(self.plan)
        self.parts = [dict(id="S", index=4, kind="partition", rooms=["r"], a=[126, 25], b=[126, 185])]
        for y in [25, 105]:
            self.pen.rectangle((46, y, 126, y+80), outline=0)
            self.pen.line((46, y, 126, y+80), fill=225)
            self.pen.line((46, y+80, 126, y), fill=210)
            self.parts.append(dict(id=str(y), index=y, kind="fridge", a=[46, y], b=[126, y+80],
                                   back="d", rooms=["r"]))
        self.floor = dict(id="floor", components=self.parts, scale=.01)
        self.hits = finish_studio.screen_conflicts([self.floor])
        for h in self.hits:
            h["projections"] = [dict(shot="alpha", front_before=0, front_without_blocker=4300)]

    def decide(self):
        return layout.classify_screens(self.floor, self.hits, self.plan)

    def test_correct_only_redundant_sight_line_with_independent_drawing_and_projection(self):
        before = deepcopy(self.floor)
        decision, = self.decide()
        self.assertEqual(decision["action"], "panel_edge")
        self.assertEqual(decision["fixtures"], ["25", "105"])
        self.assertEqual(before, self.floor)
        self.pen.line((130, 25, 130, 185), fill=0)
        self.assertEqual(self.decide()[0]["action"], "review")

    def test_missing_cross_or_insufficient_projection_cannot_replace_a_partition(self):
        self.hits[0]["projections"][0]["front_without_blocker"] = 1
        self.assertEqual(self.decide()[0]["action"], "review")
        self.hits[0]["projections"][0]["front_without_blocker"] = 1400
        self.pen.rectangle((48, 27, 124, 103), fill=255)
        self.assertEqual(self.decide()[0]["action"], "review")

    def test_partial_cover_nonowners_and_real_wall_are_not_removed(self):
        self.hits.pop()
        self.assertEqual(self.decide()[0]["action"], "review")
        self.setUp()
        self.parts[1]["rooms"] = ["other"]
        self.assertEqual(self.decide()[0]["action"], "review")
        self.setUp()
        self.parts.append(dict(kind="wall", id="w", a=[126, 88], b=[126, 162], index=99))
        self.assertEqual(self.decide()[0]["action"], "review")
        self.parts[0]["back"] = "d"
        self.assertEqual(self.decide()[0]["action"], "review")

    def test_parallel_stroke_on_one_panel_is_counterevidence(self):
        self.pen.line((131, 27, 131, 101), fill=0)
        self.assertFalse(self.decide()[0]["checks"]["single_line"])

    def test_crossing_or_extruded_walls_are_protected_but_end_contact_is_ok(self):
        wall = dict(kind="wall", id="w", a=[105, 75], b=[152, 75], depth_m=.12, index=54)
        self.parts.append(wall)
        self.assertFalse(self.decide()[0]["checks"]["no_structure"])
        wall.update(a=[106, 65], b=[106, 122], depth_m=.24)
        self.assertFalse(self.decide()[0]["checks"]["no_structure"])
        wall.update(a=[106, 185], b=[106, 222])
        self.assertTrue(self.decide()[0]["checks"]["no_structure"])

    def test_walls_and_openings_follow_the_directed_inside_face(self):
        seat = dict(id="c", kind="chair", index=2, a=[113, 60], b=[173, 120])
        wall = dict(id="w", kind="wall", index=5, a=[100, 0], b=[100, 200], depth_m=.12)
        scene = dict(components=[seat, wall], scale=.01)
        pose = dict(index=2, degrees=36, width=.5, depth=.5, asset="", status="apply")
        for kind in ("wall", "window", "door"):
            wall.update(kind=kind)
            self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "review")
        wall.update(kind="wall", a=[100, 200], b=[100, 0])
        self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "apply")
        wall.update(a=[240, 210], b=[30, 0])
        self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "review")
        wall.update(a=[180, 260], b=[0, 80])
        self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "apply")

    def test_colliding_pair_reverts_together_and_rechecks_neighbors(self):
        chair = dict(id="c", kind="chair", index=2, a=[10, 0], b=[90, 60])
        stool = dict(id="s", kind="bench", index=3, a=[175, 0], b=[235, 60])
        other = dict(id="o", kind="chair", index=4, a=[91, 0], b=[150, 60])
        wall = dict(id="w", kind="wall", index=5, a=[238, 0], b=[238, 100], depth_m=.12)
        scene = dict(components=[chair, stool, other, wall], scale=.01)
        poses = [dict(index=i, degrees=45, width=size, depth=size, asset=asset, status="apply")
                 for i, size, asset in [(2, .32, "lounge_chair"), (3, .55, "ottoman"), (4, .46, "")]]
        poses[0].update(companion=3)
        poses[1].update(companion=2)
        result = layout.check_poses(scene, poses)
        self.assertEqual([r["status"] for r in result], ["review"]*3)
        self.assertEqual(result[0]["reason"], "companion_unavailable")
        self.assertEqual(result[1]["obstacle"], wall["id"])
        self.assertEqual(result[2]["obstacle"], chair["id"])
        poses[1].update(status="review")
        self.assertEqual(layout.check_poses(scene, poses)[0]["status"], "review")
        poses[0].update(companion=99)
        self.assertEqual(layout.check_poses(scene, poses)[0]["status"], "review")

    def test_tucked_seating_cannot_push_farther_under_table(self):
        chair = dict(id="c", kind="chair", index=2, a=[10, 0], b=[70, 60])
        table = dict(id="t", kind="table", index=5, a=[69, 0], b=[169, 60])
        pose = dict(index=2, degrees=45, width=.6, depth=.6, asset="", status="apply")
        scene = dict(components=[chair, table], scale=.01)
        self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "review")
        pose.update(width=.42, depth=.42)
        self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "apply")

    def test_no_manual_override_of_geometry_and_block_corners_in_doorways(self):
        chair = dict(id="c", kind="chair", index=2, a=[0, 0], b=[40, 40], back="a")
        pose = dict(index=2, degrees=45, width=.4, depth=.4, asset="", status="apply")
        scene = dict(components=[chair], scale=.01)
        self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "apply")
        scene["components"].append(dict(kind="door", index=5, a=[44, 0], b=[44, 60], id="p"))
        self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "review")
        self.assertEqual(pose["status"], "apply")
        scene["components"][-1].update(kind="virtual")
        self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "apply")
        scene["components"][-1].update(kind="chair", back="c", b=[75, 60])
        self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "review")

    def test_unresolved_linework_does_not_need_an_instance_id_to_protect_a_boundary(self):
        chair = dict(id="c", kind="chair", index=2, a=[0, 0], b=[40, 40])
        pose = dict(index=2, degrees=45, width=.4, depth=.4, asset="", status="apply")
        line = dict(id="edge", kind="unknown", index=0, a=[44, 0], b=[44, 60])
        distant = dict(line, id="other", a=[75, 0], b=[75, 60])
        scene = dict(components=[chair, line, distant], scale=.01)
        for kind in ("unknown", "partition_edge"):
            line.update(kind=kind)
            self.assertEqual(layout.check_poses(scene, [pose])[0]["status"], "review")
