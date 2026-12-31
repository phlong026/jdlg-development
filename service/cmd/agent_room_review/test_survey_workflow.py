import copy
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import survey_workflow as flow
from whitebox import sha


class SurveyWorkflowTests(unittest.TestCase):
    def test_pinned_input_refuses_old_grants_and_replaced_observations(self):
        delivery={"user_id":5,"conversation_id":9,"design_version":2,"sources":["a"],"payload":[]}
        for key in ("scene","evidence","token","approved_run","quote"):
            with self.assertRaises(ValueError):
                flow.clean_delivery(dict(delivery,**{key:[]}))
        with TemporaryDirectory() as folder:
            file=Path(folder)/"report.json"
            file.write_bytes(b"{}")
            with self.assertRaises(ValueError):
                flow.read_survey(file,sha(b"yesterday"))

    def test_review_uses_actual_model_without_reusing_legacy_clear(self):
        base=dict(camera=dict(Eye=[1.,1.,1.5],Look=[2.,1.,1.5],OrthoWidth=0,FOV=74),
                  source="office",portal=None,quality=dict(standing=True))
        floor=dict(id="F",scale=.01,rooms=["office"],owners=[0],
                   components=[dict(kind="door",id="d",rooms=["office"],a=[60,0],b=[160,0],index=1)],
                   cells=[dict(polygon=[[0,0],[250,0],[250,200],[0,200]])])
        reading=dict(review=[],primary=True,insufficient=[],background=.05,landmarks=[7],subjects=[],
                     camera=base["camera"],targets=[7])
        for result in (True,False):
            with patch.object(flow.model,"measure",return_value=dict(reading,**{"pass":result})) as measured:
                view=flow.probe(floor,dict(poses=[]),b"mesh","tool","office","v1",base,True,
                                True,[7],base["camera"],[])
                self.assertEqual(not view["review"],result)
                self.assertEqual(measured.call_count,1)
                self.assertEqual(view["kind"],"measured")
        with patch.object(flow.model,"measure") as measured:
            view=flow.probe(floor,{},b"mesh","tool","office","v1",base,True,True,[],base["camera"],[])
            self.assertIn("unbound_subject",view["review"])
            measured.assert_not_called()

    def test_sealed_side_is_not_reachable_and_wide_entry_can_be_offset(self):
        door=dict(kind="door",id="d",rooms=["r"],a=[100,0],b=[220,0],index=1)
        panel=dict(kind="partition",id="p",rooms=["r"],a=[250,0],b=[250,500],index=2)
        floor=dict(scale=.01,rooms=["r"],owners=[0],components=[door,panel],
                   cells=[dict(polygon=[[0,0],[500,0],[500,500],[0,500]])])
        ledger=dict(poses=[],supplements={"applied":["p"]})
        self.assertFalse(flow.supported(floor,ledger,"r",[4.,2.,1.5]))
        self.assertTrue(flow.supported(floor,ledger,"r",[1.5,2.,1.5]))
        door.update(a=[150,0],b=[350,0])
        self.assertTrue(flow.supported(floor,ledger,"r",[1.95,2.,1.5]))
        door.update(a=[220,0],b=[280,0])
        self.assertFalse(flow.supported(floor,ledger,"r",[1.95,2.,1.5]))

    def test_invalid_standing_location_must_trigger_new_search(self):
        row=dict(id="R",label="Study",mode="single",context_ok=True,semantic_plan_ok=True,
                 context_evidence={},boundary_conflict=False,zone_iou=1.,points=[dict(part=3)],
                 frames=[dict(targets=[dict(expected=True)],extrinsics={})],joint_ok=False,
                 photos=[dict(name="R-V1-photo.png",camera={},selected=dict(standing=False,
                         targets=[dict(index=3)]))],
                 joint=[dict(expected=[3],shots=[],reason="incomplete",**{"pass":False})])
        floor=dict(id="F",components=[dict(id="door",index=3,rooms=["R"])])
        def probe(*args):
            return dict(review=["standing"],source="R"),None
        with patch.object(flow.check,"_repair",return_value=([],[])) as search:
            result=flow.check.assess_room(row,floor,dict(page_sha256="p"),b"","audit","tool",[],probe)
            search.assert_called_once()
            self.assertFalse(result["rechecked_clear"])

    def test_only_applied_change_discharges_an_edge(self):
        edges=[dict(id="S",question="fill",resolved=False),dict(id="T",question="hold",resolved=False)]
        old=copy.deepcopy(edges)
        checked=flow.apply_edges(edges,["S"])
        self.assertEqual(edges,old)
        self.assertTrue(checked[0]["resolved"])
        self.assertEqual(checked[0]["question"],"")
        self.assertFalse(checked[1]["resolved"])

    def test_partial_details_do_not_unlock_an_incidental_camera_improvement(self):
        tasks=[dict(id="wall",rooms=["room"],components=["edge"],question="wall"),
               dict(id="panel",rooms=["room","next"],components=["panel"],question="height")]
        rooms=[dict(id=rid,blockers=[],rechecked_clear=True,questions=[],status="original_clear",edges=[])
               for rid in ("room","next","unrelated")]
        inventory=dict(floors=[dict(ledger=dict(supplements=dict(applied=["edge"],held=[])))])
        audit=dict(rooms=rooms,summary={})
        flow.retain_requests(tasks,inventory,audit)
        self.assertEqual(audit["summary"]["still_blocked"],2)
        self.assertFalse(rooms[0]["rechecked_clear"])
        self.assertEqual(rooms[0]["questions"],["height"])
        self.assertTrue(rooms[2]["rechecked_clear"])

    def test_only_modelled_dimensions_reach_the_right_room(self):
        scene = dict(rooms=[dict(id="R",plan_id="D2P1"),dict(id="B",plan_id="D2P1")])
        binding = dict(survey=dict(size=[500,300]),worker=dict(size=[1000,600]))
        change = dict(id="P",floor="D2P1",rooms=["R"],kind="partition",source_file="not-in-brief.pdf",
                      segments=[dict(a=[120,200],b=[120,50],length_mm=1500)],
                      structure=dict(kind="partition",material="opaque",height_mm=2500,thickness_mm=90,
                                     openings=[dict(kind="gap",start_mm=100,width_mm=850,head_mm=2100)]))
        status = dict(applied=[])
        inv = dict(changes=[change],floors=[dict(ledger=dict(supplements=status))])
        flow.attach_changes(scene,inv,{"D2P1":binding})
        self.assertNotIn("details",scene["rooms"][0])
        status["applied"].append("P")
        flow.attach_changes(scene,inv,{"D2P1":binding})
        detail, = scene["rooms"][0]["details"]
        self.assertEqual(detail["a"],[240,400])
        self.assertEqual(detail["gaps"],[dict(start_mm=100,width_mm=850,head_mm=2100)])
        self.assertNotIn("source_file",detail)
        self.assertNotIn("details",scene["rooms"][1])
        change["structure"]["material"]="glass"
        with self.assertRaises(ValueError):
            flow.attach_changes(scene,inv,{"D2P1":binding})

    def test_no_substitution_of_page_or_geometry_in_worker_packet(self):
        page=dict(survey=dict(size=[500,300],sha256="old"),worker=dict(size=[1000,600],sha256="new"))
        gate=dict(rooms=[dict(plan_id="D2P1",page_sha256="old",poses=[dict(origin=[210,120])])])
        new=flow.project_scene(gate,{"D2P1":page},[{"id":"R"}])
        self.assertEqual(new["rooms"][0]["poses"][0]["origin"],[420,240])
        self.assertEqual(gate["rooms"][0]["page_sha256"],"old")
        with self.assertRaises(ValueError):
            flow.project_scene(new,{"D2P1":page},[{"id":"R"}])

    def test_only_verified_footprints_are_reduced_to_their_measured_axis(self):
        binding = dict(survey=dict(size=[500,300]),worker=dict(size=[1000,600]))
        for a,b,axis,expected in (([100,40],[110,240],1,[[210,80],[210,480]]),
                                  ([400,120],[200,130],0,[[800,250],[400,250]])):
            segment = dict(a=a,b=b,axis=axis,length_mm=2000)
            change = dict(id="P",floor="F",rooms=["R"],kind="partition",segments=[segment],
                          structure=dict(kind="partition",material="opaque",height_mm=2200,
                                         thickness_mm=100,openings=[]))
            inv = dict(changes=[change],floors=[dict(ledger=dict(supplements=dict(applied=["P"])))])
            scene = dict(rooms=[dict(id="R",plan_id="F")])
            flow.attach_changes(scene,inv,{"F":binding})
            item, = scene["rooms"][0]["details"]
            self.assertEqual([item["a"],item["b"]],expected)
            self.assertEqual([segment["a"],segment["b"]],[a,b])
            change["structure"]["kind"]="wall"
            with self.assertRaises(ValueError):
                flow.attach_changes(scene,inv,{"F":binding})
            change["structure"]["kind"]="partition"
            segment["axis"]=None
            with self.assertRaises(ValueError):
                flow.attach_changes(scene,inv,{"F":binding})
