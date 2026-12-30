import tempfile
import unittest
from pathlib import Path

from harness import digest, write
import finish_control as fc


class FinishControl(unittest.TestCase):

    def test_visibility_geometry_records_crop_and_occlusion(self):
        self.assertEqual(fc._visibility_geometry(
            dict(touches_frame=True, occluded_fraction=.625), [0, 80, 8, 100]),
            dict(partial=True, touches_frame=True, occluded_fraction=.625))
        self.assertEqual(fc._visibility_geometry(dict(), [20, 20, 50, 60]),
                         dict(partial=False, touches_frame=False, occluded_fraction=0.0))
        with self.assertRaises(ValueError):
            fc._visibility_geometry(dict(occluded_fraction=1.2), None)

    def test_semantics_distinguish_exterior_window_from_open_interior(self):
        table = fc._finish_table()
        self.assertEqual(fc._finish_for("window", True), "window_champagne")
        self.assertEqual(fc._finish_for("virtual", True), "open_interior")
        self.assertEqual(fc._finish_for("open_boundary", True), "open_interior")
        self.assertIn("不得出现窗框", table["open_interior"][0])
        self.assertEqual(fc._finish_for("wall", True), "wall_wet_stone")
        self.assertEqual(fc._finish_for("wall", False), "wall_ivory")
        self.assertEqual(fc._finish_for("fridge", False), "fridge_integrated_oak")
        self.assertEqual(fc._floor_finish(True, False), "floor_wet_stone")
        self.assertEqual(fc._floor_finish(False, True), "floor_bedroom_oak")

    def test_contract_without_window_forbids_tree_view_and_lists_zero_counts(self):
        contract = dict(
            room="R", label="空间", shot="S", floor_finish="floor_common_oak",
            floor_description="木地板", components=[dict(
                id="F-1", kind="desk", category="furniture", finish_id="desk_oak",
                finish="浅橡木书桌", box=[10, 20, 50, 70], required=True)],
            boundaries=[dict(id="OPEN-1", kind="open_boundary", box=[40, 0, 100, 60])],
            counts={k: 0 for k in fc.SALIENT}, consistency=dict(shared_component_ids=[], shared_kinds=[]),
        )
        contract["counts"]["desk"] = 1
        contract["counts"].update(window=0, door=0)
        text = fc._contract_text(contract)
        self.assertIn("外窗列表为空", text)
        self.assertIn("不得出现任何外窗", text)
        self.assertIn("OPEN-1", text)
        self.assertIn("室内开放边界", text)
        self.assertIn("bed=0", text)
        self.assertIn("desk=1", text)
        self.assertIn("window=0", text)
        self.assertIn("door=0", text)

    def test_prior_reference_requires_accepted_bound_image(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            first = dict(id="R-V1-J1", room="R", sequence=1)
            second = dict(id="R-V1-J2", room="R", sequence=2)
            image = root/"first.png"
            image.write_bytes(b"image")
            self.assertEqual(fc._prior_references(root, [first, second], first), [])
            with self.assertRaises(ValueError):
                fc._prior_references(root, [first, second], second)
            write(root/"R-V1-J1-accepted.json", dict(file=image.name, sha256=digest(image)))
            self.assertEqual(fc._prior_references(root, [first, second], second),
                             [dict(file=image.name, sha256=digest(image))])
            image.write_bytes(b"changed")
            with self.assertRaises(ValueError):
                fc._prior_references(root, [first, second], second)


if __name__ == "__main__":
    unittest.main()
