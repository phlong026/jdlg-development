import unittest

import studio as s


class StudioTests(unittest.TestCase):
    def test_do_not_promote_an_out_of_room_stance_or_count_a_detail(self):
        base = dict(visible=1,targets=[dict(index=4)],standing=True)
        self.assertTrue(s.in_frame(base))
        self.assertFalse(s.in_frame(dict(base,standing=False)))
        self.assertFalse(s.in_frame(dict(base,targets=[])))
        self.assertFalse(s.full(dict(mode='detail',semantic_plan_ok=True)))
        self.assertFalse(s.full(dict(mode='single',semantic_plan_ok=False)))

    def test_no_assignment_by_category_or_favourable_survey(self):
        table = dict(kind='table',a=[10,20],b=[180,100],back='a')
        second = dict(table,a=[500,60],b=[600,180],index=6)
        first = dict(table,index=1)
        reading = dict(tables=[dict(form='composite',part=table)])
        p = dict(kind='table',part=1,point=[143,50])
        self.assertEqual(s.center(p,[first,second],reading,.01),[95,60])
        self.assertIsNone(s.center(dict(p,part=6),[first,second],reading,.01))
        self.assertIsNone(s.center(dict(p,point=[97,58]),[first],reading,.01))
        self.assertIsNone(s.center(p,[first],dict(tables=[]),.01))

    def test_bind_pixels_to_component_including_repeats(self):
        frame = dict(targets=[dict(expected=True,pixels=780),dict(expected=True,pixels=2500)])
        points = [dict(part=13),dict(part=17)]
        quality = dict(targets=[dict(index=13,pixels=780),dict(index=17,pixels=2500)])
        s.verify_targets(frame,points,quality,True)
        with self.assertRaises(Exception):
            s.verify_targets(frame,points[::-1],quality,True)
        with self.assertRaises(Exception):
            s.verify_targets(frame,points,dict(targets=[]),True)

    def test_contradicted_window_cannot_be_promoted_by_previous_score(self):
        row = dict(id="one",scale=.01,survey_scale=.01,matched=1,measured=1,reference=1,zone_iou=.99,
            points=[dict(kind="window",point=[50,0],survey=[50,0],part=5,instance_ok=True)])
        floor = dict(components=[dict(kind="window",rooms=["one"],a=[10,0],b=[100,0],index=5)])
        s.evaluate_geometry(row,floor,dict(tables=[],edges=[dict(conflict=True)]))
        self.assertFalse(row["semantic_plan_ok"])
