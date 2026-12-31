import unittest
from copy import deepcopy
from pathlib import Path
from unittest.mock import patch

from PIL import Image

import finish_delivery as gate


class DeliveryTests(unittest.TestCase):
    def test_allowlist_excludes_building_work_and_unreadable_faces(self):
        kinds = ["window", "door", "wall", "partition", "chair", "bed", "cabinet", "desk", "column"]
        parts = [dict(kind=k, id="x-"+str(i), index=i) for i,k in enumerate(kinds,1)]
        face = dict(near_clipped=False, in_frame=1, parts={"other":5000},isolated_pixels=5200)
        surfaces = {str(i):deepcopy(face) for i in range(1,10)}
        surfaces["5"]["near_clipped"] = True
        surfaces["6"]["in_frame"] = .75
        approved = set(range(1, 10))
        allowed, partial = gate.permissions(parts, surfaces, 100000, approved)
        self.assertEqual(allowed,[8])
        self.assertIn("x-7",partial)
        surfaces["7"]["parts"] = {"front":5000}
        self.assertEqual(gate.permissions(parts,surfaces,100000,approved)[0],[7,8])
        self.assertEqual(gate.permissions(parts,surfaces,100000,{8})[0],[8])
        surfaces["7"]["isolated_pixels"]=120000
        del surfaces["8"]["isolated_pixels"]
        self.assertEqual(gate.permissions(parts,surfaces,100000,approved)[0],[])
        surfaces["7"].update(parts={"front":2,"other":4998},isolated_pixels=5200)
        self.assertEqual(gate.permissions(parts,surfaces,100000,approved)[0],[])
        surfaces["7"]["parts"]={"front":5000}
        self.assertEqual(gate.permissions(parts,surfaces,100000,approved=set())[0],[])

    def test_frozen_mask_only_authorizes_the_same_subject_and_camera(self):
        source = Image.new("I", (3, 1))
        source.putdata([613, 613, 40])
        ids = Image.new("I", source.size)
        ids.putdata([40, 613, 613])
        mask = Image.new("L", source.size)
        mask.putdata([255, 255, 0])
        row = dict(id="trial", camera={"FOV":70}, parts=["R"])
        part = dict(id="R", kind="desk", index=613)
        component = dict(id="R", kind="desk", required=True, scope="identifiable",
                         touches_frame=False, partial=False, occluded_fraction=.1)
        subject = dict(index=613, sufficient=True, visible=2, scope="identifiable", isolated=3)
        face = dict(parts={"other":2}, isolated_pixels=3)
        view = dict(camera=row["camera"], subjects=[subject], surfaces={"613":face})

        def approved(changed=None, measurements=None, inventory=None):
            contract = dict(components=[changed or component])
            def read(path):
                return mask if path.parent.name == "masks" else source
            with patch.object(gate.material, "_read_png", side_effect=read):
                return gate.approved_indices(Path("."), row, contract, {"R":"hash"},
                                             measurements or view, [inventory or part], ids)

        self.assertEqual(approved(), {613})
        for change in (dict(partial=True), dict(touches_frame=True), dict(occluded_fraction=.5)):
            self.assertFalse(approved(dict(component, **change)))
        for targets in ([], [dict(subject, sufficient=False)], [dict(subject, index=40)]):
            self.assertFalse(approved(measurements=dict(view, subjects=targets)))
        for change in (dict(camera={"FOV":69}), dict(subjects=[dict(subject, visible=1)])):
            with self.assertRaises(ValueError):
                approved(measurements=dict(view, **change))
        for change in (dict(index=40), dict(kind="wall")):
            with self.assertRaises(ValueError):
                approved(inventory=dict(part, **change))
        mask.putdata([255, 0, 0])
        with self.assertRaises(ValueError):
            approved()

    def test_native_warning_keeps_earlier_reference_and_missing_evidence(self):
        better, worse = dict(before=.60, after=.78), dict(before=.75, after=.71)
        data = dict(projection=better, earlier_clay=worse, current_clay=better,
                    earlier_components=[dict(id="one", required=True, projection=None),
                                        dict(id="two", required=True, projection=worse),
                                        dict(id="three", required=False, projection=worse)])
        self.assertEqual(gate.native_review(data),
                         dict(reference="earlier_clay", trend="declined", declined=["two"], unmeasured=["one"]))
        data = dict(projection=None, components=[])
        self.assertEqual(gate.native_review(data)["trend"], "unmeasured")
        data["projection"] = dict(before=.85, after=.85)
        self.assertEqual(gate.native_review(data)["trend"], "unchanged")

    def test_only_an_independently_verified_change_is_usable(self):
        item=dict(index=7,reason="corrected",changed_pixels=22,held_before=.4,held_after=.83)
        result = dict(method="interior-alignment-v1",changed=True,details=[item],outside_changed=0,
                      before=.74,after=.75)
        gate.check_result(result,[7],True)
        for change in [dict(after=.73),dict(outside_changed=1),dict(changed=False),
                       dict(details=[dict(item,held_after=.41)]),dict(details=[dict(item,index=8)])]:
            with self.assertRaises(ValueError):
                gate.check_result(dict(result,**change),[7],True)
        with self.assertRaises(ValueError):
            gate.check_result(result,[7],False)

    def test_never_trade_a_worse_required_subject_for_overall_improvement(self):
        positive = dict(before=.7,after=.82)
        self.assertTrue(gate.preserved([positive]))
        self.assertFalse(gate.preserved([positive, None]))
        self.assertFalse(gate.preserved([positive, dict(before=.93,after=.91)]))
        self.assertFalse(gate.preserved([]))
