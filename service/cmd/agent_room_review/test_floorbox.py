import unittest
import floorbox as fb


class FloorAuditTests(unittest.TestCase):
    def test_shared_floor_is_measured_once(self):
        a = [[0,0],[60,0],[60,50],[0,50]]
        b = [[60,0],[100,0],[100,50],[60,50]]
        outline = [[0,0],[100,0],[100,50],[0,50]]
        self.assertEqual(fb.zone_iou([a,b],outline), 1.)
        self.assertEqual(fb.zone_iou([a],outline), .6)
        self.assertEqual(fb.zone_iou([],outline), 0.)
        with self.assertRaises(ValueError):
            fb.zone_iou([a,a], outline)

    def test_neighbour_id_cannot_supply_an_object(self):
        c = dict(id='L-D1',kind='door',a=[30,0],b=[60,0],index=9,rooms=['A','B'],
                 opposite=dict(kind='door',a=[60,18],b=[30,18]))
        self.assertEqual(fb.local_parts('B',[c])[0]['a'],[60,18])
        self.assertEqual(fb.local_parts('C',[c]),[])
        self.assertEqual(fb.local_parts('B',[c])[0]['index'],9)

    def test_only_unambiguous_different_door_resolves(self):
        part = dict(kind='door',a=[10,0],b=[90,0],rooms=['A','B'])
        p = dict(ok=False,kind='door',point=[50,1],survey=[350,6])
        spans=[['door',10,6,90,6],['door',310,6,390,6]]
        self.assertTrue(fb.confirm_identity(part,p,spans,.01))
        for bad in [spans[:1],spans[1:],spans+[spans[0]]]:
            self.assertFalse(fb.confirm_identity(part,p,bad,.01))
        self.assertFalse(fb.confirm_identity(part,dict(p,survey=None),spans,.01))
        self.assertFalse(fb.confirm_identity(dict(part,rooms=['A']),p,spans,.01))
        self.assertFalse(fb.confirm_identity(dict(part,kind='table'),p,spans,.01))

    def test_survey_reference_checks_kind_and_position(self):
        comp = dict(id='N',a=[0,5],b=[0,95],opposite=dict(a=[20,95],b=[20,5]))
        link = dict(id='N',kind='door',rooms=['A','B'],passage=True)
        ref = dict(rooms=['B','A'],kind='door',point=[10,51])
        self.assertTrue(fb.same_link(link,comp,ref,.01))
        for change in (dict(point=[200,88]),dict(kind='window'), dict(rooms=['A','C'])):
            self.assertFalse(fb.same_link(link,comp,dict(ref,**change),.01))

    def test_blocked_door_is_not_a_confirmed_link(self):
        comp = dict(id='C',a=[0,5],b=[0,95],opposite=dict(a=[20,95],b=[20,5]))
        link = dict(id='C',kind='door',rooms=['A','B'],passage=False)
        ref = dict(rooms=['B','A'],kind='door',point=[10,51])
        self.assertFalse(fb.same_link(link,comp,ref,.01))
        self.assertTrue(fb.same_link(dict(link,kind='window'),comp,dict(ref,kind='window'),.01))

    def test_check_every_triangle_and_group(self):
        f = dict(scale=.01, cells=[dict(polygon=[[0,0],[100,0],[100,100],[0,100]])],
                 landing=[],components=[])
        data = b"g floor_1\nv 0 0 0\nv 1 0 0\nv 1 -1 0\nv 0 -1 0\nf 1 2 3\nf 3 4 1\n"
        fb.check_export(data,f)
        with self.assertRaises(ValueError):
            fb.check_export(data.replace(b"3 4 1",b"3 1 2"),f)
        with self.assertRaises(ValueError):
            fb.check_export(data+b"g door_2\n",dict(f,components=[dict(kind="door",index=2)]))

    def test_multiple_open_sections_are_not_multiple_verified_segments(self):
        components=[dict(id=k, a=[x,0],b=[x+80,0]) for k,x in [('V1',10),('V2',200)]]
        links=[dict(id=k,kind="virtual",rooms=["A","B"],passage=True) for k in ('V1','V2')]
        result=fb.check_links([dict(components=components,links=links,scale=.01)],
                              [dict(rooms=['B','A'],kind='virtual',point=[240,0])])
        self.assertEqual(result["matches"][0]["components"],["V2"])
        self.assertEqual(result["matches"][0]["other_segments"],["V1"])
