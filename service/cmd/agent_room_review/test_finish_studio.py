import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from PIL import Image
from harness import digest, write
import finish_studio as studio


class StudioTests(unittest.TestCase):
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
