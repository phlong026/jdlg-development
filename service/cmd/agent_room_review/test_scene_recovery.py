import unittest
from copy import deepcopy
from unittest.mock import patch

import scene_recovery as recovery


class RecoveryTest(unittest.TestCase):
    def setUp(self):
        self.floor = dict(rooms=["a"], scale=.01, components=[], owners=[0],
                          cells=[dict(polygon=[[0,0],[300,0],[300,300],[0,300]])])
        self.door = dict(kind="door", rooms=["a"], a=[190,300], b=[110,300],
                         depth_m=.12, id="entry", index=1)
        self.floor["components"].append(self.door)
        self.ledger = dict(poses=[])
        self.camera = dict(Eye=[1.5,2.5,1.35], Look=[1.5,1.5,1.35], FOV=74, OrthoWidth=0)

    def test_stations_must_connect_to_an_opening_without_crossing_a_solid(self):
        self.floor["components"].append(dict(kind="partition", a=[0,140], b=[300,140],
                                             rooms=["a"], id="divider", index=2))
        original = deepcopy(self.floor)
        stations = recovery.stations(self.floor, self.ledger, "a")
        self.assertTrue(stations)
        self.assertTrue(all(y>1.54 for x,y in stations))
        self.assertEqual(self.floor, original)
        self.floor["components"] = [self.door]
        self.assertTrue(any(y<1.4 for x,y in recovery.stations(self.floor,self.ledger,"a")))
        self.door.update(kind="window")
        self.assertEqual(recovery.stations(self.floor,self.ledger,"a"), [])

    def test_doorway_to_seed_must_be_swept_and_the_portal_connected(self):
        self.floor["components"].append(dict(kind="partition", a=[0,292], b=[300,292],
                                             rooms=["a"], id="divider", index=2))
        self.assertEqual(recovery.stations(self.floor,self.ledger,"a"), [])
        self.floor["components"].pop()
        self.door.update(rooms=["a","b"],opposite=dict(kind="door",a=[110,312],b=[190,312]))
        self.floor["rooms"].append("b")
        self.floor["owners"].append(1)
        self.floor["cells"].append(dict(polygon=[[0,312],[300,312],[300,400],[0,400]]))
        self.floor["links"] = [dict(id="entry",rooms=["a","b"],kind="door",passage=False)]
        self.assertEqual(recovery.stations(self.floor,self.ledger,"a"), [])
        self.floor["links"][0]["passage"] = True
        self.assertTrue(recovery.stations(self.floor,self.ledger,"a"))
        self.door["opposite"]["a"] = [100,312]
        self.assertFalse(recovery.stations(self.floor,self.ledger,"a"))
        self.door["opposite"]["a"] = [110,312]
        self.floor["links"].clear()
        self.assertEqual(recovery.stations(self.floor,self.ledger,"a"), [])
        self.door.update(kind="virtual",rooms=["a"],index=0)
        self.door.pop("opposite")
        self.assertEqual(recovery.stations(self.floor,self.ledger,"a"), [])
        self.floor["landing"] = [[[110,300],[190,300],[190,370],[110,370]]]
        self.assertTrue(recovery.stations(self.floor,self.ledger,"a"))

    def test_exterior_door_frame_does_not_exempt_other_objects_in_its_reveal(self):
        self.floor["components"].append(dict(kind="partition",a=[0,306],b=[300,306],
                                             rooms=["a"],id="divider",index=2))
        self.assertFalse(recovery.stations(self.floor,self.ledger,"a"))

    def _measure(self,ledger,before=None,after=None,panels=None):
        def counts(extras):
            extra = extras or {}
            return {"2":35000,"3":656200-sum(extra.values()),**extra}
        q = dict(samples=960*720,hits=counts(after),
                 surfaces={"2":dict(parts={"other":35000},near_clipped=False,in_frame=.94,
                                     isolated_pixels=40000,blockers={"3":5000})})
        record = dict(index=0,final=q,original=counts(None),support=counts(after),
                      overlap={"2":34000},baseline=counts(before),panels=panels)
        result = dict(measurements=[record],candidates=1,decorations=[],triangles=30,shortlist=1)
        floor = deepcopy(self.floor)
        for i,cid,kind in [(2,"t","table"),(3,"w","wall"),(4,"c","chair"),
                           (5,"s","partition"),(6,"f","cabinet")]:
            floor["components"].append(dict(index=i,id=cid,kind=kind,rooms=["a"]))
        ledger = dict(dict(decorations=[],suppressed=[],screens=[],probes=[],poses=[]),**ledger)
        report = dict(shortlist=0,measured=[],selected=None)
        with patch.object(recovery.subprocess,"run",return_value=recovery.subprocess.CompletedProcess(
                   args=[],returncode=0,stderr=b"",stdout=recovery.wb.encode(result))):
            recovery._measure({},ledger,floor,"a",[2],self.camera,"tool",[self.camera],report)
        return report["measured"][0]

    def test_reframing_must_recheck_review_parts_in_both_scene_versions(self):
        ledger = dict(poses=[dict(status="review",index=4)],
                      screens=[dict(action="review",blocker="s",fixtures=["f"])])
        self.assertTrue(self._measure(ledger)["pass"])
        for when in ("before","after"):
            for idx,reason in [("4","pose_conflict"),("5","ambiguous_partition"),("6","ambiguous_partition")]:
                with self.subTest(when=when,idx=idx):
                    q = self._measure(ledger,**{when:{idx:1}})
                    self.assertFalse(q["pass"])
                    self.assertIn(reason,q["review"])

    def test_reframing_requires_new_isolated_counterfactual_panel_counts(self):
        ledger = dict(suppressed=["s"],screens=[dict(action="panel_edge",blocker="s",fixtures=["f"])],
                      probes=[dict(blocker="s",fixture="f",projections=[dict(shot="old",front_before=0,
                                                                           front_without_blocker=0)])])
        panel = dict(blocker=5,fixture=6,front_before=0,front_without_blocker=200,front_after=160)
        self.assertTrue(self._measure(ledger,after={"6":200},panels=[panel])["pass"])
        for panels in (None,[],[dict(panel,front_before=1)],[dict(panel,front_after=159)],
                       [dict(panel,fixture=7)],[dict(panel,front_after=210)]):
            with self.subTest(panels=panels):
                q = self._measure(ledger,before={"6":1},after={"6":200},panels=panels)
                self.assertFalse(q["pass"])
                self.assertIn("panel_obscured",q["review"])
        self.assertFalse(self._measure(ledger,after={"5":1,"6":200},panels=[panel])["pass"])

    def test_new_view_cannot_hide_a_door_visible_before_screen_removal(self):
        q = self._measure({},before={"1":200},after={"1":159})
        self.assertFalse(q["pass"])
        self.assertIn("opening_obscured",q["review"])

    def test_search_limits_stance_and_heading_relative_to_the_original(self):
        _,pool = recovery.cameras([(1.,2.),(1.5,2.5)], self.camera, [[(.8,.2,.2),(1.4,.4,1.)]])
        self.assertGreater(len(pool), 1)
        self.assertTrue(all(recovery.allowed(c,self.camera) for c in pool))
        self.assertFalse(recovery.allowed(dict(self.camera, Look=[1.5,3.0,1.35]), self.camera))
        self.assertFalse(recovery.allowed(dict(self.camera,FOV=97),self.camera))

    def test_fine_search_does_not_remeasure_the_same_failed_camera(self):
        camera = dict(self.camera,Eye=[1.5,2.5,1.62],Look=[1.5,1.5,1.62])
        pool = recovery._nearby([dict(camera=camera)],[camera["Eye"][:2]],camera)
        self.assertTrue(pool)
        for c in pool:
            self.assertFalse(abs(c["Eye"][2]-camera["Eye"][2])<.10 and c["FOV"]==camera["FOV"]
                and all(abs(a-b)<1e-7 for a,b in zip(recovery.heading(c),recovery.heading(camera))))

    def test_shortlist_must_pass_full_ray_evidence(self):
        q = dict(samples=960*720, hits={"0":100, "2":35000, "3":656100},
                 surfaces={"2":dict(parts={"other":35000}, near_clipped=False, in_frame=.94,
                                     isolated_pixels=40000, blockers={"3":5000})})
        record = dict(final=q, original={"2":35000,"3":656200}, support={"2":35000,"3":656200},
                      overlap={"2":34000})
        kinds={2:"chair",3:"wall"}
        self.assertTrue(recovery.assess(record, kinds, [2])["pass"])
        record["overlap"]["2"]=0
        self.assertFalse(recovery.assess(record,kinds,[2])["pass"])
        record["overlap"]["2"]=34000
        q["surfaces"]["2"].update(in_frame=.87)
        self.assertFalse(recovery.assess(record, kinds, [2])["pass"])
        q["surfaces"]["2"].update(in_frame=.9,near_clipped=True)
        self.assertFalse(recovery.assess(record, kinds, [2])["pass"])
        q["samples"]=36*27
        with self.assertRaises(ValueError):
            recovery.assess(record,kinds,[2])
