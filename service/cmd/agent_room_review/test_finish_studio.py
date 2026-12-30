import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from PIL import Image
from harness import digest, write
import finish_studio as studio


class StudioTests(unittest.TestCase):
    def test_projected_screen_over_panel_front_uses_all_four_back_directions(self):
        for back, a, b in [("a", [50, 60], [10, 60]), ("b", [10, 20], [10, 60]),
                           ("c", [10, 20], [50, 20]), ("d", [50, 60], [50, 20])]:
            with self.subTest(back=back):
                unit = dict(id="unit", rooms=["north"], a=[10, 20], b=[50, 60],
                            kind="fridge", back=back)
                screen = dict(id="edge", kind="partition", a=a, b=b)
                floor = dict(id="plan", components=[screen, unit], scale=.01)
                hit, = studio.screen_conflicts([floor])
                self.assertEqual((hit["fixture"], hit["blocker"], hit["front_coverage"]),
                                 ("unit", "edge", 1))
                unit["back"] = {"a":"c", "c":"a", "b":"d", "d":"b"}[back]
                self.assertEqual(studio.screen_conflicts([floor]), [])

    def test_only_overlapping_generated_screens_are_flagged_without_changing_geometry(self):
        import copy
        units = [dict(id=str(y), rooms=["room"], kind="wardrobe", back="d",
                      a=[0,y], b=[55,y+50]) for y in (0,50,100)]
        edge = dict(id="blocker", kind="partition", a=[56,25], b=[56,100])
        floor = dict(id="L", components=units+[edge], scale=.01)
        before = copy.deepcopy(floor)
        hits = studio.screen_conflicts([floor])
        self.assertEqual([h["front_coverage"] for h in hits],[.5,1])
        self.assertEqual(floor,before)
        for change in (dict(kind="virtual"), dict(back="m"), dict(a=[0,0],b=[55,0]),
                       dict(a=[58,0],b=[58,100]), dict(b=[60,100])):
            floor["components"] = units+[dict(edge,**change)]
            self.assertEqual(studio.screen_conflicts([floor]),[])
        floor["components"] = [edge,dict(units[0],back="m"),dict(units[1],kind="bed")]
        self.assertEqual(studio.screen_conflicts([floor]),[])

    def test_probe_removes_only_inferred_screen_faces_in_temporary_mesh(self):
        with tempfile.TemporaryDirectory() as tmp:
            obj = Path(tmp)/"room.obj"
            original = (b"g partition_2\nv 1 0 0\nv 0 0 0\nv 0 1 0\nf 1 2 3\n"
                        b"g fridge_20\nf 3 2 1\n")
            obj.write_bytes(original)
            edge = dict(id="screen", kind="partition", index=2)
            req = dict(obj=str(obj), components=[edge], shots=[dict(id="shot")])
            hit = dict(blocker="screen", floor="floor", fixture="panel")
            def project(tool, requests):
                trial = requests["floor"]
                self.assertEqual(trial["shots"], req["shots"])
                mesh = Path(trial["obj"])
                if mesh == obj:
                    return {"shot": {"visible": []}}
                self.assertEqual(mesh.read_bytes(),original.replace(b"f 1 2 3\n", b""))
                return {"shot": {"visible": [dict(id="panel", surface=dict(parts=dict(front=137)))]}}
            with patch("finish_control._run_semantics", side_effect=project):
                studio.probe_screens({"floor":req}, [hit], Path("semantic-tool"))
                self.assertFalse(hit["projections"][0]["front_before"])
                self.assertEqual(hit["projections"][0]["front_without_blocker"],137)
                self.assertEqual(obj.read_bytes(),original)
                edge["kind"]="wall"
                with self.assertRaises(ValueError):
                    studio.probe_screens({"floor":req}, [hit], Path("semantic-tool"))

    def test_rejects_unbound_inspection(self):
        with tempfile.TemporaryDirectory() as tmp:
            write(Path(tmp)/"report.json",dict(floors=[]))
            with self.assertRaisesRegex(ValueError,"different joint report"):
                studio.inspect(tmp,"0"*64)

    def test_native_prompt_uses_the_second_view_as_the_same_camera(self):
        import codex_image
        job = dict(version=studio.VERSION, prompt="铅垂线", references=[{"file":"view.png"}])
        text = codex_image.generation_prompt(job, True)
        self.assertIn("同一机位", text)
        self.assertIn("铅垂线", text)
        self.assertNotIn("不得复制参考图的机位", text)
        self.assertIn("不得复制参考图的机位", codex_image.generation_prompt({"prompt":"x"}, True))

    def test_surface_limits_and_virtual_interiors_drive_the_prompt(self):
        contract = dict(label="房间", style="奶油白", camera=dict(FOV=78,Eye=[1,2,1.4]),
                        boundaries=[dict(id="OPEN")],components=[
                          dict(kind="cabinet",box=[1,2,4,98],scope="fragment",finish="补出正面",finish_id="wood"),
                          dict(kind="desk",box=[30,50,60,90],scope="identifiable",finish="白橡书桌",finish_id="oak")])
        prompt = studio.prompt(contract)
        for token in ("白橡书桌","奶油白","78","4:3","局部","室内","无外窗"):
            self.assertIn(token,prompt)
        self.assertNotIn("补出正面",prompt)

    def test_comparison_keeps_the_camera_and_critical_geometry(self):
        ids = Image.new("I", (40,30),1)
        ids.paste(2,(5,5,15,15))
        z = Image.new("I",ids.size,1850)
        sculpted = ids.copy()
        sculpted.putpixel((5,5),1)
        data = studio.geometry_check(ids,z,sculpted,z,{1:"wall",2:"chair"},[2])
        self.assertEqual(data["changed_instance_pixels"],1)
        self.assertAlmostEqual(data["subjects"]["2"]["iou"],.99)
        with self.assertRaises(ValueError):
            studio.geometry_check(ids,z,Image.new("I",ids.size,1),z,{1:"wall",2:"chair"},[2])
        wrong=z.copy()
        wrong.putpixel((0,0),1250)
        with self.assertRaises(ValueError):
            studio.geometry_check(ids,z,ids,wrong,{1:"wall",2:"chair"},[2])
        with self.assertRaises(ValueError):
            studio.geometry_check(ids,z,sculpted,z,{1:"wall",2:"window"},[2])
        with self.assertRaises(ValueError):
            studio.geometry_check(ids,z,ids,wrong,{2:"chair"},[2])
        with self.assertRaises(ValueError):
            studio.geometry_check(ids,z,sculpted,z,{},[2])

    def test_verify_checks_the_native_file_and_decodes_the_whole_image(self):
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            file=root/"image.png"
            Image.new("RGB",(40,30),"blue").save(file)
            raw=file.read_bytes()
            events=root/"S-events.jsonl"
            events.write_text('{}\n')
            with patch("codex_image.locate", return_value=file):
                studio.check_original(root,"S",digest(file))
                with self.assertRaises(ValueError):
                    studio.check_original(root,"S","b"*64)
                file.write_bytes(raw[:24])
                with self.assertRaises(ValueError):
                    studio.check_original(root,"S",digest(file))

    def test_illumination_depends_on_unseen_faces_of_the_frozen_floor(self):
        with self.assertRaises(ValueError):
            studio.check_meshes({"X":{}}, {"meshes":{"X":"a"}}, {"X-floor.obj":"b"})

    def test_one_selection_no_generation_on_tampered_input(self):
        with tempfile.TemporaryDirectory() as tmp:
            path=Path(tmp)
            key="AB-V1-J1"
            files={}
            for suffix in ("", "__studio", "__studio_instance","__studio_depth"):
                f=path/(key+suffix+".png")
                Image.new("L",(18,12),len(suffix)).save(f)
                files[suffix]=dict(file=f.name,sha256=digest(f))
            camera=dict(Eye=[1,2,1.6], Look=[3,4,1.5], FOV=72, OrthoWidth=0)
            job=dict(id=key,whitebox=key+".png",whitebox_sha256=files[""]["sha256"],
                     camera=camera,prompt="单镜",references=[files["__studio"]],version=studio.VERSION)
            write(path/(key+".json"),job)
            row=dict(id=key,room="AB",camera=camera,whitebox_sha256=files[""]["sha256"],
                     job_sha256=digest(path/(key+".json")),passes={k:v for k,v in files.items() if k})
            write(path/"studio.json",dict(version=studio.VERSION,rows=[row]))
            sha=digest(path/"studio.json")
            with patch("codex_image.generate",return_value="one") as gen:
                self.assertEqual(studio.dispatch(path,sha,key),"one")
                gen.assert_called_once_with(path,row,job,references=job["references"])
                for name in [key+"__studio.png", key+"__studio_depth.png", key+".png", key+".json"]:
                    p=path/name
                    orig=p.read_bytes()
                    p.write_bytes(orig+b"changed")
                    with self.assertRaises(ValueError):
                        studio.dispatch(path,sha,key)
                    p.write_bytes(orig)
                with self.assertRaises(ValueError):
                    studio.dispatch(path,sha,"other")
                gen.assert_called_once()
            for name in ("-claim.json","-events.jsonl","-receipt.json","-result.png"):
                (path/(key+name)).touch()
                with patch("codex_image.generate") as gen:
                    with self.assertRaises(ValueError):
                        studio.dispatch(path,sha,key)
                    gen.assert_not_called()
                (path/(key+name)).unlink()

    def test_rejects_a_camera_substitution_despite_same_room(self):
        row=dict(id="A-V1-J1",camera=dict(FOV=67),room="A",whitebox_sha256="a")
        inputs=dict(id=row["id"],camera=dict(FOV=60))
        with self.assertRaises(ValueError):
            studio.validate_view(row,inputs,dict(room="A",camera=row["camera"]),{"A-V1-J1.png":"a"})
