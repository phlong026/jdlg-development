import unittest
import construction as c


class ConstructionTests(unittest.TestCase):
    def test_ask_without_survey_or_draft_coordinates(self):
        row=dict(cuts=[['window',90,10,230,10],['unknown',50,385,240,385],['open',50,100,50,200]],
                 furniture=[['partition',75,80,82,160,'d'],['table',100,100,270,200,'m']])
        self.assertEqual(c.tasks(row),['envelope','internal','table','zone'])
        self.assertEqual(c.tasks(dict(cuts=[],furniture=[])),[])

    def test_only_corroborated_window_may_close_an_unknown_edge(self):
        window = ['window',10,12,100,12,'frame']
        cut = ['unknown',10,12,100,12]
        def check(second,tracks):
            return c.exterior(cut,[window],[second],tracks,.01)[0]
        self.assertEqual(check(window,[10,14]),'glazing')
        for weak in (['guard',10,12,100,12,'frame'],window[:-1]+['parallel'],
                     ['window',10,80,100,80,'frame']):
            self.assertFalse(check(weak,[10,14]))
        self.assertFalse(check(window,[10]))
        self.assertFalse(check(window,[100,120]))
        self.assertFalse(c.exterior(cut,[window,window],[window],[10,14],.01)[0])

    def test_shift_depends_on_fixture_end_and_both_readers(self):
        cut = ['open',10,999,300,999]
        poly = [[10,0],[300,0],[300,925],[10,925]]
        fixtures = [['island',120,800,175,925,'m']]
        self.assertEqual(c.soft_edge(cut,poly,poly,fixtures,.01),['open',10,925,300,925])
        self.assertIsNone(c.soft_edge(cut,poly,poly,[],.01))
        self.assertIsNone(c.soft_edge(cut,poly,[],fixtures,.01))

    def test_composite_is_a_whole_object_only_with_matching_worktop(self):
        a = ['table',100,500,300,565,'m']
        sink = ['sink',110,510,140,549,'a']
        bounds = ['composite',100,500,300,565]
        self.assertEqual(c.table_shape(a,[bounds],[bounds],[a,sink],.01),'composite')
        self.assertIsNone(c.table_shape(a,[bounds],[bounds],[a],.01))
        self.assertIsNone(c.table_shape(a,[bounds],[],[a,sink],.01))

    def test_same_page_is_not_proof_of_same_room(self):
        a=['door',100,200,170,200,'frame']
        jambs=[['partition',0,195,100,204,'d'],['partition',170,195,199,204,'b']]
        self.assertEqual(c.internal(a,[a],jambs,.01),a[:5])
        self.assertIsNone(c.internal(a,[a],jambs[:1],.01))
        self.assertIsNone(c.internal(a,[a[:-1]+['unclear']],jambs,.01))

    def test_reveal_rejects_long_line_and_conflicting_boundary(self):
        cut = ['window',50,50,150,50]
        line = ['window',0,65,650,65,'frame']
        self.assertFalse(c.exterior(cut,[line],[line],[63,67],.01)[0])
        diag = ['window',0,0,80,50]
        obs = dict(internal=[],zone=[],table=[],envelope=[['guard',50,50,150,50,'label']])
        out = c.propose(dict(id="any",cuts=[cut,diag],furniture=[]),obs,obs,.01,{tuple(cut[1:]):[49,53]})
        self.assertEqual(out["edges"][1]["reading"],"unresolved")
        self.assertTrue(out["edges"][0]["conflict"])
        self.assertEqual(out["edits"],[])

    def test_corner_requires_a_return_not_just_a_label(self):
        cut=['unknown',5,300,180,300]
        edge=['corner_glass',5,300,180,300,'frame']
        arm=['corner_glass',180,300,180,404,'frame']
        self.assertFalse(c.exterior(cut,[edge],[edge],[299,303],.01)[0])
        self.assertEqual(c.exterior(cut,[edge,arm],[edge,arm],[299,303],.01)[0],'glazing')
