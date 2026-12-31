import unittest
import context_readings as cr


class ContextReadingsTests(unittest.TestCase):
    def test_matching_cabinet_is_not_a_distant_piece_of_furniture(self):
        row = dict(furniture=[["cabinet",209,100,290,250,"b"]],
                   cuts=[["open",200,50,200,250]],scale=.01)
        self.assertEqual(len(cr.offsets(row)),1)
        row["furniture"][0][1]=235
        self.assertEqual(cr.offsets(row),[])
        row["furniture"][0][1]=201
        self.assertEqual(cr.offsets(row),[])

    def test_parallel_returns_alone_do_not_prove_material(self):
        row = dict(id="Room",scale=.01,cuts=[],furniture=[],construction=dict(edges=[
            dict(cut=["unknown",10,90,140,90],tracks=[90,100,110]),
            dict(cut=["unknown",140,90,140,10],tracks=[140,150,160])]))
        a = dict(envelope=[["corner_window",10,90,140,90,"curtain_return"],
                           ["corner_window",140,90,140,10,"curtain_return"]],zone=[],divider=[],apron=[])
        b = dict(a,envelope=[["unknown",10,90,140,90,"parallel"],["unknown",140,90,140,10,"parallel"]])
        data = cr.classify(row,a,b)
        self.assertEqual(data["edits"],[])
        self.assertEqual([e["status"] for e in data["edges"]],["possible_corner"]*2)
        strong = dict(a,envelope=[r[:5]+["sash"] for r in a["envelope"]])
        self.assertEqual(len(cr.classify(row,strong,strong)["edits"]),2)
        broken = dict(strong,envelope=strong["envelope"][:1])
        self.assertEqual(cr.classify(row,broken,broken)["edits"],[])

    def test_an_open_area_requires_both_answers(self):
        z = dict(id='X',cuts=[],furniture=[],construction=dict(edges=[]),scale=.02)
        a = dict(envelope=[],zone=[],divider=[],apron=[[0,10],[60,10],[60,70],[0,70]])
        self.assertIsNone(cr.classify(z,a,dict(a,apron=[]))["apron"])
        self.assertIsNotNone(cr.classify(z,a,a)["apron"])

    def test_no_crossing_a_continuous_screen(self):
        z = dict(id='X',cuts=[],furniture=[],construction=dict(edges=[]),scale=.02)
        a = dict(envelope=[],zone=[],divider=[["continuous",20,10,120,10]],apron=[])
        self.assertEqual(len(cr.classify(z,a,a)["continuous"]),1)
        self.assertEqual(cr.classify(z,a,dict(a,divider=[["screen",50,10,150,10]]))["continuous"],[])

    def test_diagonal_or_overflow_ground_is_invalid(self):
        row = dict(id="span",zone=[],divider=[],envelope=[],note="测量",apron=[[10,10],[70,20],[70,50],[10,50]])
        with self.assertRaises(ValueError):
            cr.validate(row,["apron"],[100,100])
        with self.assertRaises(ValueError):
            cr.validate(dict(row,apron=[[10,10],[70,10],[70,90],[10,90]]),["apron"],[80,80])

    def test_latest_observations_can_veto_old_window_and_do_not_repeat_edits(self):
        cut = ["unknown",10,90,140,90]
        edge = dict(cut=cut,tracks=[90,92],conflict=False)
        row = dict(id="A",scale=.01,construction=dict(edges=[edge]))
        def read(kind,proof):
            return dict(envelope=[[kind,*cut[1:],proof]],zone=[],divider=[],apron=[])
        strong = read("window","sash")
        detail = cr.classify(row,strong,strong)
        edits = list(detail["edits"])
        self.assertTrue(edits)
        self.assertEqual(cr.merge_edits(edits,detail),edits)
        guard = read("guard","rail_post")
        detail = cr.classify(row,guard,guard)
        self.assertEqual(cr.merge_edits(edits,detail),[])
        self.assertTrue(detail["conflicts"])

    def test_partition_cannot_be_mistaken_for_an_opening(self):
        parts = [dict(id="S",kind="partition",a=[48,10],b=[52,140])]
        lines = [["continuous",50,10,50,139],["continuous",20,70,80,70]]
        self.assertEqual(cr.missing_dividers(lines,parts,.01),lines[1:])
        self.assertEqual(cr.missing_dividers(lines,[dict(parts[0],kind="door")],.01),lines)
