from copy import deepcopy
import unittest
import joint


class Audit(unittest.TestCase):
    def setUp(self):
        self.row = dict(id="A",mode="single",semantic_plan_ok=True,points=[dict(part=8),dict(part=3)],
                        frames=[dict(targets=[dict(expected=True),dict(expected=True)])])
        self.shots = []
        for index in (8,3):
            target = dict(index=index,visible=True,pixels=34560,fraction=.05,in_frame=.94,unoccluded=.87)
            quality = dict(standing=True,reasons=[],targets=[target],blank=.2,pitch_deg=8,yaw_delta_deg=32)
            quality["pass"] = target["pass"] = True
            self.shots.append(dict(source="A",camera=dict(Eye=[1,index,1.3],FOV=76),
                                   quality=quality,landmarks=[4,index]))
        self.group = dict(expected=[8,3],shots=self.shots,reason="split",openings=["X"])
        self.group["pass"] = True
        self.row["joint"] = [self.group]

    def test_partial_stays_partial(self):
        self.assertTrue(joint.audit(self.row))
        self.row["mode"] = "detail"
        self.assertFalse(joint.audit(self.row))

    def test_missing_or_borrowed_target(self):
        for bad in (8,7):
            self.shots[1]["quality"]["targets"][0]["index"] = bad
            with self.assertRaises(ValueError):
                joint.audit(self.row)

    def test_relabelled_or_incomplete_plan(self):
        self.group["expected"] = [8]
        self.shots.pop()
        with self.assertRaises(ValueError):
            joint.audit(self.row)

    def test_grade_independent_of_status(self):
        self.shots[0]["quality"]["targets"][0]["in_frame"] = .87
        with self.assertRaises(ValueError):
            joint.audit(self.row)

    def test_missing_reference_across_original_views(self):
        self.row["frames"] *= 2
        other = deepcopy(self.group)
        for shot in other["shots"]:
            shot["landmarks"] = [1]
        self.row["joint"].append(other)
        with self.assertRaises(ValueError):
            joint.audit(self.row)

    def test_no_silent_opening(self):
        self.shots[1]["source"] = "B"
        with self.assertRaises(ValueError):
            joint.audit(self.row)

    def test_unbound(self):
        self.row["points"][1]["part"] = 0
        with self.assertRaises(ValueError):
            joint.audit(self.row)
        self.row["joint"] = [{"pass":False,"reason":"unbound","shots":[],"expected":None}]
        self.assertFalse(joint.audit(self.row))

    def test_snapshot_binds_both_receipts(self):
        import tempfile
        from pathlib import Path
        import context_readings as cr
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root/"report.json").write_bytes(b"data")
            (root/"manifest.json").write_bytes(b"manifest")
            locked = cr.receipt(root,{})
            (root/"manifest.json").write_bytes(b"changed")
            self.assertNotEqual(locked,cr.receipt(root,{}))

    def test_cross_room_must_match_real_passage(self):
        floor = dict(links=[dict(id="X",kind="door",rooms=["A","B"],passage=False)])
        shot = dict(source="B",portal="X")
        with self.assertRaises(ValueError):
            joint.check_source(floor,"A",shot)
        floor["links"][0]["passage"] = True
        joint.check_source(floor,"A",shot)
        with self.assertRaises(ValueError):
            joint.check_source(floor,"C",shot)
