import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch, Mock

import scene_recheck as check


class RecheckTests(unittest.TestCase):
    def _retained(self, expected, reason):
        ids = expected or []
        name = "A-V1-photo"
        targets = [dict(index=i) for i in ids]
        q = {"targets":targets,"standing":False,"reasons":[reason],"pass":False}
        photo = dict(name=name+".png",camera={},selected=q)
        row = dict(id="A",label="Room",mode="single",context_ok=True,semantic_plan_ok=True,
                   context_evidence={},unresolved_edges=[],boundary_conflict=False,zone_iou=1.,
                   points=[dict(part=i,kind="chair",semantic_ok=bool(i)) for i in ids or [0]],
                   frames=[dict(targets=[dict(expected=True) for i in ids or [0]],extrinsics={})],
                   photos=[photo],joint_ok=False,
                   joint=[{"pass":False,"expected":expected,"shots":[],"reason":reason}])
        floor = dict(id="F",scale=.01,components=[dict(id=str(i),index=i,rooms=["A"],kind="chair") for i in ids or [1]])
        refs = {k:dict(file=name+k+".png",sha256="sha")
                for k in ("__studio","__studio_instance","__studio_depth","__scene_support")}
        view = dict(id=name,room="A",floor="F",joint_ok=False,planned=False,source="A",camera={},portal=None,
                    unresolved_edges=[],source_whitebox_sha256="sha",whitebox_sha256="sha",background=1.,
                    subjects=[dict(index=i,original=0) for i in ids],review=["upstream_view","subject_visibility","background"],
                    support=refs.pop("__scene_support"),passes=refs,surfaces={})
        for i in ids:
            view["surfaces"][str(i)] = dict(parts={},in_frame=0,isolated_pixels=0)
        mask = Mock(size=check.material.SIZE)
        mask.convert.return_value=mask
        mask.getdata.return_value = [0]*check.recovery.AREA
        evidence=check.finish_scene.visibility(mask,mask,[],ids)
        check.finish_scene.assess_subjects(evidence,{i:view["surfaces"][str(i)] for i in ids},
                                           {},{i:"chair" for i in ids},check.recovery.AREA)
        view.update(evidence)
        with patch.object(check.wb,"page_data",return_value=(None,check.material.SIZE)) as read, \
             patch.object(check.material,"_read_png",return_value=mask), \
             patch.object(check,"_repair",side_effect=AssertionError("must not search this group")):
            result=check._room(row,floor,dict(page_sha256="page",decorations=[]),b"",{name:view},
                               Path("."),Path("."),{name+".png":"sha"},"scene","tool")
        self.assertEqual(read.call_count,6)
        self.assertEqual(result["views"][0]["targets"],ids)
        self.assertEqual(result["status"],"blocked")
        self.assertEqual(result["selected"],[])
        self.assertEqual(result["searches"],[])
        return result

    def test_unbound_target_group_keeps_the_archive_without_aborting_the_batch(self):
        for expected in (None,[]):
            with self.subTest(expected=expected):
                self.assertIn("unbound_subject",self._retained(expected,"unbound")["blockers"])

    def test_large_uncovered_group_is_held_before_the_geometry_tool(self):
        for n in (9,32):
            with self.subTest(size=n):
                result = self._retained(list(range(1,n+1)),"split_limit")
                self.assertIn("search_limit",result["blockers"])
                self.assertTrue(any("8" in question for question in result["questions"]))

    def test_both_rereadings_must_agree_with_the_model_and_each_other(self):
        box = [[0,0],[100,0],[100,100],[0,100]]
        row = dict(id="alpha",scale=.01,survey_scale=.01, zone=[box],semantic_plan_ok=False,
                   zone_iou=.80, matched=1, reference=1, measured=1, points=[dict(semantic_ok=True)],
                   boundary_conflict=False, context_evidence=dict(
                       observations=[dict(id="alpha",zone=box),dict(id="alpha",zone=box)]))
        self.assertTrue(check.recheck_zone(row)["resolved"])
        self.assertFalse(row["semantic_plan_ok"])
        row["points"][0]["semantic_ok"]=False
        self.assertFalse(check.recheck_zone(row)["resolved"])
        row["points"][0]["semantic_ok"]=True
        row["context_evidence"]["observations"][1]["zone"]=[[x+25,y] for x,y in box]
        self.assertFalse(check.recheck_zone(row)["resolved"])

    def test_unknown_opposite_and_parallel_lines_identify_a_shared_issue_only(self):
        p = dict(id="left", kind="unknown", rooms=["r"], a=[120,120],b=[120,20],index=0)
        q = dict(id="right", kind="unknown", rooms=["next"], a=[105,20],b=[105,120],index=0)
        floor = dict(scale=.01, components=[p,q])
        read = ["unknown",120,120,120,20,"parallel"]
        edge = dict(cut=read[:5],tracks=[105,112,120],readings=[read,read],status="parallel_return")
        row = dict(id="r",unresolved_edges=["left"],context_evidence=dict(edges=[edge]),survey_openings=[])
        result,=check.boundaries(row,floor)
        self.assertFalse(result["resolved"])
        self.assertEqual(result["opposite"],"right")
        self.assertIn("right",result["question"])
        q.update(a=[105,120],b=[105,20])
        self.assertIsNone(check.boundaries(row,floor)[0]["opposite"])

    def test_two_views_cannot_double_count_one_subject_or_use_an_unlinked_camera(self):
        a=dict(camera=dict(Eye=[1,2,1.4],Look=[2,2,1.4]), landmarks=[12,15],targets=[11])
        b=dict(camera=dict(Eye=[2,2,1.4],Look=[3,2,1.4]), landmarks=[15,16],targets=[13])
        self.assertTrue(check.covers([a,b],[11,13]))
        self.assertFalse(check.covers([a,dict(b,targets=[11])],[11,13]))
        self.assertFalse(check.covers([a,dict(b,landmarks=[17])],[11,13]))
        self.assertFalse(check.covers([a,dict(b,camera=a["camera"])],[11,13]))

    def test_exact_opening_requires_dual_evidence_and_a_bound_physical_link(self):
        p = dict(id="unknown",kind="unknown",rooms=["suite"],a=[120,20],b=[120,120],index=0)
        face = dict(id="window",kind="window",rooms=["suite","patio"],a=[120,20],b=[120,120],
                    index=5,opposite=dict(kind="window",a=[132,120],b=[132,20]))
        floor = dict(scale=.01,components=[p,face],links=[])
        read = ["window",120,20,120,120,"sash"]
        edge = dict(cut=read[:5],tracks=[120,132],readings=[read,read],status="window")
        row = dict(id="suite",unresolved_edges=["unknown"],context_evidence=dict(edges=[edge]))
        self.assertFalse(check.boundaries(row,floor)[0]["resolved"])
        floor["links"].append(dict(id="window",kind="window",rooms=face["rooms"],passage=False))
        self.assertTrue(check.boundaries(row,floor)[0]["resolved"])
        edge["readings"][0]=["unknown",120,20,120,120,"parallel"]
        self.assertFalse(check.boundaries(row,floor)[0]["resolved"])

    def test_held_room_does_not_open_on_improved_alternative_alone(self):
        self.assertEqual(check.decision(False,["unresolved_edges"]),"blocked")
        self.assertEqual(check.decision(False,[]),"alternative_clear")
        self.assertEqual(check.decision(True,[]),"original_clear")

    def test_substituted_source_stops_before_search(self):
        with TemporaryDirectory() as tmp:
            folder=Path(tmp)
            (folder/"scene.json").write_text("{}",encoding="utf-8")
            with self.assertRaisesRegex(ValueError,"scene digest"):
                check.recheck(folder,folder,"0"*64,folder/"unused")
