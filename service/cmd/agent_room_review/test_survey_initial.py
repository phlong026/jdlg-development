import unittest
from unittest.mock import patch

import survey_initial as initial


class InitialReviewTest(unittest.TestCase):
    def setUp(self):
        self.camera = dict(origin=[40,60],facing="b",fov=72,
                targets=[dict(kind="door",point=[110,60],visibility="visible",required=True)])
        self.plan = dict(room=dict(id="R",status="ready",control=dict(mode="single",views=[dict(camera=self.camera)])))
        self.row = dict(id="R",label="Office",issues=[],points=[
            dict(kind="door",point=[110,60],ok=True,part=3,component="d")])
        self.floor = dict(id="D2P1",rooms=["R"],scale=.02,components=[
            dict(index=3,id="d",kind="door",rooms=["R"],a=[110,20],b=[110,100])])
        self.built = self.floor,dict(page_sha256="page",supplements=dict(applied=[])),b"mesh"

    def evaluate(self, passes=True):
        measured = dict(background=.1,insufficient=[],review=[] if passes else ["standing"],
                        targets=[3],landmarks=[3], **{"pass":True})
        with patch.object(initial.flow,"probe",return_value=measured) as call:
            result = initial.evaluate(self.row,self.plan,self.built,self.floor,"scene","tool")
        return result,call

    def test_separate_readings_and_camera_without_archived_joint(self):
        result,call = self.evaluate()
        self.assertEqual(len(result["selected"]),1)
        self.assertTrue(result["rechecked_clear"])
        self.assertEqual(call.call_args.args[10],dict(Eye=[.8,1.2,1.5],Look=[1.8,1.2,1.5],FOV=72,OrthoWidth=0))
        self.assertNotIn("joint",self.row)
        self.assertFalse(self.evaluate(False)[0]["rechecked_clear"])

    def test_original_measurement_disagreements_cannot_be_overridden_by_visibility(self):
        self.row["issues"]=["outline_mismatch"]
        result,_ = self.evaluate()
        self.assertFalse(result["rechecked_clear"])
        self.assertTrue(result["questions"])
        self.row["issues"]=[]
        self.row["points"][0]["ok"]=False
        result,call=self.evaluate()
        self.assertIn("unbound_subject",result["blockers"])
        call.assert_not_called()

    def test_explicit_permission_and_unconfirmed_control_do_not_create_a_view(self):
        self.plan["room"]["control"]["mode"]="detail"
        self.plan["room"]["control"]["unresolved"]=["guard"]
        result,_=self.evaluate()
        self.assertIn("detail_only",result["blockers"])
        self.plan["room"]["control"]["views"]=[]
        result,call=self.evaluate()
        self.assertFalse(result["rechecked_clear"])
        call.assert_not_called()

    def test_only_the_matched_unknown_segment_can_be_discharged(self):
        self.floor["components"].append(dict(id="e",kind="unknown",a=[10,10],b=[150,10],
                                             rooms=["R"],index=0))
        edge=["unknown",10,10,150,10]
        self.row.update(cuts=[edge],survey_openings=[edge],issues=["unconfirmed_boundary"])
        self.assertFalse(self.evaluate()[0]["rechecked_clear"])
        self.built[1]["supplements"]["applied"].append("e")
        self.assertTrue(self.evaluate()[0]["rechecked_clear"])
        for alt in ([["open",10,10,150,10]], [edge,["open",5,100,30,100]],
                    [["unknown",10,50,150,50]], [], [edge,edge]):
            self.row.update(survey_openings=alt)
            self.assertIn("unconfirmed_boundary",self.evaluate()[0]["blockers"])

    def test_joint_single_view_warning_cannot_override_valid_joint_or_hide_other_issues(self):
        ctrl=self.plan["room"]["control"]
        self.plan["room"]["status"]="review"
        ctrl.update(mode="joint",unresolved=["separate_views_required"],
                    views=[dict(camera=self.camera),dict(camera=dict(self.camera,origin=[65,65]))])
        def measured(*args):
            return dict(camera=args[10],targets=[3],landmarks=[3],review=[],**{"pass":True})
        with patch.object(initial.flow,"probe",side_effect=measured):
            def examine():
                return initial.evaluate(self.row,self.plan,self.built,self.floor,"scene","tool")
            self.assertTrue(examine()["rechecked_clear"])
            self.plan["question"]={"kind":"missing"}
            self.assertIn("plan_conflict",examine()["blockers"])
            self.plan.pop("question")
            ctrl["unresolved"].append("missing")
            self.assertIn("plan_conflict",examine()["blockers"])
            ctrl["unresolved"].pop()
            ctrl["views"].pop()
            self.assertIn("plan_conflict",examine()["blockers"])
