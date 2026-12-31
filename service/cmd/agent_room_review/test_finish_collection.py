import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from harness import write
import whitebox as wb
import finish_collection as col


class CollectionTests(unittest.TestCase):
    def setUp(self):
        self.part = dict(id="panel-R", kind="chair", index=613, back="b",
                         a=[10, 10], b=[69, 62], rooms=["floor-room"])
        self.floor = dict(id="floor", components=[self.part], scale=.01)
        self.rows = {"floor-room": dict(repairs=[])}

    def schedule(self, products=None, poses=()):
        return col.schedule(self.floor, self.rows, poses, col.load() if products is None else products)

    def test_orientation_and_typed_product_do_not_change_the_footprint(self):
        items, payload = self.schedule()
        self.assertEqual(items[0]["reference"]["sku"], "993.880.83")
        self.assertEqual(items[0]["footprint_mm"], [520,590])
        self.assertEqual(items[0]["source"], "procedural")
        self.assertEqual(payload, [dict(profile="dining_chair",index=613)])
        self.part["b"] = [124, 145]
        self.assertIsNone(self.schedule()[0][0]["reference"])
        pose = dict(index=613, asset="lounge_chair", width=.59, depth=.52)
        self.assertEqual(self.schedule(poses=[pose])[1][0]["profile"], "lounge_chair")

    def test_round_requires_positive_shape_evidence(self):
        self.part.update(kind="table", b=[140,140], back="m")
        self.assertEqual(self.schedule()[1][0]["profile"], "rectangular_table")
        source = {k:self.part[k] for k in ("kind","a","b","back")}
        self.rows["floor-room"]["repairs"].append({"action":"round","from":source,"accepted":True})
        self.assertEqual(self.schedule()[1][0]["profile"], "round_table")
        self.part.update(kind="door")
        self.assertEqual(self.schedule(), ([],[]))

    def test_mesh_is_bound_to_licence_digest_orientation_and_size(self):
        with tempfile.TemporaryDirectory() as d:
            f = Path(d)/"mesh.json"
            write(f,[dict(a=[0,0,0],b=[0,1,0],c=[1,0,1],material="oak")]*4)
            entry = dict(brand="sample",sku="AX",profile="dining_chair",dimensions_mm=[520,590,880],
                         source_url="https://example.org/ax",mesh=f.name,sha256=wb.sha(f.read_bytes()),rights="local-use")
            def load(**kw):
                path=Path(d)/"products.json"
                path.write_bytes(wb.encode([dict(entry,**kw)]))
                return col.load(path,wb.sha(path.read_bytes()))
            rows,packets=self.schedule(load())
            self.assertEqual(rows[0]["source"],"declared_mesh")
            self.assertFalse(col.can_send(rows))
            self.assertTrue(col.can_send(self.schedule(load(rights="imagegen-reference"))[0]))
            self.assertIn("triangles",packets[0])
            for values in [dict(rights=""),dict(rights="unknown"),dict(sha256="0"*64),
                           dict(mesh="../mesh.json"),dict(profile="window")]:
                with self.assertRaises(ValueError):
                    load(**values)
            self.part["b"] = [62,69]
            self.assertNotIn("triangles",self.schedule(load())[1][0])

    def test_palette_conflict_and_unobservable_bindings(self):
        self.assertEqual(col.choose("auto","浅橡木，雾蓝"),"oak_mist")
        self.assertEqual(col.choose("auto","胡桃木与鼠尾草绿"),"walnut_sage")
        for p,s in (("auto","工业风黑白"),("walnut_sage","浅白橡木"),("unknown","")):
            with self.assertRaises(ValueError):
                col.choose(p,s)
        self.assertEqual(col.choose(None,""),"")
        visible=[dict(id="a",scope="fragment"),dict(id="b",scope="identifiable")]
        records=[dict(id=i,profile="fridge") for i in ("a","b","c")]
        self.assertEqual(col.for_view(visible,records), [records[1]])

    def test_manufacturer_obj_uses_measured_mm_and_never_reads_external_material_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            mesh = Path(tmp)/"chair.obj"
            data = ("mtllib missing.mtl\nv -260 10 0\nv 260 10 0\nv -260 600 0\nv 0 10 880\n"
                    "usemtl oak\nf 1 2 3\nf 2 3 4\nusemtl linen\nf 1 2 4\nf 1 3 4\n")
            def bind(text):
                mesh.write_text(text)
                entry = dict(brand="test",sku="catalog-1",profile="dining_chair",dimensions_mm=[520,590,880],
                             source_url="urn:example:1",mesh=mesh.name,sha256=wb.sha(mesh.read_bytes()),rights="local-use")
                path = mesh.parent/"assets.json"
                path.write_bytes(wb.encode([entry]))
                return self.schedule(col.load(path,wb.sha(path.read_bytes())))
            items, bindings = bind(data)
            self.assertFalse(col.can_send(items))
            self.assertNotIn("triangles",items[0]["reference"])
            faces = bindings[0]["triangles"]
            self.assertEqual(faces[1]["c"],[.5,0,1])
            self.assertEqual(faces[3]["material"],"linen")
            for bad in ("v 0 10 960","v 0 10 nan","v 0 10 0"):
                with self.assertRaises(ValueError):
                    bind(data.replace("v 0 10 880",bad))
            for bad in ("f 0 1 2","f 1 2 7","f 1 2 4 3","curv 1 2 3"):
                with self.assertRaises(ValueError):
                    bind(data.replace("f 1 2 3",bad))

    def test_negative_intents_and_mismatching_height(self):
        self.assertEqual(col.choose("auto","白橡木柜芯，不锈钢拉手"),"oak_mist")
        self.assertEqual(col.choose("walnut_sage","胡桃木，保持机位不变"),"walnut_sage")
        self.assertEqual(col.choose("auto","住宅 / SMOKED WALNUT"),"walnut_sage")
        for style in ("不要浅木，只要黑色", "不用胡桃木", "no oak","不考虑浅木","cloak","oaken","non-oak"):
            with self.assertRaises(ValueError):
                col.choose("auto",style)
        x = dict(brand="fixture",sku="A",profile="dining_chair",dimensions_mm=[520,590,1500],
                 triangles=[{}], rights="local-use")
        a,b = self.schedule([x,dict(x,sku="B",dimensions_mm=[520,590,880])])
        self.assertEqual(a[0]["reference"]["sku"],"B")
        self.assertEqual(b[0]["dimensions_mm"][2],880)
        self.assertFalse(col.can_send(a))
        self.assertTrue(col.can_send(self.schedule()[0]))

    def test_rectangular_walnut_table_never_receives_old_round_oak_instruction(self):
        import finish_studio
        item=dict(id="new",kind="table",box=[1,2,62,81],scope="identifiable",finish="圆形浅橡木餐桌")
        view=dict(style="胡桃木",label="工作间",camera=dict(Eye=[0,0,1.4],FOV=82),
                  decorations=[dict(kind="books", box=[1,2,3,4])],components=[item],
                  collection=dict(palette="walnut_sage",colors={k:"#110000" for k in col.ROLES},
                                  assets=[dict(id="new",profile="rectangular_table",source="procedural")]))
        prompt=finish_studio.prompt(view)
        self.assertIn("长方桌",prompt)
        self.assertIn("胡桃",prompt)
        for term in ("浅木","浅橡木","圆形","雾蓝"):
            self.assertNotIn(term,prompt)
        item.update(scope="fragment")
        view["collection"]["assets"]=[]
        self.assertNotIn("长方桌",finish_studio.prompt(view))
        for i in ({"in_frame":.04,"parts":{"other":400}},
                  {"in_frame":1,"isolated_pixels":100000,"parts":{"other":400}}):
            self.assertTrue(col.partial_asset(i))

    def test_dispatch_wont_send_local_only_mesh_even_in_another_view(self):
        import finish_studio as studio
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            asset = dict(source="declared_mesh",reference=dict(rights="local-use"))
            write(root/"A-V1.json",dict(id="A-V1",version=studio.VERSION,camera={},whitebox="A-V1.png",
                                          whitebox_sha256=wb.sha(b""),references=[dict(file="A-V1__studio.png",sha256=wb.sha(b""))]))
            passes = {s:dict(file="A-V1"+s+".png",sha256=wb.sha(b"")) for s in studio.CHANNELS}
            for s in ("", *studio.CHANNELS):
                (root/("A-V1"+s+".png")).touch()
            row = dict(id="A-V1",room="A",camera={},whitebox_sha256=wb.sha(b""),passes=passes,
                       job_sha256=wb.sha((root/"A-V1.json").read_bytes()))
            write(root/"studio.json",dict(version=studio.VERSION,rows=[row],scene_sha256="a"*64))
            with patch("finish_scene.check_schedule",return_value=dict(floors=[{},dict(collection=dict(assets=[asset]))])), \
                    patch("codex_image.generate") as gen:
                with self.assertRaisesRegex(ValueError, "local"):
                    studio.dispatch(root,wb.sha((root/"studio.json").read_bytes()),"A-V1")
                gen.assert_not_called()

    def test_conflicting_free_text_never_overrides_two_distinct_shapes_or_custom_geometry(self):
        import finish_studio
        data = dict(palette="oak_mist",colors={k:"#110000" for k in col.ROLES},assets=[
            dict(id="x",profile="rectangular_table",source="procedural"),
            dict(id="y",profile="round_table",source="declared_mesh")])
        items = [dict(id=k,kind="table",box=[i,2,52,80],scope="identifiable",finish="圆形浅橡木餐桌")
                 for i,k in enumerate(("x","y"))]
        view = dict(style="餐桌为圆形白橡木桌",label="起居室",camera=dict(Eye=[0,0,1.4],FOV=82),
                    decorations=[],components=items,collection=data)
        prompt = finish_studio.prompt(view)
        self.assertIn("长方桌",next(s for s in prompt.splitlines() if "[0,2," in s))
        self.assertNotIn("圆形白橡木桌",prompt)
        self.assertNotIn("中央单柱",prompt)
        self.assertNotIn("长方桌",next(s for s in prompt.splitlines() if "[1,2," in s))
        self.assertNotIn("declared_mesh",prompt)
        self.assertTrue(col.partial_asset(dict(in_frame=1,parts=dict(front=500))))
        self.assertFalse(col.partial_asset(dict(in_frame=1,parts=dict(front=500),isolated_pixels=502)))
        self.assertTrue(col.partial_asset(dict(in_frame=1,parts=dict(front=2,side=4998),isolated_pixels=5020),"fridge"))
        self.assertTrue(col.partial_asset(dict(in_frame=.44,parts=dict(front=890),isolated_pixels=900),"cabinet"))
