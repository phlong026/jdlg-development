import unittest
import whitebox as wb

class AuditTests(unittest.TestCase):
    def test_polygon_is_independent_of_winding_and_catches_missing_recess(self):
        rect = [[0,0],[100,0],[100,100],[0,100]]
        notch = [[0,0],[100,0],[100,50],[50,50],[50,100],[0,100]]
        self.assertEqual(wb.overlap(rect, rect[::-1]), 1)
        self.assertAlmostEqual(wb.overlap(rect, notch), .75, places=3)
        with self.assertRaises(ValueError):
            wb.overlap(rect, [rect[i] for i in (0,2,1,3)])

    def test_openings_require_one_to_one_matching(self):
        w = ["window", 10,0,40,0]
        self.assertEqual(wb.match_cuts([w],[["window",40,0,10,0]],.01), (1,1,1))
        self.assertEqual(wb.match_cuts([w,w],[w],.01), (1,2,1))
        self.assertEqual(wb.match_cuts([w],[["door",10,0,40,0]],.01), (0,1,1))

    def test_camera_must_preserve_all_points_and_extrinsics(self):
        cam = dict(origin=[10,20], facing='a', fov=90, targets=[dict(kind='bed')])
        pose = dict(Eye=[1.,2.,1.5],Look=[1.,1.,1.5],FOV=90,OrthoWidth=0)
        wb.check_camera(cam, pose, .1, 1, 0)
        for change in [dict(Eye=[0.,0.,0.]),dict(Look=[1.,3.,1.5]),dict(FOV=3),dict(OrthoWidth=2)]:
            with self.assertRaises(ValueError):
                wb.check_camera(cam,dict(pose,**change),.1,1,0)
        with self.assertRaises(ValueError):
            wb.check_camera(cam,pose,.1,2,0)

    def test_unconfirmed_extent_is_not_an_enclosure_pass(self):
        self.assertFalse(wb.boundary_agrees([["unknown",10,0,40,0]], [], .01))
        self.assertFalse(wb.boundary_agrees([["open",10,0,40,0]], [], .01))
        self.assertTrue(wb.boundary_agrees([["open",10,0,40,0]], [["open",40,0,10,0]], .01))

    def test_comparison_keeps_negative_deltas_and_rejects_mixed_sources(self):
        a = dict(id="D3P14R9",plan_ok=True,camera_ok=True,ok=True)
        b = dict(a,camera_ok=False,ok=False)
        old,new = (dict(baseline={"scope":"frozen"},rows=[row]) for row in (a,b))
        self.assertEqual(wb.difference(old,new)["ok"]["lost"],["D3P14R9"])
        with self.assertRaises(ValueError):
            wb.difference(old,dict(new,baseline={"scope":"other"}))

    def test_mesh_floor_uses_real_face_area(self):
        data = b"g floor_1\nv 0 0 0\nv 2 0 0\nv 0 -2 0\nf 1 2 3\n"
        self.assertEqual(wb.floor_check(data,[[0,0],[20,0],[0,20]],.1),2.)
        with self.assertRaises(ValueError):
            wb.floor_check(data,[[0,0],[30,0],[0,20]],.1)

    def test_ambiguous_or_missing_target_not_credited(self):
        p=dict(kind="door",a=[10,10],b=[40,10])
        t=dict(kind="door",point=[25,10])
        self.assertFalse(wb.assign([t],[[26,10]],[p,p],.01)[0]["ok"])
        self.assertFalse(wb.assign([t],[None],[p],.01)[0]["ok"])
        self.assertEqual(sum(x["ok"] for x in wb.assign([t,t],[[26,10],[26,10]],[p],.01)),1)
