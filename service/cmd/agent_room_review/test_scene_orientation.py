"""Orientation must come from plan strokes, never just from a nearby table."""
import math
from pathlib import Path
import tempfile
import unittest

from PIL import Image, ImageDraw

from scene_orientation import orientations


class OrientationTests(unittest.TestCase):
    def setUp(self):
        root = tempfile.TemporaryDirectory()
        self.addCleanup(root.cleanup)
        self.page = Path(root.name)/"plan.png"
        self.pic = Image.new("L", (320, 300), 255)
        self.ink = ImageDraw.Draw(self.pic)
        self.floor = dict(scale=.01, size=list(self.pic.size), components=[
            dict(index=7, kind="chair", back="b", a=[157, 107], b=[243, 193], rooms=["a"]),
            dict(index=9, kind="table", back="m", a=[60, 150], b=[170, 260], rooms=["a"])])

    def symbol(self, x, y, w, h, degrees):
        a = math.radians(degrees)
        points = [(round(x+u*math.cos(a)-v*math.sin(a)), round(y+u*math.sin(a)+v*math.cos(a)))
                  for u,v in [(-w,-h),(w,-h),(w,h),(-w,h)]]
        self.ink.polygon(points, outline=170)

    def read(self):
        self.pic.save(self.page)
        return {row["index"]:row for row in orientations(self.floor, self.page)}

    def test_diagonal_symbol_is_measured_and_scales_independently(self):
        self.symbol(200,150,30,25,-26)
        row = self.read()[7]
        self.assertEqual(row["status"], "apply")
        self.assertAlmostEqual(row["degrees"],-26,delta=3)
        self.assertAlmostEqual(row["width"],.60,delta=.05)
        self.assertAlmostEqual(row["depth"],.50,delta=.05)
        self.assertFalse(row["asset"])

    def test_table_does_not_force_rotation_when_plan_is_axial_or_missing(self):
        self.assertEqual(self.read()[7]["status"],"review")
        self.symbol(200,150,28,26,0)
        self.assertEqual(self.read()[7]["status"],"keep")

    def test_single_diagonal_and_missing_back_are_not_applied(self):
        self.ink.line((165,116,232,175), fill=20, width=2)
        self.assertEqual(self.read()[7]["status"],"review")
        self.symbol(200,150,30,25,-26)
        self.floor["components"][0]["back"]="m"
        self.assertEqual(self.read()[7]["status"],"review")

    def test_companion_orients_lounge_seat_beyond_quarter_turn_ambiguity(self):
        self.symbol(200,150,30,25,26)
        self.symbol(125,114,19,18,26)
        self.floor["components"][0]["back"]="c"
        self.floor["components"][1].update(kind="bench",a=[97,86],b=[153,142])
        pair=self.read()
        self.assertEqual(pair[7]["asset"],"lounge_chair")
        self.assertEqual(pair[9]["asset"],"ottoman")
        self.assertAlmostEqual(pair[7]["degrees"], -64,delta=3)
        self.assertAlmostEqual(pair[9]["degrees"],26,delta=3)
        self.floor["components"][1]["rooms"]=["b"]
        self.assertFalse(self.read()[7]["asset"])

    def test_inconclusive_round_symbol_or_clipped_extent_needs_review(self):
        self.ink.ellipse((165, 115, 235, 185), outline=0)
        self.assertEqual(self.read()[7]["status"], "review")
        self.floor["components"][0]["b"][0] = 320
        self.assertEqual(self.read()[7]["status"], "review")

    def test_duplicate_seat_identity_is_not_silently_combined(self):
        self.floor["components"].append(dict(self.floor["components"][0]))
        with self.assertRaises(ValueError):
            self.read()

    def test_scale_and_translation_do_not_change_identified_facing(self):
        self.pic = Image.new("L", (460, 350), 255)
        self.ink = ImageDraw.Draw(self.pic)
        self.floor.update(size=list(self.pic.size), scale=.005)
        self.floor["components"][0].update(a=[204, 84], b=[376, 256])
        self.symbol(290, 170, 60, 50, 19)
        row = self.read()[7]
        self.assertEqual(row["status"], "apply")
        self.assertAlmostEqual(row["degrees"], 19, delta=3)
        self.assertAlmostEqual(row["width"], .60, delta=.04)
        self.assertAlmostEqual(row["depth"], .50, delta=.04)

    def test_unregistered_page_is_rejected(self):
        self.floor["size"]=[1000,1000]
        with self.assertRaises(ValueError):
            self.read()
